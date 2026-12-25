package app

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/yjinheon/lazyflow/pkg/airflow/models"
)

// fakeInstances serves perRun instances for each run, paged like the API.
type fakeInstances struct {
	perRun int
	state  string
	asked  [][]string // run ids of every first page
	calls  int
}

func (f *fakeInstances) fetch(_ context.Context, dagId string, runIds []string, offset int) (*models.TaskInstanceCollection, error) {
	f.calls++
	if offset == 0 {
		f.asked = append(f.asked, slices.Clone(runIds))
	}
	var all []models.TaskInstance
	for _, id := range runIds {
		for i := range f.perRun {
			all = append(all, models.TaskInstance{DagId: dagId, RunId: id, TaskId: fmt.Sprint(i), State: f.state})
		}
	}
	page := all[min(offset, len(all)):min(offset+100, len(all))]
	return &models.TaskInstanceCollection{TaskInstances: page, TotalEntries: len(all)}, nil
}

func TestRunHistoryFetchesFinishedRunsOnce(t *testing.T) {
	now := time.Date(2026, 12, 24, 10, 0, 0, 0, time.UTC)
	f := &fakeInstances{perRun: 1, state: "success"}
	h := NewRunHistory(f.fetch)
	load := func(dag string, at time.Time, runs ...models.DAGRun) HistoryLoad {
		t.Helper()
		got, err := h.Load(context.Background(), dag, runs, at)
		if err != nil || got.Partial {
			t.Fatalf("Load: partial=%v err=%v", got.Partial, err)
		}
		return got
	}
	done := models.DAGRun{RunId: "done", State: "success", EndDate: now}
	live := models.DAGRun{RunId: "live", State: "running"}

	if got := load("etl", now, done, live); len(got.Instances["done"]) != 1 || len(got.Fetched) != 2 {
		t.Fatalf("first load=%+v", got)
	}
	if got := load("etl", now, done, live); len(got.Instances["done"]) != 1 || !slices.Equal(got.Fetched, []string{"live"}) {
		t.Fatalf("second load=%+v, want done kept and only live fetched", got)
	}
	// The finished run is cleared, reruns and fails.
	f.state = "failed"
	done.State, done.EndDate = "failed", now.Add(time.Hour)
	if got := load("etl", now, done); got.Instances["done"][0].State != "failed" {
		t.Fatal("a rerun kept its old state")
	}
	// Its task is marked as success, which leaves the run as it was.
	f.state = "success"
	if got := load("etl", now.Add(historyReloadEvery), done); got.Instances["done"][0].State != "success" {
		t.Fatal("a changed task stayed out of date")
	}
	f.state = "skipped"
	h.Reset()
	if got := load("etl", now.Add(historyReloadEvery), done); got.Instances["done"][0].State != "skipped" {
		t.Fatal("Reset did not reload")
	}
	load("other", now, done) // same run id, another DAG

	want := [][]string{{"live", "done"}, {"live"}, {"done"}, {"done"}, {"done"}, {"done"}}
	if !slices.EqualFunc(f.asked, want, slices.Equal) {
		t.Fatalf("requested %v, want %v", f.asked, want)
	}
}

// Twenty runs of 250 tasks are more than one Load reads. Every Load must get
// further, newest runs first, until nothing is missing.
func TestRunHistoryFillsLargeDAGOverSeveralLoads(t *testing.T) {
	now := time.Now()
	var runs []models.DAGRun
	for i := range 20 {
		runs = append(runs, models.DAGRun{RunId: fmt.Sprint(i), State: "success", EndDate: now})
	}
	f := &fakeInstances{perRun: 250}
	h := NewRunHistory(f.fetch)
	held := 0
	for n := 1; ; n++ {
		before := f.calls
		got, err := h.Load(context.Background(), "etl", runs, now)
		if err != nil {
			t.Fatal(err)
		}
		if f.calls-before > 2*historyMaxPages {
			t.Fatalf("load %d made %d requests", n, f.calls-before)
		}
		if n == 1 && len(got.Instances["19"]) != 250 {
			t.Fatal("the newest run should come first")
		}
		for id, tis := range got.Instances {
			if len(tis) != 250 {
				t.Fatalf("run %s has %d of 250 instances", id, len(tis))
			}
		}
		if !got.Partial {
			if len(got.Instances) != 20 {
				t.Fatalf("complete with %d runs", len(got.Instances))
			}
			break
		}
		if len(got.Instances) <= held {
			t.Fatalf("load %d made no progress: %d runs", n, held)
		}
		held = len(got.Instances)
	}
	before := f.calls
	if _, err := h.Load(context.Background(), "etl", runs, now); err != nil || f.calls != before {
		t.Fatalf("a filled history was fetched again (err=%v)", err)
	}
}

func TestRunHistoryReportsWhatItCannotLoad(t *testing.T) {
	runs := []models.DAGRun{{RunId: "huge", State: "success", EndDate: time.Now()}}
	f := &fakeInstances{perRun: 5000}
	h := NewRunHistory(f.fetch)
	for range 2 {
		if got, err := h.Load(context.Background(), "etl", runs, time.Now()); err != nil || !got.Partial {
			t.Fatalf("partial=%v err=%v, want partial", got.Partial, err)
		}
	}
	if f.calls != historyMaxPages {
		t.Errorf("a run too large to load was read %d times over", f.calls/historyMaxPages)
	}

	h = NewRunHistory(func(context.Context, string, []string, int) (*models.TaskInstanceCollection, error) {
		return nil, errors.New("down")
	})
	if _, err := h.Load(context.Background(), "etl", runs, time.Now()); err == nil {
		t.Fatal("a failed fetch must be reported, not shown as an empty run")
	}
}
