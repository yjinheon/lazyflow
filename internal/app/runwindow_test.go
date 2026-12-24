package app

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/yjinheon/lazyflow/internal/api"
	"github.com/yjinheon/lazyflow/pkg/airflow/models"
)

// fakeAirflow serves runs the way the API does: filtered, paged, and clamped
// to 100 per page.
type fakeAirflow struct {
	runs    []models.DAGRun
	updated map[string]time.Time
	calls   int
	err     error
}

func (f *fakeAirflow) list(_ context.Context, o *api.ListOptions) (*models.DAGRunCollection, error) {
	f.calls++
	if f.err != nil {
		return nil, f.err
	}
	var match []models.DAGRun
	for _, r := range f.runs {
		if !r.RunAfter.Before(o.RunAfterGte) && !f.updated[r.RunId].Before(o.UpdatedAtGte) {
			match = append(match, r)
		}
	}
	end := min(o.Offset+min(o.Limit, 100), len(match))
	return &models.DAGRunCollection{DAGRuns: match[min(o.Offset, end):end], TotalEntries: len(match)}, nil
}

func countFailed(runs []models.DAGRun) (n int) {
	for _, r := range runs {
		if r.State == "failed" {
			n++
		}
	}
	return n
}

func TestRunWindowSync(t *testing.T) {
	now := time.Date(2026, 8, 1, 12, 0, 0, 0, time.UTC)
	f := &fakeAirflow{updated: map[string]time.Time{}}
	for i := range 250 {
		id := fmt.Sprintf("r%d", i)
		// No LogicalDate: asset-triggered runs have none and must still count.
		f.runs = append(f.runs, models.DAGRun{DagId: "etl", RunId: id, State: "success", RunAfter: now.Add(-time.Duration(i+1) * time.Minute)})
		f.updated[id] = now.Add(-time.Hour)
	}
	w := NewRunWindow(f.list, 24*time.Hour)

	got, err := w.Sync(context.Background(), now)
	if err != nil || len(got.Runs) != 250 || got.Truncated || f.calls != 3 {
		t.Fatalf("full load: runs=%d truncated=%v calls=%d err=%v", len(got.Runs), got.Truncated, f.calls, err)
	}

	// One run changes: a single request picks it up and keeps the rest.
	f.runs[0].State = "failed"
	f.updated["r0"] = now.Add(5 * time.Second)
	got, err = w.Sync(context.Background(), now.Add(10*time.Second))
	if err != nil || len(got.Runs) != 250 || countFailed(got.Runs) != 1 || len(got.Changed) != 1 || f.calls != 4 {
		t.Fatalf("incremental: runs=%d failed=%d changed=%d calls=%d err=%v",
			len(got.Runs), countFailed(got.Runs), len(got.Changed), f.calls, err)
	}

	// An outage must not lose changes made while it lasted.
	f.err = errors.New("down")
	if _, err := w.Sync(context.Background(), now.Add(time.Hour)); err == nil {
		t.Fatal("expected the fetch error")
	}
	f.err = nil
	f.runs[1].State = "failed"
	f.updated["r1"] = now.Add(time.Minute)
	if got, _ = w.Sync(context.Background(), now.Add(2*time.Hour)); countFailed(got.Runs) != 2 {
		t.Fatalf("after outage failed=%d, want 2", countFailed(got.Runs))
	}

	// Runs age out of the window; a reset drops ones deleted on the server.
	f.runs = f.runs[:10]
	w.Reset()
	if got, _ = w.Sync(context.Background(), now.Add(2*time.Hour)); len(got.Runs) != 10 {
		t.Fatalf("after reset runs=%d, want 10", len(got.Runs))
	}
	if got, _ = w.Sync(context.Background(), now.Add(48*time.Hour)); len(got.Runs) != 0 {
		t.Fatalf("aged-out runs=%d, want 0", len(got.Runs))
	}
}

func TestRunWindowTruncates(t *testing.T) {
	now := time.Now()
	f := &fakeAirflow{updated: map[string]time.Time{}}
	for i := range 1200 {
		f.runs = append(f.runs, models.DAGRun{DagId: "etl", RunId: fmt.Sprint(i), RunAfter: now})
	}
	got, err := NewRunWindow(f.list, time.Hour).Sync(context.Background(), now)
	if err != nil || len(got.Runs) != 1000 || !got.Truncated {
		t.Fatalf("runs=%d truncated=%v err=%v", len(got.Runs), got.Truncated, err)
	}
}

// Reset is called from the UI goroutine, so a slow fetch must not block it.
func TestRunWindowResetDoesNotBlock(t *testing.T) {
	started, release := make(chan struct{}), make(chan struct{})
	w := NewRunWindow(func(context.Context, *api.ListOptions) (*models.DAGRunCollection, error) {
		close(started)
		<-release
		return &models.DAGRunCollection{}, nil
	}, time.Hour)
	go func() { _, _ = w.Sync(context.Background(), time.Now()) }()
	<-started
	defer close(release)

	done := make(chan struct{})
	go func() { w.Reset(); close(done) }()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("Reset blocked on an in-flight Sync")
	}
}
