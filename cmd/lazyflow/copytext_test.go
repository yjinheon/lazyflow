package main

import (
	"errors"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gdamore/tcell/v2"
	"github.com/yjinheon/lazyflow/pkg/airflow/models"
)

func TestLogLevels(t *testing.T) {
	var extra atomic.Value
	extra.Store("")
	f := newUIFixture(t, func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "/quiet/") {
			_, _ = w.Write([]byte(`{"content":[{"event":"all fine","level":"info","timestamp":"2027-01-01"}]}`))
			return
		}
		_, _ = w.Write([]byte(`{"content":[
			{"event":"starting","level":"info","timestamp":"2027-01-01"},
			{"event":"it broke\nbadly","level":"error","timestamp":"2027-01-01"}` + extra.Load().(string) + `]}`))
	})
	p := &logPane{client: f.client, store: f.store, post: f.post, layout: f.layout, poller: f.poller, every: 10 * time.Millisecond}
	log := func() string { return f.layout.Logs().GetText(true) }
	shows := func(text string) func() bool { return func() bool { return strings.Contains(log(), text) } }

	p.NextLevel() // no log yet
	p.Open(models.TaskInstance{DagId: "etl", RunId: "r", TaskId: "load", MapIndex: -1, TryNumber: 1, State: "running"})
	f.until("the log", shows("badly"))
	if !shows("starting")() || strings.Contains(f.layout.Logs().GetTitle(), "+") {
		t.Fatalf("a log opens filtered: %q %q", f.layout.Logs().GetTitle(), log())
	}

	for range 3 { // INFO, WARN, ERROR
		p.NextLevel()
	}
	f.until("only errors", func() bool { return !shows("starting")() })
	if !shows("it broke\nbadly")() || !strings.Contains(f.layout.Logs().GetTitle(), "ERROR+ - load") {
		t.Errorf("errors: %q %q", f.layout.Logs().GetTitle(), log())
	}
	if got := p.CopyText(); !strings.Contains(got, "ERROR - it broke\nbadly") || strings.Contains(got, "starting") {
		t.Errorf("copied %q", got)
	}

	// A line that the level hides must not scroll the reader away.
	screen := tcell.NewSimulationScreen("")
	if err := screen.Init(); err != nil {
		t.Fatal(err)
	}
	f.layout.Logs().SetRect(0, 0, 80, 3) // one line of text
	f.layout.Logs().ScrollToBeginning()
	f.layout.Logs().Draw(screen)
	extra.Store(`,{"event":"still here","level":"info","timestamp":"2027-01-01"}`)
	f.until("the longer log", func() bool { return strings.Contains(p.text, "still here") })
	for deadline := time.After(100 * time.Millisecond); ; {
		select {
		case fn := <-f.posts:
			fn()
			continue
		case <-deadline:
		}
		break
	}
	f.layout.Logs().Draw(screen)
	if row, _ := f.layout.Logs().GetScrollOffset(); row != 0 {
		t.Errorf("a hidden line scrolled the log to %d", row)
	}

	// The same log again, over the message that it is loading.
	p.Open(p.ti)
	f.until("the log opened twice", shows("it broke"))

	// The level stays for the next log, which may have nothing at it.
	p.Open(models.TaskInstance{DagId: "etl", RunId: "r", TaskId: "quiet", MapIndex: -1, TryNumber: 1, State: "success"})
	f.until("a hint", shows("no ERROR+ lines"))
	if got := p.CopyText(); got != "" {
		t.Errorf("copied %q from a log without errors", got)
	}
	p.NextLevel()
	f.until("the whole log", shows("all fine"))

	p.Close("bye")
	if got := p.CopyText(); got != "" {
		t.Errorf("a closed log still copies %q", got)
	}
}

func TestCopyText(t *testing.T) {
	f := newUIFixture(t, nil)
	logs := &logPane{text: "[t] ERROR - x\n"}
	copied, truncated := "", false
	a := &taskActions{
		store: f.store, post: f.post, layout: f.layout, logs: logs,
		copy: func(text string) (int, bool, error) { copied = text; return len(text), truncated, nil },
	}
	screen := tcell.NewSimulationScreen("")
	if err := screen.Init(); err != nil {
		t.Fatal(err)
	}
	status := func() string {
		f.layout.StatusBar().SetRect(0, 0, 200, 1)
		f.layout.StatusBar().Draw(screen)
		return f.layout.StatusBar().GetText(true)
	}
	expect := func(tab, want, said string) {
		t.Helper()
		f.store.SetActiveTab(tab)
		copied = ""
		a.CopyText()
		if copied != want {
			t.Errorf("%s: copied %q, want %q", tab, copied, want)
		}
		if got := status(); !strings.Contains(got, said) {
			t.Errorf("%s: the status is %q, want %q", tab, got, said)
		}
	}

	expect("logs", "[t] ERROR - x\n", "14 bytes")
	expect("tasks", "[t] ERROR - x\n", "14 bytes")
	f.layout.Tasks().SetGridMode(true)
	expect("tasks", "", "Nothing to copy")
	expect("runs", "", "y copies logs")

	expect("code", "", "Nothing to copy")
	code := "x = [\"red\"]\n"
	f.layout.Code().SetHighlighted(code, "markup")
	expect("code", code, "Sent")
	f.layout.Code().SetMessage("Loading")
	expect("code", "", "Nothing to copy")

	expect("variables", "", "Nothing to copy")
	f.layout.Variables().Update([]models.Variable{
		{Key: "a", Value: `{"k": "[red]"}`}, {Key: "b", Value: "1\n2", Description: `"q"`},
	})
	expect("variables", "Key\tValue\tDescription\na\t{\"k\": \"[red]\"}\t\nb\t\"1\n2\"\t\"\"\"q\"\"\"\n", "Sent")
	f.layout.Connections().Update([]models.Connection{{ConnId: "db", ConnType: "postgres", Host: "h", Port: 5432, Login: "me"}})
	expect("connections", "Conn ID\tType\tHost\tPort\tSchema\tLogin\ndb\tpostgres\th\t5432\t\tme\n", "Sent")
	long := strings.Repeat("v", 3000) // the screen shows 80 of them
	f.layout.Config().Update(&models.AirflowConfigResponse{Sections: []models.AirflowConfigSection{
		{Section: "core", Options: []models.AirflowConfigOpt{{Key: "k", Value: long}}},
	}})
	expect("config", "Section\tKey\tValue\ncore\tk\t"+long+"\n", "3.0 KB")
	truncated = true
	expect("config", "Section\tKey\tValue\ncore\tk\t"+long+"\n", "only the last 3.0 KB")

	a.copy = func(string) (int, bool, error) { return 0, false, errors.New("closed") }
	a.CopyText()
	if got := status(); !strings.Contains(got, "copy: closed") {
		t.Errorf("a failed copy is not reported: %q", got)
	}
}
