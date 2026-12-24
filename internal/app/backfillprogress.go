package app

import (
	"context"
	"sync"
	"time"

	"github.com/yjinheon/lazyflow/internal/api"
	"github.com/yjinheon/lazyflow/internal/metrics"
	"github.com/yjinheon/lazyflow/pkg/airflow/models"
)

const (
	backfillMaxPages    = 25
	backfillReloadEvery = 10 * time.Minute // notices deleted runs
)

// BackfillClient is what BackfillProgress needs of the API.
type BackfillClient interface {
	ListBackfills(ctx context.Context, dagId string, opts *api.ListOptions) (*models.BackfillCollection, error)
	GetDAGRuns(ctx context.Context, dagId string, opts *api.ListOptions) (*models.DAGRunCollection, error)
}

// BackfillProgress loads the backfills of a DAG with their progress. A backfill
// can have thousands of runs, so it keeps them and then only asks for changes.
type BackfillProgress struct {
	client BackfillClient

	mu        sync.Mutex
	dagId     string
	runs      map[string]models.DAGRun
	truncated bool
	lastFull  time.Time
	lastSync  time.Time
}

func NewBackfillProgress(client BackfillClient) *BackfillProgress {
	return &BackfillProgress{client: client}
}

// Load returns the backfills, newest first.
func (p *BackfillProgress) Load(ctx context.Context, dagId string, now time.Time) ([]models.Backfill, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	col, err := p.client.ListBackfills(ctx, dagId, &api.ListOptions{Limit: 50, OrderBy: "-id"})
	if err != nil || len(col.Backfills) == 0 {
		return nil, err
	}

	full := dagId != p.dagId || now.Sub(p.lastFull) >= backfillReloadEvery
	opts := api.ListOptions{Limit: api.PageSize, OrderBy: "-id", RunTypes: []string{"backfill"}}
	if !full {
		opts.UpdatedAtGte = p.lastSync.Add(-runSyncOverlap)
	}
	changed, total, err := api.FetchPages(backfillMaxPages, func(offset int) ([]models.DAGRun, int, error) {
		opts.Offset = offset
		page, err := p.client.GetDAGRuns(ctx, dagId, &opts)
		if err != nil {
			return nil, 0, err
		}
		return page.DAGRuns, page.TotalEntries, nil
	})
	if err != nil {
		return nil, err
	}
	cut := total > len(changed)
	if full {
		p.dagId, p.runs, p.truncated, p.lastFull = dagId, make(map[string]models.DAGRun, len(changed)), cut, now
	} else if cut {
		p.lastFull = time.Time{} // some changes were not read: reload next time
	}
	for _, r := range changed {
		p.runs[r.RunId] = r
	}
	p.lastSync = now

	runs := make([]models.DAGRun, 0, len(p.runs))
	oldest := now
	for _, r := range p.runs {
		runs = append(runs, r)
		if !r.QueuedAt.IsZero() && r.QueuedAt.Before(oldest) {
			oldest = r.QueuedAt
		}
	}
	metrics.CountBackfillRuns(col.Backfills, runs)
	for i := range col.Backfills {
		// The runs left out are the oldest, and a backfill creates its own at once.
		col.Backfills[i].MoreRuns = p.truncated && !col.Backfills[i].CreatedAt.After(oldest)
	}
	return col.Backfills, nil
}
