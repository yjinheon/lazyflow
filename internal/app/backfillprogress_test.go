package app

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/yjinheon/lazyflow/internal/api"
	"github.com/yjinheon/lazyflow/pkg/airflow/models"
)

// fakeBackfills has one backfill per entry of sizes, oldest first, with that many
// runs. Runs are listed newest first and those below done have succeeded.
type fakeBackfills struct {
	sizes []int
	done  int
	lists []api.ListOptions
}

func backfillStart(i int) time.Time { return time.Date(2026, 1, 1+i, 0, 0, 0, 0, time.UTC) }

func (f *fakeBackfills) ListBackfills(context.Context, string, *api.ListOptions) (*models.BackfillCollection, error) {
	out := &models.BackfillCollection{}
	for i := len(f.sizes) - 1; i >= 0; i-- {
		out.Backfills = append(out.Backfills, models.Backfill{
			ID: i, CreatedAt: backfillStart(i), FromDate: backfillStart(-1), ToDate: backfillStart(99),
		})
	}
	return out, nil
}

func (f *fakeBackfills) GetDAGRuns(_ context.Context, _ string, opts *api.ListOptions) (*models.DAGRunCollection, error) {
	f.lists = append(f.lists, *opts)
	var all []models.DAGRun
	for i := len(f.sizes) - 1; i >= 0; i-- {
		for n := range f.sizes[i] {
			state := "queued"
			if n < f.done {
				state = "success"
			}
			all = append(all, models.DAGRun{
				RunId: fmt.Sprint(i, "/", n), RunType: "backfill", RunAfter: backfillStart(0),
				QueuedAt: backfillStart(i).Add(time.Second), State: state,
			})
		}
	}
	if !opts.UpdatedAtGte.IsZero() {
		all = all[:min(f.done, len(all))]
	}
	page := all[min(opts.Offset, len(all)):]
	return &models.DAGRunCollection{DAGRuns: page[:min(len(page), opts.Limit)], TotalEntries: len(all)}, nil
}

func TestBackfillProgress(t *testing.T) {
	f := &fakeBackfills{sizes: []int{850}}
	p := NewBackfillProgress(f)
	now := backfillStart(30)
	progress := func(now time.Time) (out []string) {
		t.Helper()
		bfs, err := p.Load(context.Background(), "etl", now)
		if err != nil {
			t.Fatal(err)
		}
		for _, bf := range bfs {
			out = append(out, bf.Progress())
		}
		return out
	}
	if got := fmt.Sprint(progress(now)); got != "[0/850]" {
		t.Errorf("first load: %s", got)
	}
	// A poll asks for the changes alone.
	f.done, f.lists = 40, nil
	if got := fmt.Sprint(progress(now.Add(5 * time.Second))); got != "[40/850]" || len(f.lists) != 1 || f.lists[0].UpdatedAtGte.IsZero() {
		t.Errorf("poll: %s with %d requests", got, len(f.lists))
	}
	// Another DAG starts over.
	f.sizes, f.done = []int{3}, 0
	if bfs, err := p.Load(context.Background(), "other", now.Add(6*time.Second)); err != nil || bfs[0].Progress() != "0/3" {
		t.Errorf("another DAG: %+v %v", bfs, err)
	}
	// A poll that could not read all changes is followed by a full load.
	f.sizes, f.done = []int{2600}, 2600
	_ = progress(now.Add(7 * time.Second))
	f.lists = nil
	_ = progress(now.Add(12 * time.Second))
	_ = progress(now.Add(17 * time.Second))
	if len(f.lists) == 0 || !f.lists[len(f.lists)-1].UpdatedAtGte.IsZero() {
		t.Error("changes that were not read stay unread")
	}
	f.done = 40
	f.sizes = []int{100, 9000, 5}
	if got := fmt.Sprint(progress(now.Add(time.Hour))); got != "[5/5+ 40/2495+ 0/0+]" {
		t.Errorf("more runs than are read: %s", got)
	}
}
