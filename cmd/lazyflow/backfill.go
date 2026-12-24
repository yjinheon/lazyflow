package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"strconv"
	"strings"
	"time"

	"github.com/yjinheon/lazyflow/internal/api"
	"github.com/yjinheon/lazyflow/internal/app"
	"github.com/yjinheon/lazyflow/internal/metrics"
	"github.com/yjinheon/lazyflow/internal/state"
	"github.com/yjinheon/lazyflow/internal/ui/layout"
	"github.com/yjinheon/lazyflow/internal/ui/views"
	"github.com/yjinheon/lazyflow/pkg/airflow/models"
)

const calendarPoll = "calendar"

// backfillActions creates backfills and keeps the calendar up to date. Its
// methods belong to the UI goroutine.
type backfillActions struct {
	client   *api.Client
	store    *state.Store
	post     func(func())
	layout   *layout.MainLayout
	poller   *app.Poller
	calendar *app.RunCalendar
	loadJob  app.KeyedJob
	// refresh reloads the runs and backfills of a DAG. It blocks, so it is called
	// off the UI goroutine.
	refresh func(dagId string)
}

// Open asks for the dates to backfill.
func (a *backfillActions) Open(dagId string) { a.edit(dagId, a.defaults(dagId)) }

// defaults fills in the form: the dates selected on the calendar if the user is on
// it, else yesterday and today.
func (a *backfillActions) defaults(dagId string) layout.BackfillParams {
	today := time.Now()
	params := layout.BackfillParams{
		FromDate: today.AddDate(0, 0, -1).Format(time.DateOnly), ToDate: today.Format(time.DateOnly),
		Reprocess: models.ReprocessNone, MaxActiveRuns: "10", DagRunConf: "{}",
	}
	if a.calendarVisible() && a.layout.TabHasFocus() && a.layout.Backfills().Calendar().Page().DagId == dagId {
		if from, to, worst, ok := a.layout.Backfills().Calendar().Selection(); ok {
			params.FromDate, params.ToDate = from.Format(time.DateOnly), to.Format(time.DateOnly)
			if worst == "failed" {
				params.Reprocess = models.ReprocessFailed
			}
		}
	}
	return params
}

func (a *backfillActions) edit(dagId string, params layout.BackfillParams) {
	a.layout.ShowBackfillModal(dagId, params, func(params layout.BackfillParams) error {
		req, err := backfillRequest(dagId, params, time.UTC, time.Now())
		if err == nil {
			a.preview(req, params)
		}
		return err
	})
}

// backfillRequest reads the form. Dates are days in loc.
func backfillRequest(dagId string, params layout.BackfillParams, loc *time.Location, now time.Time) (models.BackfillRequest, error) {
	req := models.BackfillRequest{DagId: dagId, Reprocess: params.Reprocess}
	var err error
	if req.FromDate, req.ToDate, err = app.BackfillRange(params.FromDate, params.ToDate, loc, now); err != nil {
		return req, err
	}
	if req.MaxActiveRuns, err = strconv.Atoi(strings.TrimSpace(params.MaxActiveRuns)); err != nil || req.MaxActiveRuns < 1 {
		return req, errors.New("max active runs: not a positive number")
	}
	if conf := strings.TrimSpace(params.DagRunConf); conf != "" {
		if err := json.Unmarshal([]byte(conf), &req.Conf); err != nil {
			return req, errors.New("conf: not a JSON object")
		}
	}
	return req, nil
}

func (a *backfillActions) preview(req models.BackfillRequest, params layout.BackfillParams) {
	dagId := req.DagId
	view := views.NewBackfillPreviewView(dagId,
		func() {
			a.layout.DismissModal()
			a.edit(dagId, params)
		},
		func(p views.BackfillPreview) {
			a.layout.DismissModal()
			a.create(p)
		})
	a.layout.ShowBackfillPreview(view)

	go func() {
		p, err := func() (p views.BackfillPreview, err error) {
			ctx := context.Background()
			dag, err := a.client.GetDAGDetails(ctx, dagId)
			if err != nil {
				return p, err
			}
			p.DAGPaused = dag.IsPaused
			if p.Request, err = backfillRequest(dagId, params, dag.Location(), time.Now()); err != nil {
				return p, err
			}
			latest, err := a.client.ListBackfills(ctx, dagId, &api.ListOptions{Limit: 1, OrderBy: "-id"})
			if err != nil {
				return p, err
			}
			for _, bf := range latest.Backfills {
				if bf.CompletedAt.IsZero() {
					p.Active = bf.ID
				}
			}
			runs, err := a.client.DryRunBackfill(ctx, p.Request)
			if err != nil {
				return p, err
			}
			p.Runs = runs.Backfills
			return p, nil
		}()
		a.post(func() { view.SetPreview(p, err) })
	}()
}

func (a *backfillActions) create(p views.BackfillPreview) {
	dagId := p.Request.DagId
	a.layout.StatusBar().SetStatus("Creating the backfill...")
	go func() {
		created, err := a.client.CreateBackfill(context.Background(), p.Request)
		a.post(func() {
			if err != nil {
				log.Printf("[ERROR] CreateBackfill: %v", err)
				a.layout.StatusBar().SetError("backfill: " + err.Error())
				return
			}
			a.layout.StatusBar().SetStatus(fmt.Sprintf("[green]Backfill #%d of %s created[-]", created.ID, dagId))
		})
		a.refresh(dagId)
	}()
}

// ---------- calendar ----------

func (a *backfillActions) calendarVisible() bool {
	return a.store.ActiveTab() == "backfills" && a.layout.Backfills().IsCalendarMode()
}

// SyncCalendar loads the calendar and polls it while it is on screen. fresh also
// looks up the missing dates again.
func (a *backfillActions) SyncCalendar(fresh bool) {
	view := a.layout.Backfills().Calendar()
	if dagId := a.store.SelectedDAG(); view.Page().DagId != dagId {
		view.SetDAG(dagId)
	}
	page := view.Page()
	if !a.calendarVisible() || page.DagId == "" {
		a.poller.StopSub(calendarPoll)
		a.loadJob.Stop()
		return
	}
	load := func(fresh bool) {
		if fresh {
			a.loadJob.Stop() // a poll, in contrast, must not cut a slow load short
		}
		a.loadJob.Go(fmt.Sprint(page), func(ctx context.Context) {
			data, err := a.calendar.Load(ctx, page, time.Now(), fresh)
			if ctx.Err() != nil {
				return
			}
			a.post(func() {
				if err != nil {
					log.Printf("[ERROR] calendar: %v", err)
					view.SetError(page, err.Error())
					return
				}
				view.Update(data)
			})
		})
	}
	load(fresh)
	a.poller.Restart(calendarPoll, 10*time.Second, func(context.Context) { load(false) })
}

// Turn shows older (-1) or newer (+1) weeks.
func (a *backfillActions) Turn(delta int) {
	if a.calendarVisible() && a.layout.Backfills().Calendar().Turn(delta) {
		a.SyncCalendar(false)
	}
}

// loadBackfills reads the DAG's backfills, newest first, with their progress.
func loadBackfills(ctx context.Context, client *api.Client, dagId string) ([]models.Backfill, error) {
	col, err := client.ListBackfills(ctx, dagId, &api.ListOptions{Limit: 50, OrderBy: "-id"})
	if err != nil {
		return nil, err
	}
	if len(col.Backfills) == 0 {
		return nil, nil
	}
	runs, _, err := api.FetchPages(3, func(offset int) ([]models.DAGRun, int, error) {
		page, err := client.GetDAGRuns(ctx, dagId, &api.ListOptions{
			Limit: api.PageSize, Offset: offset, OrderBy: "-id", RunType: "backfill",
		})
		if err != nil {
			return nil, 0, err
		}
		return page.DAGRuns, page.TotalEntries, nil
	})
	if err != nil {
		return nil, err
	}
	metrics.CountBackfillRuns(col.Backfills, runs)
	return col.Backfills, nil
}
