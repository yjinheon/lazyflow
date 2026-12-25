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
	press := func(k tcell.Key, r rune) bool {
		created = nil
		v.InputHandler()(tcell.NewEventKey(k, r, tcell.ModNone), nil)
		return created != nil
	}
	yes := func() bool { return press(tcell.KeyRune, 'y') }
	if yes() {
		t.Error("created before Airflow answered")
	}
	runs := []models.DryRunBackfill{{PartitionKey: "2026-12-04"}}
	for name, p := range map[string]BackfillPreview{
		"empty":          {},
		"another active": {Runs: runs, Active: 3},
		"changed":        {Runs: runs, Changed: true},
		"read-only":      {Runs: runs, ReadOnly: true},
	} {
		p.Zone = time.UTC
		if v.SetPreview(p, nil); yes() {
			t.Errorf("created although the preview is: %s", name)
		}
	}
	if v.SetPreview(BackfillPreview{Runs: runs}, errors.New("422")); yes() {
		t.Error("created after a failed preview")
	}
	good := BackfillPreview{Request: models.BackfillRequest{DagId: "etl"}, Runs: runs, DAGPaused: true, Zone: time.UTC}
	v.SetPreview(good, nil)
	if text := v.GetText(true); !strings.Contains(text, "2026-12-04") || !strings.Contains(text, "paused") {
		t.Errorf("preview:\n%s", text)
	}
	if press(tcell.KeyEnter, 0) { // it may be left over from the form
		t.Error("Enter confirmed")
	}
	if !yes() || created.Request.DagId != "etl" {
		t.Errorf("created=%+v", created)
	}
	if yes() {
		t.Error("confirmed twice")
	}
	if v.SetPreview(good, nil); !yes() {
		t.Error("the new list cannot be confirmed")
	}
}

func TestBackfillPreviewShowsDatesInOneZone(t *testing.T) {
	seoul := time.FixedZone("KST", 9*3600)
	due := func(s string) *time.Time {
		at, err := time.Parse(time.RFC3339, s)
		if err != nil {
			t.Fatal(err)
		}
		return &at
	}
	v := NewBackfillPreviewView("etl", nil, nil)
	p := BackfillPreview{
		Zone:    seoul,
		Request: models.BackfillRequest{FromDate: *due("2026-12-19T15:00:00Z"), ToDate: *due("2026-12-21T14:59:59Z")},
		Runs:    []models.DryRunBackfill{{LogicalDate: due("2026-12-20T00:00:00+09:00")}, {LogicalDate: due("2026-12-20T15:00:00Z")}},
	}
	v.SetPreview(p, nil)
	text := v.GetText(true)
	if strings.Contains(text, "UTC") || strings.Count(text, "2026-12-20 00:00 KST") != 2 || !strings.Contains(text, "2026-12-21 00:00 KST") {
		t.Errorf("mixed zones:\n%s", text)
	}
	if strings.Contains(text, "other dates") {
		t.Error("warned about dates that were asked for")
	}
	p.Runs = []models.DryRunBackfill{{PartitionKey: "2026-12-18", PartitionDate: due("2026-12-18T18:00:00Z")}}
	if v.SetPreview(p, nil); !strings.Contains(v.GetText(true), "other dates") {
		t.Error("no warning about a partition of another date")
	}
}

func TestCalendarKeepsTheCursorOnScreen(t *testing.T) {
	v := loadedCalendar(t)
	screen := tcell.NewSimulationScreen("")
	if err := screen.Init(); err != nil {
		t.Fatal(err)
	}
	screen.SetSize(100, 10) // five weeks
	v.SetRect(0, 0, 100, 10)
	shows := func(want string) {
		t.Helper()
		screen.Clear()
		v.Draw(screen)
		screen.Show()
		cells, w, h := screen.GetContents()
		var b strings.Builder
		for i := range w * h {
			b.WriteString(string(cells[i].Runes))
		}
		if text := b.String(); !strings.Contains(text, want) || !strings.Contains(text, "Mon     Tue") {
			t.Errorf("%q or the weekdays are not on screen", want)
		}
	}
	shows("Dec 21")
	pressOn(v, tcell.KeyHome)
	shows("Oct 05")
	pressOn(v, tcell.KeyEnd)
	shows("Dec 21")
}

func TestCalendarTurnAfterAnError(t *testing.T) {
	v := loadedCalendar(t)
	pressOn(v, 'v')
	v.Turn(-1)
	v.SetError(v.Page(), "timeout")
	if !v.Turn(1) || v.Page().Back != 0 {
		t.Error("stuck on the page that failed")
	}
	if v.ClearRange() {
		t.Error("the range outlived its page")
	}
}
