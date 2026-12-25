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

// Every machine's own zone would make these tests differ.
func init() { time.Local = time.FixedZone("KST", 9*3600) }

func TestCronRunsPerDay(t *testing.T) {
	for summary, want := range map[string]int{
		"0 3 * * *": 1, "0 0 * * 0": 1, "0,30 9 * * *": 2, "0 * * * *": 24, "*/15 9-16/2 * * 1-5": 16,
		"30/10 22-1 * * *": 12, "* * * * *": 1440, "0 3 * * *, 0 15 * * *": 2,
		"@once": -1, "@continuous": -1, "1 day, 0:00:00": -1, "0:30:00": -1, "Asset": -1, "None": -1, "": -1,
		"Asset or 0 3 * * *": -1, "5 events in the year": -1, "*/0 * * * *": -1, "0 0 * * * 30": -1,
	} {
		got, ok := CronRunsPerDay(summary)
		if !ok {
			got = -1
		}
		if got != want {
			t.Errorf("%q: %d, want %d", summary, got, want)
		}
	}
}

func TestBuildCalendarByPartition(t *testing.T) {
	dag := models.DAGDetails{StartDate: at("2026-12-02T00:00:00Z"), EndDate: at("2026-12-05T00:00:00Z")}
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
		due("2026-12-05T18:00:00"), // after it ended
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
func TestBuildCalendarUsesLocalDays(t *testing.T) {
	cal := BuildCalendar(models.DAGDetails{}, []models.DAGRun{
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
