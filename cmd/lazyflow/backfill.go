package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net"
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
	// pollEvery is how often the calendar is reloaded while it is on screen.
	pollEvery time.Duration
	// refresh reloads the runs and backfills of a DAG. It blocks, so it is called
	// off the UI goroutine.
	refresh func(dagId string)
}

// Open asks for the dates to backfill.
func (a *backfillActions) Open(dagId string) { a.edit(dagId, a.defaults(dagId)) }

// defaults fills in the form: the dates selected on the calendar if the user is on
// it, else yesterday and today.
func (a *backfillActions) defaults(dagId string) layout.BackfillParams {
	today := metrics.Day(time.Now(), a.location(dagId))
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

// location is the zone of the dates the user types and sees for a DAG.
func (a *backfillActions) location(dagId string) *time.Location {
	for _, dag := range a.store.GetDAGs() {
		if dag.DagId == dagId {
			return dag.Location()
		}
	}
	return models.DAG{}.Location()
}

func (a *backfillActions) edit(dagId string, params layout.BackfillParams) {
	params.Zone = time.Now().In(a.location(dagId)).Format("MST")
	a.layout.ShowBackfillModal(dagId, params, func(params layout.BackfillParams) error {
		return a.submit(dagId, params)
	})
}

// submit previews what was typed into the form, or returns what is wrong with it.
func (a *backfillActions) submit(dagId string, params layout.BackfillParams) error {
	loc := a.location(dagId)
	req, err := backfillRequest(dagId, params, loc, time.Now())
	if err == nil {
		a.preview(req, params, loc)
	}
	return err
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

// preview shows what the request would create. The runs are looked up again once
// the user confirms, since Airflow makes its own list when it creates them: a date
// may have become due, or a run ended, while the dialog was open.
func (a *backfillActions) preview(req models.BackfillRequest, params layout.BackfillParams, loc *time.Location) {
	var view *views.BackfillPreviewView
	view = views.NewBackfillPreviewView(req.DagId,
		func() {
			a.layout.DismissModal()
			a.edit(req.DagId, params)
		},
		func(confirmed views.BackfillPreview) {
			go func() {
				p, err := a.lookUp(req, loc)
				a.post(func() {
					switch {
					case !a.layout.ModalShows(view): // the user went back or cancelled
					case err != nil || p.Active > 0 || !p.SameRuns(confirmed):
						p.Changed = true
						view.SetPreview(p, err)
					default:
						a.layout.DismissModal()
						a.create(req)
					}
				})
			}()
		})
	a.layout.ShowBackfillPreview(view)
	go func() {
		p, err := a.lookUp(req, loc)
		a.post(func() { view.SetPreview(p, err) })
	}()
}

func (a *backfillActions) lookUp(req models.BackfillRequest, loc *time.Location) (views.BackfillPreview, error) {
	ctx := context.Background()
	p := views.BackfillPreview{Request: req, Zone: loc}
	dag, err := a.client.GetDAGDetails(ctx, req.DagId)
	if err != nil {
		return p, err
	}
	p.DAGPaused = dag.IsPaused
	latest, err := a.client.ListBackfills(ctx, req.DagId, &api.ListOptions{Limit: 1, OrderBy: "-id"})
	if err != nil {
		return p, err
	}
	for _, bf := range latest.Backfills {
		if bf.CompletedAt.IsZero() {
			p.Active = bf.ID
		}
	}
	runs, err := a.client.DryRunBackfill(ctx, req)
	if err != nil {
		return p, err
	}
	p.Runs = runs.Backfills
	return p, nil
}

func (a *backfillActions) create(req models.BackfillRequest) {
	dagId := req.DagId
	a.layout.StatusBar().SetStatus("Creating the backfill...")
	go func() {
		created, err := a.client.CreateBackfill(context.Background(), req)
		a.post(func() {
			if err != nil {
				log.Printf("[ERROR] CreateBackfill: %v", err)
				msg := "backfill: " + err.Error()
				if timeout := (net.Error)(nil); errors.As(err, &timeout) && timeout.Timeout() {
					msg = "backfill: no answer in time; it may still have been created"
				}
				a.layout.StatusBar().SetError(msg)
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
	a.poller.Restart(calendarPoll, a.pollEvery, func(context.Context) { load(false) })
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
			Limit: api.PageSize, Offset: offset, OrderBy: "-id", RunTypes: []string{"backfill"},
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
