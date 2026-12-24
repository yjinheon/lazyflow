package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gdamore/tcell/v2"
	"github.com/rivo/tview"
	"github.com/yjinheon/lazyflow/internal/api"
	"github.com/yjinheon/lazyflow/internal/app"
	"github.com/yjinheon/lazyflow/internal/metrics"
	"github.com/yjinheon/lazyflow/internal/state"
	"github.com/yjinheon/lazyflow/internal/ui/layout"
	"github.com/yjinheon/lazyflow/internal/ui/views"
	"github.com/yjinheon/lazyflow/pkg/airflow/models"
)

// uiFixture runs posted closures on the test goroutine, which plays the part of
// the UI goroutine.
type uiFixture struct {
	t      *testing.T
	app    *tview.Application
	layout *layout.MainLayout
	store  *state.Store
	client *api.Client
	poller *app.Poller
	posts  chan func()
}

func newUIFixture(t *testing.T, handler http.HandlerFunc) *uiFixture {
	t.Helper()
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	f := &uiFixture{t: t, app: tview.NewApplication(), store: state.NewStore(), posts: make(chan func(), 100)}
	f.layout = layout.NewMainLayout(f.app)
	f.client = api.NewClient(api.ClientConfig{BaseURL: srv.URL, Token: "x", AuthType: "token"})
	f.poller = app.NewPoller(context.Background())
	t.Cleanup(f.poller.Stop)
	return f
}

func (f *uiFixture) post(fn func()) { f.posts <- fn }

// until runs posts until done reports true.
func (f *uiFixture) until(what string, done func() bool) {
	f.t.Helper()
	timeout := time.After(5 * time.Second)
	for !done() {
		select {
		case fn := <-f.posts:
			fn()
		case <-timeout:
			f.t.Fatalf("timed out waiting for %s", what)
		}
	}
}

func (f *uiFixture) press(k tcell.Key, r rune) {
	f.app.GetFocus().InputHandler()(tcell.NewEventKey(k, r, tcell.ModNone), func(p tview.Primitive) { f.app.SetFocus(p) })
}

// What the dialog listed is what gets cleared, even if the run has changed since.
func TestRerunClearsExactlyThePreview(t *testing.T) {
	var mu sync.Mutex
	var bodies []map[string]any
	f := newUIFixture(t, func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		mu.Lock()
		bodies = append(bodies, body)
		mu.Unlock()
		_, _ = w.Write([]byte(`{"task_instances":[
			{"task_id":"load","map_index":3,"state":"failed"},{"task_id":"report","map_index":-1,"state":"upstream_failed"}]}`))
	})
	refreshed := make(chan string, 1)
	a := &taskActions{
		client: f.client, store: f.store, post: f.post, layout: f.layout, logs: &logPane{},
		refresh: func(dagId, runId string) { refreshed <- dagId + "/" + runId },
	}
	f.store.SetActiveTab("monitor")
	f.layout.SwitchTab("monitor")
	f.app.SetFocus(f.layout.ActiveTabPrimitive())
	behind := f.app.GetFocus()

	a.Rerun() // the fleet has no task to rerun
	if f.layout.IsModalVisible() {
		t.Fatal("the dialog opened without a target")
	}
	f.layout.ShowMonitor(layout.MonitorFailures)
	f.app.SetFocus(f.layout.ActiveTabPrimitive())
	behind = f.app.GetFocus()
	f.layout.Failures().Update(24*time.Hour, []models.TaskInstance{
		{DagId: "etl", RunId: "r1", TaskId: "load", MapIndex: 3, State: "failed"},
	}, 1)
	a.Rerun()
	f.press(tcell.KeyEnter, 0) // too early
	dialog := f.app.GetFocus().(*views.RerunView)
	f.until("the preview", func() bool { return strings.Contains(dialog.GetText(true), "report") })
	f.press(tcell.KeyEnter, 0)
	if f.layout.IsModalVisible() || f.app.GetFocus() != behind {
		t.Error("confirming should close the dialog and return to the list")
	}
	if got := <-refreshed; got != "etl/r1" {
		t.Errorf("refreshed %q", got)
	}

	mu.Lock()
	defer mu.Unlock()
	if len(bodies) != 2 {
		t.Fatalf("%d requests, want one preview and one clear", len(bodies))
	}
	if bodies[0]["dry_run"] != true || !reflect.DeepEqual(bodies[0]["task_ids"], []any{[]any{"load", 3.0}}) || bodies[0]["include_downstream"] != true {
		t.Errorf("preview=%v", bodies[0])
	}
	if bodies[1]["dry_run"] != false || !reflect.DeepEqual(bodies[1]["task_ids"], []any{[]any{"load", 3.0}, []any{"report", -1.0}}) || bodies[1]["include_downstream"] != nil {
		t.Errorf("clear=%v", bodies[1])
	}
}

func TestLogPaneSwitchesTries(t *testing.T) {
	slow := make(chan struct{})
	f := newUIFixture(t, func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/tries") {
			_, _ = w.Write([]byte(`{"task_instances":[{"try_number":1,"state":"failed"},{"try_number":2,"state":"failed"},{"try_number":3,"state":"success"}]}`))
			return
		}
		try := r.URL.Path[strings.LastIndex(r.URL.Path, "/")+1:]
		if try == "2" {
			<-slow
		}
		_, _ = fmt.Fprintf(w, `{"content":[{"event":"log of try %s index %s"}]}`, try, r.URL.Query().Get("map_index"))
	})
	p := &logPane{client: f.client, store: f.store, post: f.post, layout: f.layout, poller: f.poller, every: 10 * time.Millisecond}
	shows := func(text string) func() bool {
		return func() bool { return strings.Contains(f.layout.Logs().GetText(true), text) }
	}
	ti := models.TaskInstance{DagId: "etl", RunId: "r", TaskId: "t", MapIndex: 4, TryNumber: 3, State: "success"}
	p.Open(ti)
	f.until("the latest try", shows("log of try 3 index 4"))
	p.SwitchTry(1) // already the newest
	if !shows("try 3")() {
		t.Fatal("']' on the newest try reloaded the log")
	}

	p.SwitchTry(-1) // try 2 hangs
	p.SwitchTry(-1)
	f.until("try 1", shows("log of try 1"))
	close(slow)
	time.Sleep(50 * time.Millisecond)
	for len(f.posts) > 0 {
		(<-f.posts)()
	}
	if !shows("log of try 1")() {
		t.Fatalf("a late answer replaced the log: %q", f.layout.Logs().GetText(true))
	}
	f.until("the title", func() bool { return strings.Contains(f.layout.Logs().GetTitle(), "try 1 of 3 failed") })

	p.Open(models.TaskInstance{DagId: "etl", RunId: "r", TaskId: "new", MapIndex: -1})
	if !shows("has not started")() {
		t.Errorf("unstarted task: %q", f.layout.Logs().GetText(true))
	}
	p.Close("bye")
	p.SwitchTry(-1)
	if !shows("bye")() {
		t.Error("a closed log pane still switches tries")
	}
}

// After a rerun the pane moves on to the new try by itself.
func TestLogPaneFollowsARerun(t *testing.T) {
	f := newUIFixture(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = fmt.Fprintf(w, `{"content":[{"event":"log of try %s"}]}`, r.URL.Path[strings.LastIndex(r.URL.Path, "/")+1:])
	})
	p := &logPane{client: f.client, store: f.store, post: f.post, layout: f.layout, poller: f.poller, every: 10 * time.Millisecond}
	shows := func(text string) func() bool {
		return func() bool { return strings.Contains(f.layout.Logs().GetText(true), text) }
	}
	ti := models.TaskInstance{DagId: "etl", RunId: "r", TaskId: "t", MapIndex: -1, TryNumber: 1, State: "failed"}
	p.Open(ti)
	f.until("the failed try", shows("log of try 1"))

	ti.TryNumber, ti.State = 2, "success"
	f.store.SetTaskInstances("etl", "r", []models.TaskInstance{ti})
	p.Rerun("etl", "another run")
	if !shows("log of try 1")() {
		t.Fatal("a rerun of another run reloaded the log")
	}
	p.Rerun("etl", "r")
	f.until("the new try", shows("log of try 2"))
}

// The pane reads the log again and again until the try ends, and once after.
func TestLogPanePollsUntilTheTryEnds(t *testing.T) {
	var reads atomic.Int32
	f := newUIFixture(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = fmt.Fprintf(w, `{"content":[{"event":"read %d"}]}`, reads.Add(1))
	})
	p := &logPane{client: f.client, store: f.store, post: f.post, layout: f.layout, poller: f.poller, every: 10 * time.Millisecond}
	ti := models.TaskInstance{DagId: "etl", RunId: "r", TaskId: "t", MapIndex: -1, TryNumber: 1, State: "running"}
	p.Open(ti)
	f.until("a later read", func() bool { return strings.Contains(f.layout.Logs().GetText(true), "read 3") })

	ti.State = "success"
	f.store.SetTaskInstances("etl", "r", []models.TaskInstance{ti})
	idle := func() bool { // no read for a while
		before := reads.Load()
		for wait := time.After(400 * time.Millisecond); ; {
			select {
			case fn := <-f.posts:
				fn()
			case <-wait:
				return reads.Load() == before
			}
		}
	}
	if !idle() && !idle() {
		t.Error("still polling a finished try")
	}
}

// A list of tries fetched while one was running goes out of date.
func TestLogPaneRefreshesTheTries(t *testing.T) {
	state := "running"
	f := newUIFixture(t, func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/tries") {
			if state == "running" {
				_, _ = w.Write([]byte(`{"task_instances":[{"try_number":1,"state":"failed"},{"try_number":2,"state":"running"}]}`))
			} else {
				_, _ = w.Write([]byte(`{"task_instances":[{"try_number":1,"state":"failed"},{"try_number":2,"state":"failed"},{"try_number":3,"state":"running"}]}`))
			}
			return
		}
		_, _ = w.Write([]byte(`{"content":[{"event":"x"}]}`))
	})
	p := &logPane{client: f.client, store: f.store, post: f.post, layout: f.layout, poller: f.poller, every: time.Hour}
	ti := models.TaskInstance{DagId: "etl", RunId: "r", TaskId: "t", MapIndex: -1, TryNumber: 2, State: "running"}
	p.Open(ti)
	f.until("the tries", func() bool { return len(p.tries) == 2 })

	state = "failed"
	ti.TryNumber = 3
	f.store.SetTaskInstances("etl", "r", []models.TaskInstance{ti})
	p.SwitchTry(-1)
	if title := f.layout.Logs().GetTitle(); strings.Contains(title, "running") {
		t.Errorf("title=%q", title)
	}
	f.until("the new tries", func() bool { return strings.Contains(f.layout.Logs().GetTitle(), "try 2 of 3 failed") })
}

// Every tab must act on the row under the cursor, whatever is selected elsewhere.
func TestActionsTargetTheRowUnderTheCursor(t *testing.T) {
	at := time.Date(2026, 12, 24, 0, 0, 0, 0, time.UTC)
	run := func(id string, hours int) models.DAGRun {
		return models.DAGRun{DagId: "etl", RunId: id, State: "failed", StartDate: at.Add(time.Duration(hours) * time.Hour), RunAfter: at.Add(time.Duration(hours) * time.Hour)}
	}
	inst := func(runId, taskId string, idx int) models.TaskInstance {
		return models.TaskInstance{DagId: "etl", RunId: runId, TaskId: taskId, MapIndex: idx, TryNumber: 1, State: "failed", StartDate: &at}
	}
	ref := func(taskId string, idx int) []models.TaskRef {
		return []models.TaskRef{{TaskId: taskId, MapIndex: idx}}
	}
	runs := []models.DAGRun{run("r2", 2), run("r1", 1)}
	instances := []models.TaskInstance{inst("r1", "load", 0), inst("r1", "load", 1), inst("r2", "load", -1)}

	for name, c := range map[string]struct {
		setup func(f *uiFixture, a *taskActions)
		want  views.RerunTarget
	}{
		"runs, while another DAG is being selected": {func(f *uiFixture, a *taskActions) {
			f.store.SetActiveTab("runs")
			f.layout.Runs().Update(runs)
			f.layout.Runs().Select(2, 0)
			f.store.SelectDAG("other")
		}, views.RerunTarget{DagId: "etl", RunId: "r1", State: "failed"}},
		"grid, on a run that is not selected": {func(f *uiFixture, a *taskActions) {
			f.store.SetActiveTab("tasks")
			f.store.SelectRun("r2")
			f.layout.Tasks().SetGridMode(true)
			grid := f.layout.Tasks().Grid()
			grid.Update(views.GridData{DagId: "etl", Runs: runs, Instances: map[string][]models.TaskInstance{
				"r1": instances[:2], "r2": instances[2:],
			}})
			f.app.SetFocus(grid)
			for _, k := range []tcell.Key{tcell.KeyLeft, tcell.KeyLeft, tcell.KeyRight, tcell.KeyRight} {
				if r, _, ok := grid.Selected(); ok && r.RunId == "r1" {
					return
				}
				f.press(k, 0)
			}
			f.t.Fatal("r1 is not in the grid")
		}, views.RerunTarget{DagId: "etl", RunId: "r1", State: "failed", Tasks: ref("load", -1)}},
		"dashboard, a mapped task as a whole": {func(f *uiFixture, a *taskActions) {
			f.store.SetActiveTab("tasks")
			f.store.SelectRun("r1")
			f.layout.Tasks().UpdateRun(views.RunData{Run: runs[1], Instances: instances[:2]})
			f.layout.Execution().FocusTask("load")
		}, views.RerunTarget{DagId: "etl", RunId: "r1", State: "failed", Tasks: ref("load", -1)}},
		"log, only the instance on screen": {func(f *uiFixture, a *taskActions) {
			f.store.SetActiveTab("logs")
			a.logs.open, a.logs.ti = true, instances[1]
		}, views.RerunTarget{DagId: "etl", RunId: "r1", State: "failed", Tasks: ref("load", 1)}},
	} {
		t.Run(name, func(t *testing.T) {
			f := newUIFixture(t, func(http.ResponseWriter, *http.Request) {})
			a := &taskActions{client: f.client, store: f.store, post: f.post, layout: f.layout, logs: &logPane{store: f.store}}
			f.store.SelectDAG("etl")
			c.setup(f, a)
			if got, _, ok := a.underCursor(); !ok || !reflect.DeepEqual(got, c.want) {
				t.Errorf("got %+v (%v)\nwant %+v", got, ok, c.want)
			}
		})
	}

	// The dashboard of a deselected run is hidden, so its rows must not count.
	f := newUIFixture(t, func(http.ResponseWriter, *http.Request) {})
	a := &taskActions{store: f.store, layout: f.layout, logs: &logPane{store: f.store}}
	f.store.SetActiveTab("tasks")
	f.layout.Tasks().UpdateRun(views.RunData{Run: runs[1], Instances: instances[:2]})
	if got, _, ok := a.underCursor(); ok {
		t.Errorf("acts on the hidden dashboard: %+v", got)
	}
}

// The backfill that is created is the one that was previewed, for the dates
// picked on the calendar, read as days in the DAG's zone.
func TestBackfillFromTheCalendar(t *testing.T) {
	var mu sync.Mutex
	bodies := map[string]string{}
	f := newUIFixture(t, func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		mu.Lock()
		if r.Method == http.MethodPost {
			bodies[r.URL.Path] = string(body)
		}
		mu.Unlock()
		switch {
		case strings.HasSuffix(r.URL.Path, "/details"):
			_, _ = w.Write([]byte(`{"dag_id":"etl","timezone":"Asia/Seoul"}`))
		case strings.HasSuffix(r.URL.Path, "/dry_run"):
			_, _ = w.Write([]byte(`{"backfills":[{"logical_date":"2026-12-01T15:00:00Z"}],"total_entries":1}`))
		case r.Method == http.MethodPost:
			_, _ = w.Write([]byte(`{"id":5}`))
		default:
			_, _ = w.Write([]byte(`{"backfills":[{"id":4,"completed_at":"2026-12-01T00:00:00Z"}]}`))
		}
	})
	refreshed := make(chan string, 1)
	a := &backfillActions{
		client: f.client, store: f.store, post: f.post, layout: f.layout, poller: f.poller,
		refresh: func(dagId string) { refreshed <- dagId },
	}
	f.store.SelectDAG("etl")
	f.store.SetActiveTab("backfills")
	f.layout.SwitchTab("backfills")
	f.layout.Backfills().SetCalendarMode(true)
	f.app.SetFocus(f.layout.ActiveTabPrimitive())
	cal := f.layout.Backfills().Calendar()
	cal.SetDAG("etl")
	day := time.Date(2026, 12, 2, 0, 0, 0, 0, time.UTC)
	cal.Update(metrics.CalendarData{
		CalendarPage: cal.Page(), First: day.AddDate(0, 0, -79), Today: day, Zone: time.UTC,
		Days: metrics.Calendar{day: {{Run: &models.DAGRun{State: "failed"}}}},
	})

	a.preview(models.BackfillRequest{DagId: "etl"}, a.defaults("etl"))
	f.press(tcell.KeyEnter, 0) // too early
	preview := f.app.GetFocus().(*views.BackfillPreviewView)
	f.until("the preview", func() bool { return strings.Contains(preview.GetText(true), "creates this run") })
	f.press(tcell.KeyEnter, 0)
	if got := <-refreshed; got != "etl" || f.layout.IsModalVisible() {
		t.Errorf("refreshed %q, dialog open %v", got, f.layout.IsModalVisible())
	}

	mu.Lock()
	defer mu.Unlock()
	want := `{"dag_id":"etl","from_date":"2026-12-02T00:00:00+09:00","to_date":"2026-12-02T23:59:59+09:00","reprocess_behavior":"failed","max_active_runs":10}`
	if got := bodies["/api/v2/backfills/dry_run"]; got != want {
		t.Errorf("preview %s\nwant    %s", got, want)
	}
	if got := bodies["/api/v2/backfills"]; got != want {
		t.Errorf("created %s\nwant    %s", got, want)
	}
}

func TestBackfillRequestRejectsWrongInput(t *testing.T) {
	good := layout.BackfillParams{FromDate: "2026-12-01", ToDate: "2026-12-02", MaxActiveRuns: "2", DagRunConf: `{"a":1}`}
	now := time.Date(2026, 12, 24, 0, 0, 0, 0, time.UTC)
	if req, err := backfillRequest("etl", good, time.UTC, now); err != nil || req.MaxActiveRuns != 2 || req.Conf["a"] != 1.0 {
		t.Fatalf("%+v %v", req, err)
	}
	for name, change := range map[string]func(*layout.BackfillParams){
		"conf":     func(p *layout.BackfillParams) { p.DagRunConf = "{" },
		"max runs": func(p *layout.BackfillParams) { p.MaxActiveRuns = "0" },
		"dates":    func(p *layout.BackfillParams) { p.ToDate = "2026-11-01" },
	} {
		p := good
		change(&p)
		if _, err := backfillRequest("etl", p, time.UTC, now); err == nil {
			t.Errorf("wrong %s accepted", name)
		}
	}
}
