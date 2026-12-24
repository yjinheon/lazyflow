package views

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/gdamore/tcell/v2"
	"github.com/yjinheon/lazyflow/internal/metrics"
	"github.com/yjinheon/lazyflow/pkg/airflow/models"
)

func dec(d int) time.Time { return time.Date(2026, 12, d, 0, 0, 0, 0, time.UTC) }

func loadedCalendar(t *testing.T) *CalendarView {
	t.Helper()
	slot := func(id, state string) metrics.Slot {
		return metrics.Slot{Label: id, Run: &models.DAGRun{DagId: "etl", RunId: id, State: state}}
	}
	v := NewCalendarView()
	v.SetDAG("etl")
	v.Update(metrics.CalendarData{
		CalendarPage: v.Page(), First: dec(21).AddDate(0, 0, -77), Today: dec(24), Zone: time.UTC,
		Days: metrics.Calendar{
			dec(22): {{Label: "gap"}, slot("ok", "success"), slot("bad", "failed")},
			dec(23): {{Label: "gone"}},
		},
	})
	return v
}

func pressOn(v *CalendarView, keys ...any) {
	for _, k := range keys {
		ev := tcell.NewEventKey(tcell.KeyRune, ' ', tcell.ModNone)
		switch k := k.(type) {
		case rune:
			ev = tcell.NewEventKey(tcell.KeyRune, k, tcell.ModNone)
		case tcell.Key:
			ev = tcell.NewEventKey(k, 0, tcell.ModNone)
		}
		v.table.InputHandler()(ev, nil)
	}
}

func TestCalendarSelection(t *testing.T) {
	v := loadedCalendar(t)
	check := func(from, to time.Time, state string) {
		t.Helper()
		if f, l, s, ok := v.Selection(); !ok || !f.Equal(from) || !l.Equal(to) || s != state {
			t.Errorf("selection %v..%v %q (%v), want %v..%v %q", f, l, s, ok, from, to, state)
		}
	}
	check(dec(24), dec(24), "")
	pressOn(v, tcell.KeyRight, tcell.KeyDown) // there is no tomorrow
	check(dec(24), dec(24), "")
	pressOn(v, 'h', 'v', 'h')
	check(dec(22), dec(23), "failed")
	pressOn(v, tcell.KeyUp)
	check(dec(15), dec(23), "failed")
	if !v.ClearRange() || v.ClearRange() {
		t.Error("ClearRange should report whether there was a range")
	}
	check(dec(15), dec(15), "")
	pressOn(v, tcell.KeyHome, tcell.KeyUp, tcell.KeyLeft)
	check(v.data.First, v.data.First, "")

	// Reloading keeps the cursor.
	v.Update(v.data)
	check(v.data.First, v.data.First, "")
}

func TestCalendarOpensTheRunToLookAt(t *testing.T) {
	v := loadedCalendar(t)
	opened := ""
	v.SetOnOpen(func(r models.DAGRun) { opened = r.RunId })
	pressOn(v, tcell.KeyLeft, tcell.KeyEnter)
	if opened != "" {
		t.Errorf("opened %q on a date without a run", opened)
	}
	pressOn(v, tcell.KeyLeft, tcell.KeyEnter)
	if opened != "bad" {
		t.Errorf("opened %q, want the failed run", opened)
	}
}

func TestCalendarDropsAnswersForOtherPages(t *testing.T) {
	v := loadedCalendar(t)
	old := v.data
	pressOn(v, tcell.KeyLeft)
	if !v.Turn(-1) || v.Page().Back != 1 {
		t.Fatalf("page=%+v", v.Page())
	}
	v.Update(old)
	if _, _, _, ok := v.Selection(); ok {
		t.Error("the page before was shown as the one asked for")
	}
	old.CalendarPage, old.First = v.Page(), old.First.AddDate(0, 0, -84)
	v.Update(old)
	if from, _, _, _ := v.Selection(); !from.Equal(dec(23).AddDate(0, 0, -84)) {
		t.Errorf("cursor on %v, want the same place on the older page", from)
	}

	v.SetDAG("other")
	v.Update(old)
	if _, _, _, ok := v.Selection(); ok {
		t.Error("another DAG's calendar was shown")
	}
	v.SetError(old.CalendarPage, "late")
	if strings.Contains(v.detail.GetText(true), "late") {
		t.Error("another DAG's error was shown")
	}
	v.SetError(v.Page(), "timeout")
	if !strings.Contains(v.detail.GetText(true), "timeout") {
		t.Error("the error is not shown")
	}
	if v.Turn(1) {
		t.Error("turned past the newest page")
	}
}

func TestBackfillPreviewConfirmsOnlyWhatItLists(t *testing.T) {
	var created *BackfillPreview
	v := NewBackfillPreviewView("etl", nil, func(p BackfillPreview) { created = &p })
	enter := func() bool {
		created = nil
		v.InputHandler()(tcell.NewEventKey(tcell.KeyEnter, 0, tcell.ModNone), nil)
		return created != nil
	}
	if enter() {
		t.Error("created before Airflow answered")
	}
	runs := []models.DryRunBackfill{{PartitionKey: "2026-12-04"}}
	for name, p := range map[string]BackfillPreview{
		"empty":          {},
		"another active": {Runs: runs, Active: 3},
	} {
		if v.SetPreview(p, nil); enter() {
			t.Errorf("created although the preview is: %s", name)
		}
	}
	if v.SetPreview(BackfillPreview{Runs: runs}, errors.New("422")); enter() {
		t.Error("created after a failed preview")
	}
	v.SetPreview(BackfillPreview{Request: models.BackfillRequest{DagId: "etl"}, Runs: runs, DAGPaused: true}, nil)
	if text := v.GetText(true); !strings.Contains(text, "2026-12-04") || !strings.Contains(text, "paused") {
		t.Errorf("preview:\n%s", text)
	}
	if !enter() || created.Request.DagId != "etl" {
		t.Errorf("created=%+v", created)
	}
}
