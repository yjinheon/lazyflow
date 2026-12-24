package app

import (
	"context"
	"sync"
	"sync/atomic"
	"time"

	"github.com/yjinheon/lazyflow/internal/api"
	"github.com/yjinheon/lazyflow/pkg/airflow/models"
)

const (
	runMaxPages = 10
	// runSyncOverlap re-reads recent changes so clock skew against the server
	// cannot hide an update.
	runSyncOverlap = 5 * time.Minute
	// runReloadEvery bounds how long a run deleted on the server stays visible.
	runReloadEvery = 10 * time.Minute
)

// RunFetcher lists DAG runs across all DAGs.
type RunFetcher func(ctx context.Context, opts *api.ListOptions) (*models.DAGRunCollection, error)

// RunWindow keeps every DAG run that was due or started within a trailing time
// window. A full load pages through the window; the Syncs in between only ask
// for runs changed since, so polling stays at about one request per tick.
type RunWindow struct {
	fetch  RunFetcher
	length time.Duration

	reload atomic.Bool // set by Reset; never blocks on an in-flight Sync

	mu        sync.Mutex
	runs      map[[2]string]models.DAGRun // {dag_id, run_id}
	lastSync  time.Time
	lastFull  time.Time // zero forces a full load
	truncated bool
}

func NewRunWindow(fetch RunFetcher, length time.Duration) *RunWindow {
	return &RunWindow{fetch: fetch, length: length, runs: map[[2]string]models.DAGRun{}}
}

// Reset makes the next Sync reload the whole window. It is safe to call from
// the UI goroutine.
func (w *RunWindow) Reset() { w.reload.Store(true) }

// RunSync is the outcome of one Sync. Runs come in no particular order.
type RunSync struct {
	Runs      []models.DAGRun // the whole window
	Changed   []models.DAGRun // what this Sync fetched
	Truncated bool            // the window held more runs than a full load reads
}

func (w *RunWindow) Sync(ctx context.Context, now time.Time) (RunSync, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.reload.Swap(false) {
		w.lastFull = time.Time{}
	}

	since := now.Add(-w.length)
	full := w.lastFull.IsZero() || now.Sub(w.lastFull) >= runReloadEvery
	var changed []models.DAGRun
	var err error
	incomplete := false
	if full {
		// A backfill run is due in the past but starts now, and a queued run is
		// due but has no start yet, so neither filter alone covers the window.
		var due, started []models.DAGRun
		var dueCut, startedCut bool
		if due, dueCut, err = w.list(ctx, api.ListOptions{OrderBy: "-run_after", RunAfterGte: since}); err != nil {
			return RunSync{}, err
		}
		if started, startedCut, err = w.list(ctx, api.ListOptions{OrderBy: "-start_date", StartDateGte: since}); err != nil {
			return RunSync{}, err
		}
		changed, incomplete = append(due, started...), dueCut || startedCut
		w.runs = make(map[[2]string]models.DAGRun, len(changed))
		w.truncated = incomplete
		w.lastFull = now
	} else {
		// No window filter: a run that aged out while running still has to
		// report its final state.
		changed, incomplete, err = w.list(ctx, api.ListOptions{OrderBy: "-run_after", UpdatedAtGte: w.lastSync.Add(-runSyncOverlap)})
		if err != nil {
			return RunSync{}, err
		}
		if incomplete {
			w.lastFull = time.Time{} // some changes were not read: reload next time
		}
	}
	for _, r := range changed {
		w.runs[[2]string{r.DagId, r.RunId}] = r
	}
	w.lastSync = now

	out := make([]models.DAGRun, 0, len(w.runs))
	for key, r := range w.runs {
		if r.RunAfter.Before(since) && r.StartDate.Before(since) && r.State != "running" {
			delete(w.runs, key)
			continue
		}
		out = append(out, r)
	}
	return RunSync{Runs: out, Changed: changed, Truncated: w.truncated}, nil
}

func (w *RunWindow) list(ctx context.Context, opts api.ListOptions) (runs []models.DAGRun, incomplete bool, err error) {
	opts.Limit = api.PageSize
	runs, total, err := api.FetchPages(runMaxPages, func(offset int) ([]models.DAGRun, int, error) {
		opts.Offset = offset
		col, err := w.fetch(ctx, &opts)
		if err != nil {
			return nil, 0, err
		}
		return col.DAGRuns, col.TotalEntries, nil
	})
	return runs, total > len(runs), err
}
