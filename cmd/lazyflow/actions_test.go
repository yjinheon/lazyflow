package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gdamore/tcell/v2"
	"github.com/rivo/tview"
	"github.com/yjinheon/lazyflow/internal/api"
	"github.com/yjinheon/lazyflow/internal/app"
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
	if bodies[1]["dry_run"] != false || !reflect.DeepEqual(bodies[1]["task_ids"], []any{[]any{"load", 3.0}, "report"}) || bodies[1]["include_downstream"] != false {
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
	p := &logPane{client: f.client, store: f.store, post: f.post, layout: f.layout, poller: f.poller}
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
	p := &logPane{client: f.client, store: f.store, post: f.post, layout: f.layout, poller: f.poller}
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
