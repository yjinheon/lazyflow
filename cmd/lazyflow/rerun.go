package main

import (
	"context"
	"fmt"
	"log"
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
	// refresh reloads what shows a run after its tasks were reset. It blocks, so
	// it is called off the UI goroutine.
	refresh func(dagId, runId string)
}

// underCursor resolves what an action applies to on the active tab.
func (a *taskActions) underCursor() (target views.RerunTarget, instances []models.TaskInstance, ok bool) {
	dagId, runId := a.store.SelectedDAG(), a.store.SelectedRun()
	switch a.store.ActiveTab() {
	case "runs":
		run, ok := a.layout.Runs().Selected()
		return views.RerunTarget{DagId: dagId, RunId: run.RunId, State: run.State}, nil, ok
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
			runId = run.RunId
			for _, ti := range a.layout.Tasks().Grid().InstancesOf(runId) {
				if ti.TaskId == taskId {
					instances = append(instances, ti)
				}
			}
		} else {
			instances = a.layout.Execution().Selected()
		}
		target = views.RerunTarget{DagId: dagId, RunId: runId, State: views.AggregateState(instances)}
		for _, ti := range instances {
			ref := models.TaskRef{TaskId: ti.TaskId, MapIndex: -1} // all instances of a mapped task
			if !slices.Contains(target.Tasks, ref) {
				target.Tasks = append(target.Tasks, ref)
			}
		}
		return target, instances, len(instances) > 0 && runId != ""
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

// Rerun opens the rerun dialog for whatever is under the cursor.
func (a *taskActions) Rerun() {
	target, _, ok := a.underCursor()
	if !ok {
		a.layout.StatusBar().SetStatus("[yellow]Put the cursor on a run or a task that ran to rerun it.[-]")
		return
	}
	target.DAGPaused = a.dag(target.DagId).IsPaused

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
		// Exactly what was on screen, even if the run has changed since.
		req := api.ClearRequest{DagId: target.DagId, RunId: target.RunId, OnlyFailed: options.OnlyFailed}
		for _, ti := range tis {
			req.Tasks = append(req.Tasks, models.TaskRef{TaskId: ti.TaskId, MapIndex: ti.MapIndex})
		}
		go func() {
			cleared, err := a.client.ClearTasks(context.Background(), req)
			a.post(func() {
				switch {
				case err != nil:
					log.Printf("[ERROR] ClearTasks: %v", err)
					a.layout.StatusBar().SetError("rerun: " + err.Error())
				case len(cleared) == 0:
					a.layout.StatusBar().SetStatus("[yellow]Nothing was rerun: the tasks have changed in the meantime.[-]")
				default:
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
