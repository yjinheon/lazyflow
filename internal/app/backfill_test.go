package app

import (
	"context"
	"errors"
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
		if err != nil || from.UTC().Format(time.RFC3339) != c.wantFrom || to.UTC().Format(time.RFC3339) != c.wantTo {
			t.Errorf("%s..%s = %v..%v (%v)", c.from, c.to, from.UTC(), to.UTC(), err)
		}
	}
}

type fakeCalendar struct {
	dag     models.DAGDetails
	perDay  int
	dryErr  error
	total   int // pretended number of runs
	lists   []api.ListOptions
	dryRuns []models.BackfillRequest
}

func (f *fakeCalendar) GetDAGDetails(context.Context, string) (*models.DAGDetails, error) {
	return &f.dag, nil
}

func (f *fakeCalendar) GetDAGRuns(_ context.Context, _ string, opts *api.ListOptions) (*models.DAGRunCollection, error) {
	f.lists = append(f.lists, *opts)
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
	f.dag.TimetablePartitioned = true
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

// Without a trustworthy answer the calendar must say so, not show gaps.
func TestRunCalendarWithoutMissingDates(t *testing.T) {
	now := time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)
	for name, f := range map[string]*fakeCalendar{
		"no schedule":   {dryErr: errors.New("etl has no schedule")},
		"every minute":  {perDay: 1440},
		"too many runs": {perDay: 1, total: 1 << 20},
	} {
		f.dag.TimetablePartitioned = true
		data, err := NewRunCalendar(f).Load(context.Background(), metrics.CalendarPage{DagId: "etl"}, now, false)
		if err != nil || data.NoMissing == "" {
			t.Errorf("%s: reason %q, err %v", name, data.NoMissing, err)
		}
		for day, slots := range data.Days {
			if s, _ := metrics.WorstState(slots); s == metrics.StateMissing {
				t.Errorf("%s: %v shown as missing", name, day)
			}
		}
		if name == "every minute" && len(f.dryRuns) != 1 {
			t.Errorf("asked for 12 weeks of minutes: %d dry runs", len(f.dryRuns))
		}
	}
}
