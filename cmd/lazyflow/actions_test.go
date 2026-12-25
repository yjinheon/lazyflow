package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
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
		if r.Method == http.MethodGet {
			_, _ = w.Write([]byte(`{"dag_id":"etl","dag_run_id":"r1","state":"failed","end_date":"2026-12-24T03:00:00Z"}`))
			return
		}
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		mu.Lock()
		bodies = append(bodies, body)
		mu.Unlock()
		_, _ = w.Write([]byte(`{"task_instances":[
			{"task_id":"load","map_index":3,"state":"failed"},{"task_id":"report","map_index":-1,"state":"upstream_failed"}]}`))
	})
	refreshed := make(chan string, 1)
	watch := &runWatch{}
	a := &taskActions{
		client: f.client, store: f.store, post: f.post, layout: f.layout, logs: &logPane{}, watch: watch,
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
	(<-f.posts)()
	old := time.Date(2026, 12, 24, 3, 0, 0, 0, time.UTC)
	end := func(at time.Time) int {
		return len(watch.Finished([]models.DAGRun{{DagId: "etl", RunId: "r1", State: "failed", EndDate: at}}))
	}
	if end(old) != 0 || end(old.Add(time.Minute)) != 1 {
		t.Error("the end of the rerun is not told, or that of the run before")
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

func init() { time.Local = time.FixedZone("KST", 9*3600) }

// backfillServer answers like Airflow for one DAG and keeps what it was asked.
type backfillServer struct {
	mu        sync.Mutex
	previews  []string
	creations []string
	runs      string // the dry run
	active    bool
}

func (s *backfillServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	s.mu.Lock()
	defer s.mu.Unlock()
	switch {
	case strings.HasSuffix(r.URL.Path, "/details"):
		_, _ = w.Write([]byte(`{"dag_id":"etl","timezone":"UTC"}`))
	case strings.HasSuffix(r.URL.Path, "/dry_run"):
		s.previews = append(s.previews, string(body))
		_, _ = w.Write([]byte(`{"backfills":[` + s.runs + `]}`))
	case r.Method == http.MethodPost:
		s.creations = append(s.creations, string(body))
		_, _ = w.Write([]byte(`{"id":5}`))
	case s.active:
		_, _ = w.Write([]byte(`{"backfills":[{"id":4,"completed_at":null}]}`))
	default:
		_, _ = w.Write([]byte(`{"backfills":[{"id":4,"completed_at":"2026-12-01T00:00:00Z"}]}`))
	}
}

func (s *backfillServer) set(runs string, active bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.runs, s.active = runs, active
}

func (s *backfillServer) asked() (previews, creations []string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.previews), slices.Clone(s.creations)
}

const oneRun = `{"logical_date":"2026-12-01T15:00:00Z"}`

func newBackfillFixture(t *testing.T) (*uiFixture, *backfillServer, *backfillActions, chan string) {
	t.Helper()
	srv := &backfillServer{runs: oneRun}
	f := newUIFixture(t, srv.ServeHTTP)
	refreshed := make(chan string, 4)
	a := &backfillActions{
		client: f.client, store: f.store, post: f.post, layout: f.layout, poller: f.poller,
		calendar: app.NewRunCalendar(f.client), refresh: func(dagId string) { refreshed <- dagId },
	}
	f.store.SetDAGs([]models.DAG{{DagId: "etl"}, {DagId: "parts", TimetablePartitioned: true}})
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
	return f, srv, a, refreshed
}

// openPreview submits the form as filled in and waits for the list.
func openPreview(t *testing.T, f *uiFixture, a *backfillActions, want string) *views.BackfillPreviewView {
	t.Helper()
	params := a.defaults("etl")
	req, err := backfillRequest("etl", params, a.location("etl"), time.Date(2026, 12, 24, 0, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatal(err)
	}
	a.preview(req, params, a.location("etl"))
	view := f.app.GetFocus().(*views.BackfillPreviewView)
	f.until("the preview", func() bool { return strings.Contains(view.GetText(true), want) })
	return view
}

// One confirmation creates one backfill: the one that was previewed, for the date
// picked on the calendar, read as a day in the zone of the calendar.
func TestBackfillFromTheCalendar(t *testing.T) {
	f, srv, a, refreshed := newBackfillFixture(t)
	openPreview(t, f, a, "y creates this run")
	f.press(tcell.KeyEnter, 0)
	f.press(tcell.KeyRune, 'y')
	f.press(tcell.KeyRune, 'y')
	f.until("the creation", func() bool { return len(refreshed) > 0 })
	if got := <-refreshed; got != "etl" || f.layout.IsModalVisible() {
		t.Errorf("refreshed %q, dialog open %v", got, f.layout.IsModalVisible())
	}
	want := `{"dag_id":"etl","from_date":"2026-12-01T15:00:00Z","to_date":"2026-12-02T14:59:59Z","reprocess_behavior":"failed","max_active_runs":10}`
	previews, creations := srv.asked()
	if !slices.Equal(creations, []string{want}) {
		t.Errorf("created %q\nwant    %s", creations, want)
	}
	if !slices.Equal(previews, []string{want, want}) {
		t.Errorf("previewed %q", previews)
	}
}

// Airflow makes its own list when it creates the runs, so it must still be the one
// the user confirmed.
func TestBackfillIsNotCreatedWhenThingsChanged(t *testing.T) {
	for name, c := range map[string]struct {
		runs   string
		active bool
		cancel bool
		show   string
	}{
		"one more run":     {runs: oneRun + `,{"logical_date":"2026-12-02T03:00:00Z"}`, show: "The list has changed"},
		"another backfill": {runs: oneRun, active: true, show: "Backfill #4 of this DAG has not ended"},
		"cancelled":        {runs: oneRun, cancel: true},
	} {
		f, srv, a, refreshed := newBackfillFixture(t)
		view := openPreview(t, f, a, "y creates this run")
		srv.set(c.runs, c.active)
		f.press(tcell.KeyRune, 'y')
		if c.cancel {
			f.layout.DismissModal()
		}
		(<-f.posts)() // the second look-up
		if !c.cancel {
			f.press(tcell.KeyRune, 'y') // held, or pressed again too soon
		}
		select {
		case <-refreshed: // the last step of a creation
			_, creations := srv.asked()
			t.Errorf("%s: created %q", name, creations)
		case <-time.After(500 * time.Millisecond): // well over the client's rate limit
		}
		if !strings.Contains(view.GetText(true), c.show) {
			t.Errorf("%s: %q not in\n%s", name, c.show, view.GetText(true))
		}
	}
}

// The form names the zone its dates are in and reads them as days there.
func TestBackfillFormUsesTheZoneOfTheDAG(t *testing.T) {
	for dagId, want := range map[string]struct {
		zone string
		loc  *time.Location
	}{"etl": {"KST", time.Local}, "parts": {"UTC", time.UTC}} {
		f, srv, a, _ := newBackfillFixture(t)
		params := layout.BackfillParams{FromDate: "2026-12-01", ToDate: "2026-12-01", MaxActiveRuns: "1", Reprocess: models.ReprocessNone}
		a.edit(dagId, params)
		if from := f.app.GetFocus().(*tview.InputField); !strings.Contains(from.GetLabel(), "("+want.zone+")") {
			t.Errorf("%s: label %q, want %s", dagId, from.GetLabel(), want.zone)
		}
		if err := a.submit(dagId, params); err != nil {
			t.Fatal(err)
		}
		view := f.app.GetFocus().(*views.BackfillPreviewView)
		f.until("the preview", func() bool { return strings.Contains(view.GetText(true), "y creates") })
		day := time.Date(2026, 12, 1, 0, 0, 0, 0, want.loc).UTC().Format(time.RFC3339)
		if previews, _ := srv.asked(); len(previews) != 1 || !strings.Contains(previews[0], `"from_date":"`+day+`"`) {
			t.Errorf("%s: asked %q, want from %s", dagId, previews, day)
		}
	}
}

func TestBackfillProgressCountsOnlyBackfillRuns(t *testing.T) {
	types := make(chan string, 1)
	f := newUIFixture(t, func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/dagRuns") {
			types <- r.URL.Query().Get("run_type")
			_, _ = w.Write([]byte(`{}`))
			return
		}
		_, _ = w.Write([]byte(`{"backfills":[{"id":1}]}`))
	})
	if _, err := app.NewBackfillProgress(f.client).Load(context.Background(), "etl", time.Now()); err != nil {
		t.Fatal(err)
	}
	if got := <-types; got != "backfill" { // others would use up the pages that are read
		t.Errorf("run_type=%q", got)
	}
}

func TestBackfillFormDefaults(t *testing.T) {
	f, _, a, _ := newBackfillFixture(t)
	picked := func(dagId string) bool { return a.defaults(dagId).FromDate == "2026-12-02" }
	if !picked("etl") {
		t.Error("the date picked on the calendar is not used")
	}
	if picked("parts") {
		t.Error("used the date picked for another DAG")
	}
	if a.location("parts") != time.UTC || a.location("etl") != time.Local {
		t.Error("partitions are by UTC date, other runs by local date")
	}
	f.app.SetFocus(f.layout.DagList())
	if picked("etl") {
		t.Error("used the calendar although the focus is elsewhere")
	}
}

func TestBackfillDefaultFitsDAGsThatDependOnThePast(t *testing.T) {
	f, _, a, _ := newBackfillFixture(t)
	f.app.SetFocus(f.layout.DagList())
	if got := a.defaults("etl").Reprocess; got != models.ReprocessNone {
		t.Errorf("default %q", got)
	}
	f.store.SetTasks("etl", []models.Task{{TaskId: "a"}, {TaskId: "b", DependsOnPast: true}})
	if got := a.defaults("etl").Reprocess; got != models.ReprocessFailed {
		t.Errorf("default %q, which Airflow refuses", got)
	}
}

func TestBackfillPreviewGoesBackToTheForm(t *testing.T) {
	f, srv, a, _ := newBackfillFixture(t)
	view := openPreview(t, f, a, "y creates this run")
	f.press(tcell.KeyRune, 'e')
	if f.layout.ModalShows(view) || !f.layout.IsModalVisible() {
		t.Fatal("e did not open the form")
	}
	if from, ok := f.app.GetFocus().(*tview.InputField); !ok || from.GetText() != "2026-12-02" {
		t.Errorf("the form lost the date: %T", f.app.GetFocus())
	}
	if _, creations := srv.asked(); len(creations) != 0 {
		t.Error("created")
	}
}

func TestCalendarPollsOnlyWhileOnScreen(t *testing.T) {
	var loads atomic.Int32
	f := newUIFixture(t, func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/dagRuns") {
			loads.Add(1)
		}
		_, _ = w.Write([]byte(`{}`))
	})
	a := &backfillActions{
		client: f.client, store: f.store, post: func(func()) {}, layout: f.layout, poller: f.poller,
		calendar: app.NewRunCalendar(f.client), pollEvery: 5 * time.Millisecond,
	}
	f.store.SelectDAG("etl")
	f.store.SetActiveTab("backfills")
	f.layout.Backfills().SetCalendarMode(true)
	a.SyncCalendar(false)
	for deadline := time.Now().Add(10 * time.Second); loads.Load() < 6; time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("%d requests: the calendar is not polled", loads.Load())
		}
	}
	f.layout.Backfills().SetCalendarMode(false)
	a.SyncCalendar(false)
	time.Sleep(200 * time.Millisecond) // for a request on its way
	before := loads.Load()
	time.Sleep(500 * time.Millisecond)
	if after := loads.Load(); after != before {
		t.Errorf("%d more requests although the calendar is hidden", after-before)
	}
}

func TestBackfillRequestRejectsWrongInput(t *testing.T) {
	good := layout.BackfillParams{FromDate: "2026-12-01", ToDate: "2026-12-02", MaxActiveRuns: "2", DagRunConf: `{"a":1}`}
	now := time.Date(2026, 12, 24, 0, 0, 0, 0, time.UTC)
	if req, err := backfillRequest("etl", good, time.UTC, now); err != nil || req.MaxActiveRuns != 2 || req.Conf["a"] != 1.0 {
		t.Fatalf("%+v %v", req, err)
	}
	// 08:00 on the 25th in Seoul, still the 24th in UTC.
	today := good
	today.FromDate, today.ToDate = "2026-12-25", "2026-12-25"
	if _, err := backfillRequest("etl", today, time.Local, time.Date(2026, 12, 24, 23, 0, 0, 0, time.UTC)); err != nil {
		t.Errorf("today refused: %v", err)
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

func TestAssetsOpensTheRunBefore(t *testing.T) {
	f := newUIFixture(t, func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/upstreamAssetEvents") {
			_, _ = w.Write([]byte(`{"asset_events":[{"name":"raw","source_dag_id":"ingest","source_run_id":"i1","source_task_id":"load"}]}`))
			return
		}
		http.Error(w, "Internal Server Error", http.StatusInternalServerError)
	})
	opened := ""
	a := &taskActions{
		client: f.client, store: f.store, post: f.post, layout: f.layout, logs: &logPane{},
		open: func(dagId, runId string) { opened = dagId + "/" + runId },
	}
	f.store.SetActiveTab("tasks")
	if a.Assets(); f.layout.IsModalVisible() {
		t.Fatal("opened without a run")
	}
	f.store.SelectDAG("mart")
	f.store.SelectRun("r1")
	a.Assets() // the run counts, although no task is under the cursor
	view, ok := f.app.GetFocus().(*views.AssetTraceView)
	if !ok {
		t.Fatalf("focus on %T", f.app.GetFocus())
	}
	(<-f.posts)()
	found := false
	for row := range view.GetRowCount() {
		found = found || strings.Contains(view.GetCell(row, 0).Text, "as 3.2 does")
	}
	if !found {
		t.Error("the bug of Airflow is not explained")
	}
	f.press(tcell.KeyEnter, 0)
	if opened != "ingest/i1" || f.layout.IsModalVisible() {
		t.Errorf("opened %q, dialog open %v", opened, f.layout.IsModalVisible())
	}
}

func TestPreviewsKnowTheyAreReadOnly(t *testing.T) {
	srv := &backfillServer{runs: oneRun}
	f, _, a, _ := newBackfillFixture(t)
	writable := f.client
	web := httptest.NewServer(srv)
	defer web.Close()
	a.client = newClient(app.AirflowConfig{BaseURL: web.URL, Auth: app.AuthConfig{Token: "x"}, ReadOnly: true})
	openPreview(t, f, a, "Read-only mode")
	f.press(tcell.KeyRune, 'y')
	if _, creations := srv.asked(); len(creations) != 0 || !f.layout.IsModalVisible() {
		t.Error("created")
	}
	f.layout.DismissModal()

	f.store.SetActiveTab("runs")
	f.layout.SwitchTab("runs")
	f.layout.Runs().Update([]models.DAGRun{{DagId: "etl", RunId: "r", State: "success"}})
	for client, want := range map[*api.Client]bool{a.client: true, writable: false} {
		actions := &taskActions{client: client, store: f.store, post: f.post, layout: f.layout, logs: &logPane{}}
		actions.Rerun()
		view := f.app.GetFocus().(*views.RerunView)
		view.SetPreview(views.RerunOptions{}, []models.TaskInstance{{TaskId: "a", MapIndex: -1}}, nil)
		if got := strings.Contains(view.GetText(true), "Read-only mode"); got != want {
			t.Errorf("rerun says read-only: %v, want %v", got, want)
		}
		f.layout.DismissModal()
	}
}
