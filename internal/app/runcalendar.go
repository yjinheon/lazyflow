package app

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"sync"
	"time"

	"github.com/yjinheon/lazyflow/internal/api"
	"github.com/yjinheon/lazyflow/internal/metrics"
	"github.com/yjinheon/lazyflow/pkg/airflow/models"
)

const (
	calendarMaxPages = 25
	// calendarReloadEvery bounds how long new due dates and deleted runs go
	// unnoticed.
	calendarReloadEvery = 10 * time.Minute
	// calendarMaxPerDay is the most scheduled runs a day for which missing ones
	// are looked up: Airflow runs a database query for each date.
	calendarMaxPerDay = 24
)

// CalendarClient is what RunCalendar needs of the API.
type CalendarClient interface {
	GetDAGDetails(ctx context.Context, dagId string) (*models.DAGDetails, error)
	GetDAGRuns(ctx context.Context, dagId string, opts *api.ListOptions) (*models.DAGRunCollection, error)
	DryRunBackfill(ctx context.Context, body models.BackfillRequest) (*models.DryRunResponse, error)
}

// RunCalendar loads the runs of a DAG by date, along with the dates that lack one.
// Loading a page again only asks for what changed, so it is cheap to poll.
type RunCalendar struct {
	client CalendarClient

	mu        sync.Mutex
	page      metrics.CalendarPage
	dag       models.DAGDetails
	runs      map[string]models.DAGRun
	due       []models.DryRunBackfill
	noMissing string
	truncated bool
	lastFull  time.Time
	lastSync  time.Time
	// noMaterialized is set once Airflow has refused that run type.
	noMaterialized bool
}

func NewRunCalendar(client CalendarClient) *RunCalendar { return &RunCalendar{client: client} }

// Load returns a page. fresh reads all of it again.
func (c *RunCalendar) Load(ctx context.Context, page metrics.CalendarPage, now time.Time, fresh bool) (metrics.CalendarData, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	full := fresh || page != c.page || now.Sub(c.lastFull) >= calendarReloadEvery
	dag := c.dag
	if full {
		details, err := c.client.GetDAGDetails(ctx, page.DagId)
		if err != nil {
			return metrics.CalendarData{}, err
		}
		dag = *details
	}

	loc := dag.Location()
	today := metrics.Day(now, loc)
	monday := today.AddDate(0, 0, -(int(today.Weekday())+6)%7)
	first := monday.AddDate(0, 0, -7*(metrics.CalendarWeeks*(page.Back+1)-1))
	start, end := inZone(first, loc), inZone(first.AddDate(0, 0, 7*metrics.CalendarWeeks), loc).Add(-time.Second)
	if end.After(now) {
		end = now
	}

	var changed []models.DAGRun
	truncated := false
	for _, opts := range calendarQueries(dag.DAG, page, start, end) {
		opts.Limit, opts.OrderBy = api.PageSize, "-id"
		if !full {
			opts.UpdatedAtGte = c.lastSync.Add(-runSyncOverlap)
		}
		if c.noMaterialized {
			opts.RunTypes = withoutMaterialized(opts.RunTypes)
		}
		runs, total, err := c.list(ctx, page.DagId, opts)
		if status := (*api.StatusError)(nil); errors.As(err, &status) && status.Code == http.StatusUnprocessableEntity &&
			slices.Contains(opts.RunTypes, materialized) {
			opts.RunTypes = withoutMaterialized(opts.RunTypes)
			if runs, total, err = c.list(ctx, page.DagId, opts); err == nil {
				c.noMaterialized = true
			}
		}
		if err != nil {
			return metrics.CalendarData{}, err
		}
		changed = append(changed, runs...)
		truncated = truncated || total > len(runs)
	}

	if full {
		due, reason := c.findDue(ctx, dag, start, end)
		if ctx.Err() != nil {
			return metrics.CalendarData{}, ctx.Err()
		}
		c.page, c.dag, c.due, c.noMissing = page, dag, due, reason
		c.runs = make(map[string]models.DAGRun, len(changed))
		c.truncated, c.lastFull = truncated, now
		if c.truncated { // a date without a known run may well have one
			c.due, c.noMissing = nil, "the page has too many runs"
		}
	}
	for _, r := range changed {
		c.runs[r.RunId] = r
	}
	c.lastSync = now

	runs := make([]models.DAGRun, 0, len(c.runs))
	for _, r := range c.runs {
		runs = append(runs, r)
	}
	return metrics.CalendarData{
		CalendarPage: page, First: first, Today: today, Zone: loc,
		Days:      metrics.BuildCalendar(c.dag, runs, c.due),
		Truncated: c.truncated, NoMissing: c.noMissing,
	}, nil
}

func (c *RunCalendar) list(ctx context.Context, dagId string, opts api.ListOptions) ([]models.DAGRun, int, error) {
	return api.FetchPages(calendarMaxPages, func(offset int) ([]models.DAGRun, int, error) {
		opts.Offset = offset
		col, err := c.client.GetDAGRuns(ctx, dagId, &opts)
		if err != nil {
			return nil, 0, err
		}
		return col.DAGRuns, col.TotalEntries, nil
	})
}

// materialized is a run type that Airflow has since 3.2. Older versions refuse a
// request that names it.
const materialized = "asset_materialization"

// unscheduled lists the run types whose run_after is when they were triggered.
var unscheduled = []string{"manual", "asset_triggered", materialized}

func withoutMaterialized(types []string) []string {
	return slices.DeleteFunc(slices.Clone(types), func(t string) bool { return t == materialized })
}

// calendarQueries returns the filters that together find the runs of a page.
func calendarQueries(dag models.DAG, page metrics.CalendarPage, start, end time.Time) []api.ListOptions {
	if dag.TimetablePartitioned {
		queries := []api.ListOptions{{RunAfterGte: start, RunAfterLte: end}}
		if page.Back > 0 {
			// Partitions run by hand or for an asset are due when they were
			// triggered, not on their date.
			queries = append(queries, api.ListOptions{RunAfterGte: end, RunTypes: unscheduled})
		}
		return queries
	}
	// Runs triggered by an asset, and some by hand, have no logical date.
	undated := api.ListOptions{RunAfterGte: start, RunAfterLte: end}
	if _, ok := metrics.CronRunsPerDay(dag.TimetableSummary); ok {
		undated.RunTypes = unscheduled
	}
	return []api.ListOptions{{LogicalDateGte: start, LogicalDateLte: end}, undated}
}

// findDue asks Airflow for the dates without a successful run. A DAG that cannot
// be backfilled still has a calendar, so a failure is only reported.
func (c *RunCalendar) findDue(ctx context.Context, dag models.DAGDetails, start, end time.Time) (due []models.DryRunBackfill, reason string) {
	perDay, ok := metrics.CronRunsPerDay(dag.TimetableSummary)
	switch {
	case !ok:
		return nil, "they are only looked up for plain cron schedules"
	case perDay > calendarMaxPerDay:
		return nil, fmt.Sprintf("the DAG runs more than %d times a day", calendarMaxPerDay)
	}
	// "failed" rather than "none", which Airflow refuses for DAGs that depend on
	// past runs. BuildCalendar tells the two kinds apart.
	all, err := c.client.DryRunBackfill(ctx, models.BackfillRequest{
		DagId: dag.DagId, FromDate: start.UTC(), ToDate: end.UTC(), Reprocess: models.ReprocessFailed, MaxActiveRuns: 1,
	})
	if err != nil {
		return nil, err.Error()
	}
	return all.Backfills, ""
}

// inZone returns the start in loc of a day given as midnight UTC.
func inZone(day time.Time, loc *time.Location) time.Time {
	return time.Date(day.Year(), day.Month(), day.Day(), 0, 0, 0, 0, loc)
}
