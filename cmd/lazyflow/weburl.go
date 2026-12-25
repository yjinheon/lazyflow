package main

import (
	"net/url"
	"strconv"
	"strings"

	"github.com/rivo/tview"
	"github.com/yjinheon/lazyflow/internal/ui/layout"
	"github.com/yjinheon/lazyflow/pkg/airflow/models"
)

// webURL returns the page of Airflow's own UI that shows a DAG or, unless runId is
// empty, a run, or the task all of instances belong to.
func webURL(base, dagId, runId string, instances []models.TaskInstance) string {
	if u, err := url.Parse(base); err == nil && u.User != nil {
		u.User = nil // the link is for sharing, the password is not
		base = u.String()
	}
	page := strings.TrimRight(base, "/") + "/dags/" + url.PathEscape(dagId)
	if runId == "" {
		return page
	}
	page += "/runs/" + url.PathEscape(runId)
	if len(instances) == 0 {
		return page
	}
	first := instances[0]
	for _, ti := range instances {
		if ti.TaskId != first.TaskId {
			return page // a TaskGroup
		}
	}
	page += "/tasks/" + url.PathEscape(first.TaskId)
	if first.MapIndex >= 0 {
		page += "/mapped"
		if len(instances) == 1 {
			page += "/" + strconv.Itoa(first.MapIndex)
		}
	}
	return page
}

// CopyURL copies the address in Airflow's own UI of what is under the cursor, or
// of the selected DAG where that is neither a task nor a run.
func (a *taskActions) CopyURL() {
	dagId, runId := a.store.SelectedDAG(), ""
	var instances []models.TaskInstance
	if a.layout.TabHasFocus() {
		if target, tis, ok := a.underCursor(); ok {
			dagId, runId, instances = target.DagId, target.RunId, tis
		} else if target, ok := a.runUnderCursor(); ok {
			dagId, runId = target.DagId, target.RunId
		} else if tab := a.store.ActiveTab(); tab == "tasks" && a.layout.Tasks().IsGridMode() {
			// The cell of a task that has not run in this run.
			if run, _, ok := a.layout.Tasks().Grid().Selected(); ok {
				dagId, runId = run.DagId, run.RunId
			}
		} else if tab == "logs" {
			runId = a.store.SelectedRun()
		} else if tab == "monitor" && a.layout.MonitorPage() == layout.MonitorFleet {
			dagId = a.layout.Fleet().Selected()
		}
	} else if under := a.layout.DagList().Selected(); under != "" && a.layout.DagList().HasFocus() {
		dagId = under
	}
	if dagId == "" {
		a.layout.StatusBar().SetStatus("[yellow]Select a DAG to copy its address.[-]")
		return
	}
	address := webURL(a.webBase, dagId, runId, instances)
	if _, _, err := a.copy(address); err != nil {
		a.layout.StatusBar().SetError("copy: " + err.Error())
		return
	}
	// The terminal does not say whether it accepted the text.
	a.layout.StatusBar().SetStatus("[green]Sent to the clipboard:[-] " + tview.Escape(address))
}
