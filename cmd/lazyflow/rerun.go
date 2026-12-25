package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"slices"
	"time"

	"github.com/yjinheon/lazyflow/internal/api"
	"github.com/yjinheon/lazyflow/internal/state"
	"github.com/yjinheon/lazyflow/internal/ui/layout"
	"github.com/yjinheon/lazyflow/internal/ui/views"
	"github.com/yjinheon/lazyflow/pkg/airflow/models"
)

// taskActions acts on the task or run under the cursor. Its methods belong to
// the UI goroutine.
type taskActions struct {
	client *api.Client
	store  *state.Store
	post   func(func())
	layout *layout.MainLayout
	logs   *logPane
	// watch reports when a run started over has ended.
	watch *runWatch
	// open shows a run of any DAG.
	open func(dagId, runId string)
	// webBase is the address of Airflow's own UI, and copy fills the clipboard.
	webBase string
	copy    func(text string) (sent int, truncated bool, err error)
	// refresh reloads what shows a run after its tasks were reset. It blocks, so
	// it is called off the UI goroutine.
	refresh func(dagId, runId string)
}

// underCursor resolves what an action applies to on the active tab.
// The DAG and run come from the row itself, never from the selection, which may
// already have moved on.
func (a *taskActions) underCursor() (target views.RerunTarget, instances []models.TaskInstance, ok bool) {
	switch a.store.ActiveTab() {
	case "runs":
		run, ok := a.layout.Runs().Selected()
		return views.RerunTarget{DagId: run.DagId, RunId: run.RunId, State: run.State}, nil, ok
	case "monitor":
		ti, ok := a.layout.Failures().Selected()
		if !ok || a.layout.MonitorPage() != layout.MonitorFailures {
			return target, nil, false
		}
		return views.RerunTarget{
			DagId: ti.DagId, RunId: ti.RunId, State: ti.State,
			Tasks: []models.TaskRef{{TaskId: ti.TaskId, MapIndex: ti.MapIndex}},
		}, []models.TaskInstance{ti}, true
	case "logs":
		// The log on screen may belong to one mapped instance; act on that one.
		if !a.logs.open {
			return target, nil, false
		}
		ti := a.logs.latest(a.logs.ti)
		return views.RerunTarget{
			DagId: ti.DagId, RunId: ti.RunId, State: ti.State,
			Tasks: []models.TaskRef{{TaskId: ti.TaskId, MapIndex: ti.MapIndex}},
		}, []models.TaskInstance{ti}, true
	case "tasks":
		if a.layout.Tasks().IsGridMode() {
			run, taskId, ok := a.layout.Tasks().Grid().Selected()
			if !ok {
				return target, nil, false
			}
			for _, ti := range a.layout.Tasks().Grid().InstancesOf(run.RunId) {
				if ti.TaskId == taskId {
					instances = append(instances, ti)
				}
			}
		} else if a.store.SelectedRun() != "" { // else the dashboard is hidden
			instances = a.layout.Execution().Selected()
		}
		if len(instances) == 0 {
			return target, nil, false
		}
		target = views.RerunTarget{
			DagId: instances[0].DagId, RunId: instances[0].RunId, State: views.AggregateState(instances),
		}
		for _, ti := range instances {
			ref := models.TaskRef{TaskId: ti.TaskId, MapIndex: -1} // all instances of a mapped task
			if !slices.Contains(target.Tasks, ref) {
				target.Tasks = append(target.Tasks, ref)
			}
		}
		return target, instances, true
	}
	return target, nil, false
}

func (a *taskActions) dag(dagId string) models.DAG {
	for _, d := range a.store.GetDAGs() {
		if d.DagId == dagId {
			return d
		}
	}
	return models.DAG{DagId: dagId}
}

// runUnderCursor is underCursor for actions on runs, which need no task.
func (a *taskActions) runUnderCursor() (target views.RerunTarget, ok bool) {
	target, _, ok = a.underCursor()
	if tab := a.store.ActiveTab(); !ok && (tab == "tasks" || tab == "logs") && !a.layout.Tasks().IsGridMode() {
		// The run is what counts, whether or not the cursor is on a task.
		target = views.RerunTarget{DagId: a.store.SelectedDAG(), RunId: a.store.SelectedRun()}
		ok = target.RunId != ""
	}
	if a.store.ActiveTab() == "backfills" && a.layout.Backfills().IsCalendarMode() {
		run, found := a.layout.Backfills().Calendar().RunUnderCursor()
		target, ok = views.RerunTarget{DagId: run.DagId, RunId: run.RunId}, found
	}
	return target, ok
}

// Assets shows which runs triggered the one under the cursor through an asset, and
// which it triggered itself.
func (a *taskActions) Assets() {
	target, ok := a.runUnderCursor()
	if !ok {
		a.layout.StatusBar().SetStatus("[yellow]Put the cursor on a run to see what triggered it.[-]")
		return
	}
	view := views.NewAssetTraceView(target.DagId, target.RunId, func(dagId, runId string) {
		a.layout.DismissModal()
		a.open(dagId, runId)
	})
	a.layout.ShowAssetTrace(view)
	go func() {
		ctx := context.Background()
		var t views.AssetTrace
		t.TriggeredBy, t.ByErr = a.client.GetTriggeringEvents(ctx, target.DagId, target.RunId)
		produced, err := a.client.GetEventsOfRun(ctx, target.DagId, target.RunId)
		if err == nil {
			t.Produced, t.More = produced.AssetEvents, max(produced.TotalEntries-len(produced.AssetEvents), 0)
		}
		t.ByErr, t.ProducedErr = explainAssetError(t.ByErr), explainAssetError(err)
		a.post(func() { view.Update(t) })
	}()
}

// explainAssetError hints at a bug of Airflow 3.2, the likely cause: it fails to list an asset event as
// long as a run that the event triggered has not started.
func explainAssetError(err error) error {
	if status := (*api.StatusError)(nil); errors.As(err, &status) && status.Code == http.StatusInternalServerError {
		return errors.New("Airflow failed (500), as 3.2 does until all triggered runs have started.")
	}
	return err
}

// Rerun opens the rerun dialog for whatever is under the cursor.
func (a *taskActions) Rerun() {
	target, _, ok := a.underCursor()
	if !ok {
		a.layout.StatusBar().SetStatus("[yellow]Put the cursor on a run or a task to rerun it.[-]")
		return
	}
	target.DAGPaused, target.ReadOnly = a.dag(target.DagId).IsPaused, a.client.ReadOnly()

	var view *views.RerunView
	var cancel context.CancelFunc = func() {}
	preview := func(options views.RerunOptions) {
		cancel()
		var ctx context.Context
		ctx, cancel = context.WithCancel(context.Background())
		go func() {
			tis, err := a.client.PreviewClear(ctx, api.ClearRequest{
				DagId: target.DagId, RunId: target.RunId, Tasks: target.Tasks,
				OnlyFailed: options.OnlyFailed, Downstream: options.Downstream,
			})
			if ctx.Err() != nil {
				return
			}
			a.post(func() { view.SetPreview(options, tis, err) })
		}()
	}
	confirm := func(options views.RerunOptions, tis []models.TaskInstance) {
		a.layout.DismissModal()
		a.layout.StatusBar().SetStatus("Rerunning...")
		go func() {
			ctx := context.Background()
			before, beforeErr := a.client.GetDAGRun(ctx, target.DagId, target.RunId)
			cleared, err := a.client.ClearTasks(ctx, target.DagId, target.RunId, tis, options.OnlyFailed)
			a.post(func() {
				switch {
				case err != nil:
					log.Printf("[ERROR] ClearTasks: %v", err)
					a.layout.StatusBar().SetError("rerun: " + err.Error())
				case len(cleared) == 0:
					a.layout.StatusBar().SetStatus("[yellow]Nothing was rerun: the tasks have changed in the meantime.[-]")
				default:
					if beforeErr == nil {
						a.watch.Started(*before)
					}
					a.layout.StatusBar().SetStatus(fmt.Sprintf("[green]%s: %s will run again[-]", target.DagId, views.CountTasks(len(cleared))))
				}
			})
			a.refresh(target.DagId, target.RunId)
		}()
	}
	view = views.NewRerunView(target, preview, confirm)
	a.layout.ShowRerun(view)
	view.Start()
}

// Why explains what the task under the cursor is waiting for.
func (a *taskActions) Why() {
	target, instances, ok := a.underCursor()
	ti, found := views.PickWaiting(instances)
	if !ok || !found {
		a.layout.StatusBar().SetStatus("[yellow]Put the cursor on a task of a run to see what it waits for.[-]")
		return
	}
	w := views.Waiting{
		Instance: ti, DAG: a.dag(target.DagId),
		Pools: a.store.GetPools(), Health: a.store.GetHealth(),
	}
	runs := a.store.GetDAGRuns(target.DagId)
	for _, r := range runs {
		if r.RunId == target.RunId {
			w.Run = r
		}
		if r.State == "running" {
			w.RunningRuns++
		}
	}
	title := " " + views.InstanceLabel(ti) + " "
	text := a.layout.ShowText(title, views.ExplainWaiting(w, time.Now()))
	if !views.AsksAirflow(ti.State) {
		return
	}
	go func() {
		w.Blockers, w.Err = a.client.GetTaskDependencies(context.Background(), ti)
		w.Asked = true
		a.post(func() { text(views.ExplainWaiting(w, time.Now())) })
	}()
}
