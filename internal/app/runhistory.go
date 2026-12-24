package app

import (
	"context"
	"sync"
	"time"

	"github.com/yjinheon/lazyflow/internal/api"
	"github.com/yjinheon/lazyflow/pkg/airflow/models"
)

const historyMaxPages = 10

// InstanceFetcher returns one page of the task instances of several runs of a
// DAG, newest first.
type InstanceFetcher func(ctx context.Context, dagId string, runIds []string, offset int) (*models.TaskInstanceCollection, error)

// RunHistory holds the task instances of one DAG's recent runs. Finished runs
// are fetched once, so following a DAG only costs requests for its live runs.
type RunHistory struct {
	fetch InstanceFetcher

	mu     sync.Mutex
	dagId  string
	loaded map[string]loadedRun // by run id
}

type loadedRun struct {
	state     string
	end       time.Time
	instances []models.TaskInstance
	partial   bool // read in a batch that hit the page limit
}

func NewRunHistory(fetch InstanceFetcher) *RunHistory {
	return &RunHistory{fetch: fetch}
}

// RunInstances maps a run id to its task instances.
type RunInstances map[string][]models.TaskInstance

// Load returns the task instances of runs, which must all belong to dagId.
// partial reports that some may be missing. It blocks on the network, so never
// call it from the UI goroutine.
func (h *RunHistory) Load(ctx context.Context, dagId string, runs []models.DAGRun) (byRun RunInstances, partial bool, err error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.dagId != dagId {
		h.dagId, h.loaded = dagId, map[string]loadedRun{}
	}

	var stale []string
	for _, r := range runs {
		// Clearing a finished run changes its state and, later, its end date.
		have, ok := h.loaded[r.RunId]
		if !ok || r.EndDate.IsZero() || have.state != r.State || !have.end.Equal(r.EndDate) {
			stale = append(stale, r.RunId)
		}
	}
	fetched := RunInstances{}
	truncated := false
	if len(stale) > 0 {
		tis, total, err := api.FetchPages(historyMaxPages, func(offset int) ([]models.TaskInstance, int, error) {
			col, err := h.fetch(ctx, dagId, stale, offset)
			if err != nil {
				return nil, 0, err
			}
			return col.TaskInstances, col.TotalEntries, nil
		})
		if err != nil {
			return nil, false, err
		}
		truncated = total > len(tis)
		for _, ti := range tis {
			fetched[ti.RunId] = append(fetched[ti.RunId], ti)
		}
	}

	wasStale := map[string]bool{}
	for _, id := range stale {
		wasStale[id] = true
	}
	next := make(map[string]loadedRun, len(runs)) // runs that scrolled out are dropped
	byRun = make(RunInstances, len(runs))
	for _, r := range runs {
		entry := h.loaded[r.RunId]
		if wasStale[r.RunId] {
			entry = loadedRun{state: r.State, end: r.EndDate, instances: fetched[r.RunId], partial: truncated}
		}
		next[r.RunId] = entry
		byRun[r.RunId] = entry.instances
		partial = partial || entry.partial
	}
	h.loaded = next
	return byRun, partial, nil
}
