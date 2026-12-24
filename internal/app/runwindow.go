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
	// runPageSize is Airflow's default api.maximum_page_limit; the server
	// silently clamps anything larger.
	runPageSize = 100
	runMaxPages = 10
	// runSyncOverlap re-reads recent changes so clock skew against the server
	// cannot hide an update.
	runSyncOverlap = 5 * time.Minute
)

// RunFetcher lists DAG runs across all DAGs.
type RunFetcher func(ctx context.Context, opts *api.ListOptions) (*models.DAGRunCollection, error)

// RunWindow keeps every DAG run of a trailing time window. The first Sync pages
// through the whole window; later ones only ask for runs changed since, so
// polling stays at about one request per tick.
type RunWindow struct {
	fetch  RunFetcher
	length time.Duration

	reload atomic.Bool // set by Reset; never blocks on an in-flight Sync

	mu        sync.Mutex
	runs      map[[2]string]models.DAGRun // {dag_id, run_id}
	lastSync  time.Time
	truncated bool
}

func NewRunWindow(fetch RunFetcher, length time.Duration) *RunWindow {
	return &RunWindow{fetch: fetch, length: length, runs: map[[2]string]models.DAGRun{}}
}

// Reset makes the next Sync reload the whole window, which also drops runs
// deleted on the server. It is safe to call from the UI goroutine.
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
		w.lastSync = time.Time{}
	}

	since := now.Add(-w.length)
	full := w.lastSync.IsZero()
	opts := api.ListOptions{Limit: runPageSize, OrderBy: "-run_after", RunAfterGte: since}
	if !full {
		opts.UpdatedAtGte = w.lastSync.Add(-runSyncOverlap)
	}

	var fetched []models.DAGRun
	more := true
	for page := 0; more && page < runMaxPages; page++ {
		opts.Offset = page * runPageSize
		col, err := w.fetch(ctx, &opts)
		if err != nil {
			return RunSync{}, err
		}
		fetched = append(fetched, col.DAGRuns...)
		more = len(col.DAGRuns) > 0 && len(fetched) < col.TotalEntries
	}

	if full {
		w.runs = make(map[[2]string]models.DAGRun, len(fetched))
		w.truncated = more
	}
	for _, r := range fetched {
		w.runs[[2]string{r.DagId, r.RunId}] = r
	}
	w.lastSync = now

	out := make([]models.DAGRun, 0, len(w.runs))
	for key, r := range w.runs {
		if r.RunAfter.Before(since) && r.State != "running" {
			delete(w.runs, key)
			continue
		}
		out = append(out, r)
	}
	return RunSync{Runs: out, Changed: fetched, Truncated: w.truncated}, nil
}
