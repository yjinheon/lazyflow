package app

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/yjinheon/lazyflow/internal/api"
	"github.com/yjinheon/lazyflow/internal/metrics"
	"github.com/yjinheon/lazyflow/pkg/airflow/models"
)

func TestBackfillRange(t *testing.T) {
	seoul := time.FixedZone("KST", 9*3600)
	now := time.Date(2026, 12, 24, 3, 0, 0, 0, time.UTC)
	for _, c := range []struct {
		from, to, wantFrom, wantTo, wantErr string
	}{
		{from: "2026-12-01", to: "2026-12-01", wantFrom: "2026-11-30T15:00:00Z", wantTo: "2026-12-01T14:59:59Z"},
		{from: " 2026-12-01T06:00:00Z ", to: "2026-12-02", wantFrom: "2026-12-01T06:00:00Z", wantTo: "2026-12-02T14:59:59Z"},
		// Airflow would write this zone into the partition key.
		{from: "2026-12-01T03:00:00+09:00", to: "2026-12-01", wantFrom: "2026-11-30T18:00:00Z", wantTo: "2026-12-01T14:59:59Z"},
		{from: "2026-12-20", to: "2027-01-31", wantFrom: "2026-12-19T15:00:00Z", wantTo: "2026-12-24T03:00:00Z"},
		{from: "2026-12-02", to: "2026-12-01", wantErr: "ends before"},
		{from: "2026-12-26", to: "2026-12-27", wantErr: "future"},
		{from: "12/01", to: "2026-12-01", wantErr: "from"},
		{from: "2026-12-01", to: "", wantErr: "to"},
	} {
		from, to, err := BackfillRange(c.from, c.to, seoul, now)
		if c.wantErr != "" {
			if err == nil || !strings.Contains(err.Error(), c.wantErr) {
				t.Errorf("%s..%s: err=%v, want %q", c.from, c.to, err, c.wantErr)
			}
			continue
		}
		if err != nil || from.Format(time.RFC3339) != c.wantFrom || to.Format(time.RFC3339) != c.wantTo {
			t.Errorf("%s..%s = %v..%v (%v)", c.from, c.to, from, to, err)
		}
	}
}

type fakeCalendar struct {
	dag     models.DAGDetails
	perDay  int
	dryErr  error
	total   int            // pretended number of runs
	refuse  string         // a run type it answers 422 to
	undated *models.DAGRun // answers the queries by run_after
	lists   []api.ListOptions
	dryRuns []models.BackfillRequest
}

func (f *fakeCalendar) GetDAGDetails(context.Context, string) (*models.DAGDetails, error) {
	return &f.dag, nil
}

func (f *fakeCalendar) GetDAGRuns(_ context.Context, _ string, opts *api.ListOptions) (*models.DAGRunCollection, error) {
	f.lists = append(f.lists, *opts)
	if f.refuse != "" && slices.Contains(opts.RunTypes, f.refuse) {
		return nil, &api.StatusError{Code: 422}
	}
	if f.undated != nil && !opts.RunAfterGte.IsZero() {
		return &models.DAGRunCollection{DAGRuns: []models.DAGRun{*f.undated}, TotalEntries: 1}, nil
	}
	r := models.DAGRun{RunId: "r", PartitionKey: "2026-12-22T18:00:00", State: "success"}
	if !opts.UpdatedAtGte.IsZero() {
		r.State = "failed"
	}
	return &models.DAGRunCollection{DAGRuns: []models.DAGRun{r}, TotalEntries: max(f.total, 1)}, nil
}

func (f *fakeCalendar) DryRunBackfill(_ context.Context, body models.BackfillRequest) (*models.DryRunResponse, error) {
	f.dryRuns = append(f.dryRuns, body)
	if f.dryErr != nil {
		return nil, f.dryErr
	}
	out := &models.DryRunResponse{}
	for i := range f.perDay {
		day := time.Date(2026, 12, 21, 18, i, 0, 0, time.UTC)
		out.Backfills = append(out.Backfills, models.DryRunBackfill{PartitionKey: day.Format("2006-01-02T15:04:05"), PartitionDate: &day})
	}
	return out, nil
}

func TestRunCalendarLoad(t *testing.T) {
	now := time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC) // a Thursday
	day := func(d int) time.Time { return time.Date(2026, 12, d, 0, 0, 0, 0, time.UTC) }
	f := &fakeCalendar{perDay: 1}
	f.dag.TimetablePartitioned, f.dag.TimetableSummary = true, "0 3 * * *"
	c := NewRunCalendar(f)
	page := metrics.CalendarPage{DagId: "etl"}
	ctx := context.Background()

	data, err := c.Load(ctx, page, now, false)
	if err != nil {
		t.Fatal(err)
	}
	if want := day(21).AddDate(0, 0, -77); !data.First.Equal(want) || !data.Today.Equal(day(24)) {
		t.Errorf("page from %v to %v, want %v on", data.First, data.Today, want)
	}
	if s, _ := metrics.WorstState(data.Days[day(21)]); s != metrics.StateMissing {
		t.Errorf("21st: %q, want missing", s)
	}
	if last := f.dryRuns[len(f.dryRuns)-1]; last.Reprocess != models.ReprocessFailed || last.ToDate.After(now) {
		t.Errorf("dry run=%+v", last)
	}
	if f.lists[0].RunAfterGte.IsZero() || !f.lists[0].LogicalDateGte.IsZero() {
		t.Errorf("runs of a partitioned DAG have no logical date to filter on: %+v", f.lists[0])
	}

	// Polling only reads changes and keeps the missing dates.
	lists, dryRuns := len(f.lists), len(f.dryRuns)
	data, err = c.Load(ctx, page, now.Add(10*time.Second), false)
	if err != nil || len(f.lists) != lists+1 || f.lists[lists].UpdatedAtGte.IsZero() || len(f.dryRuns) != dryRuns {
		t.Errorf("poll: %d lists, %d dry runs, err=%v", len(f.lists)-lists, len(f.dryRuns)-dryRuns, err)
	}
	if s, _ := metrics.WorstState(data.Days[day(22)]); s != "failed" {
		t.Errorf("22nd after a change: %q", s)
	}
	if s, _ := metrics.WorstState(data.Days[day(21)]); s != metrics.StateMissing {
		t.Errorf("21st after a poll: %q", s)
	}
	if _, _ = c.Load(ctx, page, now.Add(20*time.Second), true); len(f.dryRuns) == dryRuns {
		t.Error("a fresh load did not look up missing dates")
	}
	if data, _ = c.Load(ctx, metrics.CalendarPage{DagId: "etl", Back: 1}, now, false); !data.First.Equal(day(21).AddDate(0, 0, -161)) {
		t.Errorf("older page starts %v", data.First)
	}
}

// Runs without a logical date, or due on another day than their partition, need a
// query of their own.
func TestRunCalendarFindsUndatedRuns(t *testing.T) {
	now := time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)
	for _, c := range []struct {
		schedule    string
		partitioned bool
		back        int
		want        string // the second query
	}{
		{schedule: "Asset", want: "in the page, types []"},
		{schedule: "0 3 * * *", want: "in the page, types [manual asset_triggered asset_materialization]"},
		{schedule: "0 3 * * *", partitioned: true},
		{schedule: "0 3 * * *", partitioned: true, back: 1, want: "after the page, types [manual asset_triggered asset_materialization]"},
	} {
		f := &fakeCalendar{}
		f.dag.TimetableSummary, f.dag.TimetablePartitioned = c.schedule, c.partitioned
		if _, err := NewRunCalendar(f).Load(context.Background(), metrics.CalendarPage{DagId: "etl", Back: c.back}, now, false); err != nil {
			t.Fatal(err)
		}
		got := ""
		if len(f.lists) > 1 {
			got = "in the page"
			if f.lists[1].RunAfterLte.IsZero() && f.lists[1].RunAfterGte.Equal(f.lists[0].RunAfterLte) {
				got = "after the page"
			}
			got += fmt.Sprintf(", types %v", f.lists[1].RunTypes)
		}
		if got != c.want || f.lists[0].LogicalDateGte.IsZero() != c.partitioned {
			t.Errorf("%+v: second query %q, first %+v", c, got, f.lists[0])
		}
	}
}

// Airflow 3.1 does not know the run type for materialized assets.
func TestRunCalendarOnOlderAirflow(t *testing.T) {
	now := time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)
	f := &fakeCalendar{refuse: "asset_materialization"}
	f.dag.TimetableSummary = "0 3 * * *"
	c := NewRunCalendar(f)
	for i := range 2 {
		f.lists = nil
		if _, err := c.Load(context.Background(), metrics.CalendarPage{DagId: "etl"}, now, false); err != nil {
			t.Fatal(err)
		}
		if want := 3 - i; len(f.lists) != want { // refused once, then remembered
			t.Errorf("load %d: %d requests, want %d", i, len(f.lists), want)
		}
	}
	f.refuse = "manual"
	if _, err := c.Load(context.Background(), metrics.CalendarPage{DagId: "etl"}, now, true); err == nil {
		t.Error("another refusal was hidden")
	}
}

// Every query's runs must show, and any of them being cut off must be told.
func TestRunCalendarMergesItsQueries(t *testing.T) {
	now := time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)
	f := &fakeCalendar{undated: &models.DAGRun{RunId: "by asset", RunAfter: now, State: "success"}}
	f.dag.TimetableSummary = "Asset"
	data, err := NewRunCalendar(f).Load(context.Background(), metrics.CalendarPage{DagId: "etl"}, now, false)
	if err != nil {
		t.Fatal(err)
	}
	if s, _ := metrics.WorstState(data.Days[time.Date(2026, 12, 24, 0, 0, 0, 0, time.UTC)]); s != "success" || data.Truncated {
		t.Errorf("the run without a logical date: %q, truncated %v", s, data.Truncated)
	}
	f.total = 1 << 20 // of the first query only
	data, _ = NewRunCalendar(f).Load(context.Background(), metrics.CalendarPage{DagId: "etl"}, now, false)
	if !data.Truncated || data.NoMissing == "" {
		t.Error("a cut-off first query went unnoticed")
	}
}

// Without a trustworthy answer the calendar must say so, not show gaps.
func TestRunCalendarWithoutMissingDates(t *testing.T) {
	now := time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)
	for name, f := range map[string]*fakeCalendar{
		"refused":          {dryErr: errors.New("no")},
		"* * * * *":        {perDay: 1},
		"@once":            {perDay: 1},
		"1 day, 0:00:00":   {perDay: 1},
		"*/1 9-15 * * 1-5": {perDay: 1},
		"too many runs":    {perDay: 1, total: 1 << 20},
	} {
		f.dag.TimetablePartitioned, f.dag.TimetableSummary = true, name
		asked := name == "refused" || name == "too many runs"
		if asked {
			f.dag.TimetableSummary = "0 3 * * *"
		}
		data, err := NewRunCalendar(f).Load(context.Background(), metrics.CalendarPage{DagId: "etl"}, now, false)
		if err != nil || data.NoMissing == "" {
			t.Errorf("%s: reason %q, err %v", name, data.NoMissing, err)
		}
		for day, slots := range data.Days {
			if s, _ := metrics.WorstState(slots); s == metrics.StateMissing {
				t.Errorf("%s: %v shown as missing", name, day)
			}
		}
		if (len(f.dryRuns) > 0) != asked {
			t.Errorf("%s: %d dry runs", name, len(f.dryRuns))
		}
	}
}
