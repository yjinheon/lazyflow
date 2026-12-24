package metrics

import (
	"testing"
	"time"

	"github.com/yjinheon/lazyflow/pkg/airflow/models"
)

func date(s string) time.Time {
	t, err := time.Parse(time.DateOnly, s)
	if err != nil {
		panic(err)
	}
	return t
}

func at(s string) *time.Time {
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		panic(err)
	}
	return &t
}

func TestBuildCalendarByPartition(t *testing.T) {
	dag := models.DAGDetails{StartDate: at("2026-12-02T00:00:00Z"), Timezone: "Asia/Seoul"}
	dag.TimetablePartitioned = true
	run := func(id, key, state string, start string) models.DAGRun {
		return models.DAGRun{RunId: id, PartitionKey: key, State: state, StartDate: *at(start)}
	}
	due := func(key string) models.DryRunBackfill {
		return models.DryRunBackfill{PartitionKey: key, PartitionDate: at(key + "Z")}
	}
	cal := BuildCalendar(dag, []models.DAGRun{
		run("retry", "2026-12-03T18:00:00", "success", "2026-12-20T00:00:00Z"),
		run("first", "2026-12-03T18:00:00", "failed", "2026-12-03T18:00:00Z"),
		run("bad", "2026-12-04T18:00:00", "failed", "2026-12-04T18:00:00Z"),
	}, []models.DryRunBackfill{
		due("2026-12-01T18:00:00"), // before the DAG started
		due("2026-12-02T18:00:00"),
		due("2026-12-04T18:00:00"), // due because it failed, not because it is missing
	})

	for day, want := range map[string]string{
		"2026-12-01": "", "2026-12-02": StateMissing, "2026-12-03": "success", "2026-12-04": "failed", "2026-12-05": "",
	} {
		if got, _ := WorstState(cal[date(day)]); got != want {
			t.Errorf("%s: %q, want %q", day, got, want)
		}
	}
	if slots := cal[date("2026-12-03")]; len(slots) != 1 || slots[0].Run.RunId != "retry" {
		t.Errorf("a partition with two runs should show the later one: %+v", slots)
	}
}

// 15:00 UTC is already the next day in Seoul.
func TestBuildCalendarUsesTheDAGsZone(t *testing.T) {
	dag := models.DAGDetails{Timezone: "Asia/Seoul"}
	cal := BuildCalendar(dag, []models.DAGRun{
		{RunId: "a", LogicalDate: *at("2026-12-03T15:00:00Z"), State: "success"},
		{RunId: "2020-01-01 by hand", RunAfter: *at("2026-12-04T03:00:00Z"), State: "failed"},
	}, []models.DryRunBackfill{{LogicalDate: at("2026-12-03T15:00:00Z")}, {LogicalDate: at("2026-12-04T15:00:00Z")}})

	if got, n := WorstState(cal[date("2026-12-04")]); got != "failed" || n != 1 || len(cal[date("2026-12-04")]) != 2 {
		t.Errorf("4th: %d %s of %d, want 1 failed of 2", n, got, len(cal[date("2026-12-04")]))
	}
	if got, _ := WorstState(cal[date("2026-12-05")]); got != StateMissing {
		t.Errorf("5th: %q, want missing", got)
	}
	if len(cal) != 2 {
		t.Errorf("days=%v", cal)
	}
}

func TestCountBackfillRuns(t *testing.T) {
	bfs := []models.Backfill{
		{ID: 2, FromDate: *at("2026-12-01T00:00:00Z"), ToDate: *at("2026-12-05T00:00:00Z"), CreatedAt: *at("2026-12-20T00:00:00Z")},
		{ID: 1, FromDate: *at("2026-12-01T00:00:00Z"), ToDate: *at("2026-12-10T00:00:00Z"), CreatedAt: *at("2026-12-15T00:00:00Z"), TotalRuns: 99},
	}
	run := func(due, queued, state string) models.DAGRun { // partitioned: no logical date
		return models.DAGRun{RunType: "backfill", RunAfter: *at(due), QueuedAt: *at(queued), State: state}
	}
	CountBackfillRuns(bfs, []models.DAGRun{
		run("2026-12-02T18:00:00Z", "2026-12-15T00:00:01Z", "failed"),
		run("2026-12-02T18:00:00Z", "2026-12-20T00:00:01Z", "success"), // the later backfill ran it again
		run("2026-12-08T18:00:00Z", "2026-12-20T00:00:01Z", "running"), // out of its range, so the first one's
		run("2026-12-03T18:00:00Z", "2026-12-14T00:00:00Z", "success"), // of a backfill that is not listed
		{RunType: "scheduled", RunAfter: *at("2026-12-04T00:00:00Z"), State: "success"},
	})
	if b := bfs[0]; b.TotalRuns != 1 || b.CompletedRuns != 1 {
		t.Errorf("#2: %+v", b)
	}
	if b := bfs[1]; b.TotalRuns != 2 || b.FailedRuns != 1 || b.RunningRuns != 1 {
		t.Errorf("#1: %+v", b)
	}
}
