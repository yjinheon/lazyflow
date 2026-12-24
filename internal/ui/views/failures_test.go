package views

import (
	"strings"
	"testing"
	"time"

	"github.com/yjinheon/lazyflow/pkg/airflow/models"
)

func TestFailuresView(t *testing.T) {
	now := time.Now()
	failure := func(dag string, try int) models.TaskInstance {
		start, end := now.Add(-2*time.Minute), now.Add(-time.Minute)
		return models.TaskInstance{DagId: dag, RunId: "r", TaskId: "t", MapIndex: -1, TryNumber: try, State: "failed", StartDate: &start, EndDate: &end}
	}
	v := NewFailuresView()
	a, b, c := failure("a", 1), failure("b", 1), failure("c", 1)
	v.Update(24*time.Hour, []models.TaskInstance{a, b}, 2)
	v.SetError(KeyOfTry(a), "ValueError: [red]boom")
	v.render(now)
	if got := v.table.GetCell(1, 5).Text; !strings.Contains(got, "boom") || !strings.Contains(got, "[red[]") {
		t.Errorf("error cell=%q, want the text escaped", got)
	}
	if got := v.Unexplained(); len(got) != 1 || got[0].DagId != "b" {
		t.Errorf("unexplained=%v, want b", got)
	}

	// The cursor stays on its failure when a new one arrives on top.
	v.table.Select(2, 0)
	v.Update(24*time.Hour, []models.TaskInstance{c, a, b}, 300)
	if ti, ok := v.Selected(); !ok || ti.DagId != "b" {
		t.Errorf("before drawing: selected %q, want b", ti.DagId)
	}
	v.render(now)
	if ti, ok := v.Selected(); !ok || ti.DagId != "b" {
		t.Errorf("selected %q, want b", ti.DagId)
	}
	if !strings.Contains(v.header.GetText(true), "newest 3 shown") {
		t.Errorf("header hides that the list is cut: %q", v.header.GetText(true))
	}

	// A second try that fails is a new failure with a log of its own.
	v.Update(24*time.Hour, []models.TaskInstance{failure("a", 2)}, 1)
	if len(v.Unexplained()) != 1 {
		t.Error("a new try kept the old error")
	}

	v.CycleWindow(1)
	v.Update(24*time.Hour, nil, 0) // late answer for the old window
	if _, ok := v.Selected(); !ok {
		t.Error("a result for another window replaced the list")
	}
	v.Update(7*24*time.Hour, nil, 0)
	v.render(now)
	if _, ok := v.Selected(); ok || !strings.Contains(v.table.GetCell(1, 0).Text, "No failed tasks") {
		t.Errorf("empty list: %q", v.table.GetCell(1, 0).Text)
	}
}

func TestExplainWaiting(t *testing.T) {
	now := time.Now()
	queued := now.Add(-5 * time.Minute)
	for name, c := range map[string]struct {
		w    Waiting
		want []string
	}{
		"blocked": {Waiting{Asked: true, Blockers: []models.TaskDependency{{Name: "Trigger Rule", Reason: "2 upstream tasks not done"}}},
			[]string{"Trigger Rule", "2 upstream tasks not done"}},
		"not asked yet": {Waiting{}, []string{"Asking Airflow"}},
		"full pool": {Waiting{
			Instance: models.TaskInstance{State: "queued", Pool: "synth", QueuedDttm: &queued},
			Pools:    []models.Pool{{Name: "other"}, {Name: "synth", Slots: 1, OccupiedSlots: 1, QueuedSlots: 4}},
		}, []string{"5m", "worker", "Pool synth: 1 of 1 slots taken, 4 tasks queued"}},
		"run held back": {Waiting{
			Asked: true, Run: models.DAGRun{State: "queued"}, RunningRuns: 1, DAG: models.DAG{MaxActiveRuns: 1, IsPaused: true},
		}, []string{"run itself is still queued", "1 of at most 1 runs", "paused"}},
		"triggerer down": {Waiting{
			Instance: models.TaskInstance{State: "deferred"},
			Health:   &models.HealthInfo{Triggerer: &models.HealthStatus{Status: "unhealthy"}},
		}, []string{"triggerer is not healthy"}},
		"deferred, no health": {Waiting{Instance: models.TaskInstance{State: "deferred"}, Health: &models.HealthInfo{}}, []string{"Deferred"}},
		"done":                {Waiting{Instance: models.TaskInstance{State: "success"}, DAG: models.DAG{IsPaused: true}}, []string{"finished: success"}},
	} {
		got := ExplainWaiting(c.w, now)
		for _, want := range c.want {
			if !strings.Contains(got, want) {
				t.Errorf("%s: %q lacks %q", name, got, want)
			}
		}
	}
}
