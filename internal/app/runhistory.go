package app

import (
	"context"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/yjinheon/lazyflow/internal/api"
	"github.com/yjinheon/lazyflow/pkg/airflow/models"
)

const (
	// historyMaxPages is how many pages one Load reads before it leaves the
	// remaining runs to the next one.
	historyMaxPages = 10
	// historyReloadEvery bounds how long a finished run may be out of date.
	// Marking a task as success can leave its run untouched, so the run alone
	// does not tell.
	historyReloadEvery = 10 * time.Minute
)

// InstanceFetcher returns one page of the task instances of several runs of a
// DAG.
type InstanceFetcher func(ctx context.Context, dagId string, runIds []string, offset int) (*models.TaskInstanceCollection, error)

// RunHistory holds the task instances of one DAG's recent runs. Finished runs
// are kept, so following a DAG mostly costs requests for its live runs.
type RunHistory struct {
	fetch InstanceFetcher
	reset atomic.Bool

	mu     sync.Mutex
	dagId  string
	loaded map[string]loadedRun // by run id
}

type loadedRun struct {
	state     string
	end       time.Time
	at        time.Time
	instances []models.TaskInstance
	partial   bool // the run alone has more instances than one Load may read
}

func NewRunHistory(fetch InstanceFetcher) *RunHistory {
	return &RunHistory{fetch: fetch}
}

// Reset makes the next Load fetch everything again. It is safe to call from the
// UI goroutine.
func (h *RunHistory) Reset() { h.reset.Store(true) }

// HistoryLoad is the outcome of one Load.
type HistoryLoad struct {
	// Instances maps a run id to its task instances. A run that has not been
	// loaded yet has no entry; a later Load gets to it.
	Instances map[string][]models.TaskInstance
	Fetched   []string // the runs this Load read from the server
	Partial   bool     // some instances are missing
}

// Load returns the task instances of runs, which must all belong to dagId and be
// ordered oldest first. It blocks on the network, so never call it from the UI
// goroutine.
func (h *RunHistory) Load(ctx context.Context, dagId string, runs []models.DAGRun, now time.Time) (HistoryLoad, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.reset.Swap(false) || h.dagId != dagId {
		h.dagId, h.loaded = dagId, map[string]loadedRun{}
	}
	keep := make(map[string]loadedRun, len(runs)) // runs that scrolled out are dropped
	var missing, stale []models.DAGRun
	for _, r := range slices.Backward(runs) {
		have, ok := h.loaded[r.RunId]
		if ok {
			keep[r.RunId] = have
		}
		switch {
		case !ok:
			missing = append(missing, r)
		// Clearing a finished run changes its state and, later, its end date.
		case r.EndDate.IsZero() || have.state != r.State || !have.end.Equal(r.EndDate) || now.Sub(have.at) >= historyReloadEvery:
			stale = append(stale, r)
		}
	}
	h.loaded = keep

	// Missing runs go first, so a large DAG fills in over a few Loads.
	fetched, err := h.fetchRuns(ctx, append(missing, stale...), now)
	if err != nil {
		return HistoryLoad{}, err
	}
	out := HistoryLoad{Instances: make(map[string][]models.TaskInstance, len(runs)), Fetched: fetched}
	for _, r := range runs {
		entry, ok := h.loaded[r.RunId]
		if ok {
			out.Instances[r.RunId] = entry.instances
		}
		out.Partial = out.Partial || !ok || entry.partial
	}
	return out, nil
}

// fetchRuns reads the runs together when they fit in one Load, else one at a
// time until its pages are used up. It stores and returns those it finished.
func (h *RunHistory) fetchRuns(ctx context.Context, runs []models.DAGRun, now time.Time) (fetched []string, err error) {
	if len(runs) == 0 {
		return nil, nil
	}
	pages, tooMany := 0, false
	read := func(ids []string) ([]models.TaskInstance, int, error) {
		return api.FetchPages(historyMaxPages, func(offset int) ([]models.TaskInstance, int, error) {
			pages++
			col, err := h.fetch(ctx, h.dagId, ids, offset)
			if err != nil {
				return nil, 0, err
			}
			if len(ids) > 1 && col.TotalEntries > historyMaxPages*api.PageSize {
				tooMany = true
				return nil, 0, nil // stop here
			}
			return col.TaskInstances, col.TotalEntries, nil
		})
	}
	store := func(r models.DAGRun, tis []models.TaskInstance, partial bool) {
		h.loaded[r.RunId] = loadedRun{state: r.State, end: r.EndDate, at: now, instances: tis, partial: partial}
		fetched = append(fetched, r.RunId)
	}

	ids := make([]string, len(runs))
	for i, r := range runs {
		ids[i] = r.RunId
	}
	tis, total, err := read(ids)
	if err != nil {
		return nil, err
	}
	if !tooMany {
		byRun := map[string][]models.TaskInstance{}
		for _, ti := range tis {
			byRun[ti.RunId] = append(byRun[ti.RunId], ti)
		}
		for _, r := range runs {
			store(r, byRun[r.RunId], total > len(tis))
		}
		return fetched, nil
	}
	for _, r := range runs {
		if pages >= historyMaxPages {
			break
		}
		tis, total, err := read([]string{r.RunId})
		if err != nil {
			return fetched, err
		}
		store(r, tis, total > len(tis))
	}
	return fetched, nil
}
