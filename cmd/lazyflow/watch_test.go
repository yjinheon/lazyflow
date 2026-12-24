package main

import (
	"testing"
	"time"

	"github.com/yjinheon/lazyflow/pkg/airflow/models"
)

func TestRunWatch(t *testing.T) {
	old := time.Date(2026, 12, 24, 3, 0, 0, 0, time.UTC)
	run := func(state string, end time.Time) models.DAGRun {
		return models.DAGRun{DagId: "etl", RunId: "r", State: state, EndDate: end}
	}
	other := models.DAGRun{DagId: "other", RunId: "r", State: "failed", EndDate: old}
	rings := func(w *runWatch, runs ...models.DAGRun) int { return len(w.Finished(append(runs, other))) }

	w := &runWatch{}
	w.Opened(run("success", old))
	if rings(w, run("success", old)) != 0 {
		t.Error("rang for a run that had ended before it was opened")
	}
	w.Opened(run("running", time.Time{}))
	if rings(w, run("running", time.Time{})) != 0 {
		t.Error("rang for a running run")
	}
	if rings(w, run("failed", old), run("failed", old)) != 1 || rings(w, run("failed", old)) != 0 {
		t.Error("the end should be told once")
	}

	// A list from before the rerun still shows the end of the last time.
	w.Started(run("failed", old))
	if rings(w, run("failed", old.Add(-time.Hour))) != 0 {
		t.Error("rang for the end before the last one")
	}
	if rings(w, run("failed", old)) != 0 {
		t.Error("rang for the end before the rerun")
	}
	if rings(w, run("queued", time.Time{})) != 0 || rings(w, run("success", old.Add(time.Hour))) != 1 {
		t.Error("the end of the rerun was missed")
	}
}

// A run found running may still be in an old list as ended, before it was rerun.
func TestRunWatchIgnoresEndsBeforeTheStart(t *testing.T) {
	start := time.Date(2026, 12, 24, 3, 0, 0, 0, time.UTC)
	w := &runWatch{}
	w.Opened(models.DAGRun{DagId: "etl", RunId: "r", State: "running", StartDate: start})
	if len(w.Finished([]models.DAGRun{{DagId: "etl", RunId: "r", State: "failed", EndDate: start.Add(-time.Minute)}})) != 0 {
		t.Error("rang for the end before the start")
	}
	if len(w.Finished([]models.DAGRun{{DagId: "etl", RunId: "r", State: "failed", EndDate: start.Add(time.Minute)}})) != 1 {
		t.Error("missed the end")
	}
}

func TestDescribeEnded(t *testing.T) {
	ok, bad := models.DAGRun{DagId: "a", RunId: "r1", State: "success"}, models.DAGRun{DagId: "b", RunId: "r2", State: "failed"}
	for want, runs := range map[string][]models.DAGRun{
		"[green]a ended: success[-]  r1":       {ok},
		"[red]2 runs ended, 1 failed[-]  a, b": {ok, bad},
	} {
		if got := describeEnded(runs); got != want {
			t.Errorf("%q, want %q", got, want)
		}
	}
}
