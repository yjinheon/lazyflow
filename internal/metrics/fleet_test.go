package metrics

import (
	"testing"
	"time"

	"github.com/yjinheon/lazyflow/pkg/airflow/models"
)

func TestFleet(t *testing.T) {
	now := time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)
	add := func(runs []models.DAGRun, dag, id, state string, ago, took time.Duration) []models.DAGRun {
		r := models.DAGRun{DagId: dag, RunId: id, State: state, StartDate: now.Add(-ago)}
		if state != "running" {
			r.EndDate = r.StartDate.Add(took)
		}
		return append(runs, r)
	}
	var runs []models.DAGRun
	// Three normal 10m runs, then one that has been going for 30m.
	for i, id := range []string{"a", "b", "c"} {
		runs = add(runs, "healthy", id, "success", time.Duration(i+2)*time.Hour, 10*time.Minute)
	}
	runs = add(runs, "healthy", "now", "running", 30*time.Minute, 0)
	runs = add(runs, "broken", "1", "failed", 3*time.Hour, time.Minute)
	runs = add(runs, "broken", "2", "success", 2*time.Hour, time.Minute)
	runs = add(runs, "broken", "old", "success", 48*time.Hour, time.Minute) // outside the window
	// 10x its average but only 20s long: not worth flagging.
	for _, id := range []string{"a", "b", "c", "d", "e"} {
		runs = add(runs, "tiny", id, "success", 5*time.Hour, 2*time.Second)
	}
	runs = add(runs, "tiny", "z", "success", time.Hour, 20*time.Second)
	// Overran by a lot, but two successes are no baseline.
	runs = add(runs, "new", "a", "success", 5*time.Hour, 10*time.Minute)
	runs = add(runs, "new", "b", "success", 4*time.Hour, 10*time.Minute)
	runs = add(runs, "new", "c", "running", 3*time.Hour, 0)
	// Still going, although it started before the window.
	runs = add(runs, "marathon", "a", "running", 30*time.Hour, 0)
	runs = append(runs, models.DAGRun{DagId: "idle", RunId: "q", State: "queued"})

	dags := []models.DAG{
		{DagId: "tiny"}, {DagId: "new"}, {DagId: "idle"}, {DagId: "marathon"},
		{DagId: "healthy"}, {DagId: "broken"}, {DagId: "paused", IsPaused: true},
	}
	rows := Fleet(dags, runs, now.Add(-24*time.Hour), now)

	byID := map[string]FleetRow{}
	var order []string
	for _, r := range rows {
		byID[r.DagId] = r
		order = append(order, r.DagId)
	}
	want := []string{"broken", "healthy", "new", "tiny", "idle", "marathon"}
	if len(order) != len(want) {
		t.Fatalf("order=%v, want %v", order, want)
	}
	for i := range want {
		if order[i] != want[i] {
			t.Fatalf("order=%v, want %v", order, want)
		}
	}
	if r := byID["broken"]; r.Runs != 2 || r.Failed != 1 || r.Average != time.Minute {
		t.Errorf("broken=%+v", r)
	}
	if r := byID["healthy"]; r.Slow != 1 || r.Last.RunId != "now" || r.LastRatio != 3 || r.Running != 1 {
		t.Errorf("healthy=%+v, want its running run flagged at 3x", r)
	}
	for _, id := range []string{"tiny", "new"} {
		if r := byID[id]; r.Slow != 0 || r.LastRatio != 0 {
			t.Errorf("%s flagged as slow: %+v", id, r)
		}
	}
	if byID["marathon"].Running != 1 {
		t.Error("a run older than the window but still going was dropped")
	}
	if _, ok := byID["idle"].SuccessRate(); ok || byID["idle"].Last.RunId != "" {
		t.Errorf("idle=%+v, want no data", byID["idle"])
	}
}

func TestSuccessPercent(t *testing.T) {
	for _, c := range []struct{ success, failed, want int }{{29, 21, 58}, {57, 43, 57}, {999, 1, 99}, {5, 0, 100}} {
		if got := SuccessPercent(c.success, c.failed); got != c.want {
			t.Errorf("%d of %d = %d%%, want %d%%", c.success, c.success+c.failed, got, c.want)
		}
	}
}
