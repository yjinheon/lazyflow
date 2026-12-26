package main

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/gdamore/tcell/v2"
	"github.com/yjinheon/lazyflow/internal/ui/layout"
	"github.com/yjinheon/lazyflow/internal/ui/views"
	"github.com/yjinheon/lazyflow/pkg/airflow/models"
)

// The addresses follow the routes of Airflow 3's UI.
func TestWebURL(t *testing.T) {
	ti := func(taskId string, mapIndex int) models.TaskInstance {
		return models.TaskInstance{TaskId: taskId, MapIndex: mapIndex}
	}
	for _, c := range []struct {
		base, run string
		tis       []models.TaskInstance
		want      string
	}{
		{"http://a:8080", "", nil, "http://a:8080/dags/etl"},
		{"http://a:8080/team/", "r1", nil, "http://a:8080/team/dags/etl/runs/r1"},
		{"http://me:secret@a", "r1", nil, "http://a/dags/etl/runs/r1"},
		{"http://a", "x/y?z #1", nil, "http://a/dags/etl/runs/x%2Fy%3Fz%20%231"},
		{"http://a", "r1", []models.TaskInstance{ti("g.load", -1)}, "http://a/dags/etl/runs/r1/tasks/g.load"},
		{"http://a", "r1", []models.TaskInstance{ti("load", 0)}, "http://a/dags/etl/runs/r1/tasks/load/mapped/0"},
		{"http://a", "r1", []models.TaskInstance{ti("load", 0), ti("load", 1)}, "http://a/dags/etl/runs/r1/tasks/load/mapped"},
		{"http://a", "r1", []models.TaskInstance{ti("g.a", -1), ti("g.b", -1)}, "http://a/dags/etl/runs/r1"},
	} {
		if got := webURL(c.base, "etl", c.run, c.tis); got != c.want {
			t.Errorf("%q, want %q", got, c.want)
		}
	}
}

func TestCopyURL(t *testing.T) {
	f := newUIFixture(t, nil)
	copied := ""
	a := &taskActions{
		client: f.client, store: f.store, post: f.post, layout: f.layout, logs: &logPane{}, webBase: "http://a",
		copy: func(text string) (int, bool, error) { copied = text; return len(text), false, nil },
	}
	expect := func(where, want string) {
		t.Helper()
		copied = ""
		a.CopyURL()
		if copied != want {
			t.Errorf("%s: copied %q, want %q", where, copied, want)
		}
	}
	show := func(tab string) {
		f.store.SetActiveTab(tab)
		f.layout.SwitchTab(tab)
		f.app.SetFocus(f.layout.ActiveTabPrimitive())
	}
	show("runs")
	expect("no DAG", "")

	f.store.SelectDAG("etl")
	f.layout.Runs().Update([]models.DAGRun{{DagId: "etl", RunId: "r1", State: "success"}})
	expect("a run", "http://a/dags/etl/runs/r1")
	f.app.SetFocus(f.layout.DagList())
	expect("an empty DAG list", "http://a/dags/etl")
	f.layout.DagList().Update([]models.DAG{{DagId: "aaa"}, {DagId: "etl"}})
	f.layout.DagList().Select(1, 0)
	expect("another DAG in the list", "http://a/dags/aaa")
	f.layout.DagList().Select(2, 0)
	f.layout.DagList().Search("aaa")
	expect("a search that hides the DAG under the cursor", "http://a/dags/aaa")
	f.layout.DagList().Search("")

	f.store.SelectRun("r1")
	show("tasks")
	expect("a run without tasks", "http://a/dags/etl/runs/r1")
	grid := f.layout.Tasks().Grid()
	grid.Update(views.GridData{
		DagId:     "etl",
		Runs:      []models.DAGRun{{DagId: "etl", RunId: "r1", State: "success"}, {DagId: "etl", RunId: "r2", State: "running"}},
		Instances: map[string][]models.TaskInstance{"r1": {{TaskId: "load", MapIndex: -1}}},
	})
	f.layout.Tasks().SetGridMode(true)
	f.app.SetFocus(f.layout.ActiveTabPrimitive())
	expect("a grid cell that has not run", "http://a/dags/etl/runs/r2")
	show("logs")
	expect("no log open", "http://a/dags/etl/runs/r1")
	show("code")
	expect("a tab about the DAG", "http://a/dags/etl")

	show("monitor")
	f.layout.Fleet().UpdateDAGs([]models.DAG{{DagId: "other"}})
	f.layout.Fleet().UpdateRuns(nil, false)
	screen := tcell.NewSimulationScreen("")
	if err := screen.Init(); err != nil {
		t.Fatal(err)
	}
	f.layout.Fleet().Draw(screen)
	expect("the fleet", "http://a/dags/other")
	f.layout.ShowMonitor(layout.MonitorFailures)
	f.app.SetFocus(f.layout.ActiveTabPrimitive())
	f.layout.Failures().Update(24*time.Hour, []models.TaskInstance{{DagId: "other", RunId: "r2", TaskId: "load", MapIndex: 3, State: "failed"}}, 1)
	expect("a failure of another DAG", "http://a/dags/other/runs/r2/tasks/load/mapped/3")

	status := func() string {
		f.layout.StatusBar().SetRect(0, 0, 200, 1)
		f.layout.StatusBar().Draw(screen)
		return f.layout.StatusBar().GetText(true)
	}
	if got := status(); !strings.Contains(got, copied) {
		t.Errorf("the address is not shown: %q", got)
	}
	a.copy = func(string) (int, bool, error) { return 0, false, errors.New("closed") }
	a.CopyURL()
	if got := status(); !strings.Contains(got, "copy: closed") {
		t.Errorf("a failed copy is not reported: %q", got)
	}
}
