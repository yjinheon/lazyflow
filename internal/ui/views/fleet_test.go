package views

import (
	"strings"
	"testing"
	"time"

	"github.com/gdamore/tcell/v2"
	"github.com/yjinheon/lazyflow/pkg/airflow/models"
)

func TestFleetView(t *testing.T) {
	now := time.Now()
	run := func(dag, id, state string, ago, took time.Duration) models.DAGRun {
		r := models.DAGRun{DagId: dag, RunId: id, State: state, StartDate: now.Add(-ago)}
		if state != "running" {
			r.EndDate = r.StartDate.Add(took)
		}
		return r
	}
	v := NewFleetView()
	v.render(now)
	if v.Selected() != "" {
		t.Errorf("%q selected before any data", v.Selected())
	}
	if got := v.table.GetCell(1, 0).Text; !strings.Contains(got, "Loading") {
		t.Fatalf("before any data: %q", got)
	}

	v.UpdateDAGs([]models.DAG{{DagId: "good"}, {DagId: "bad"}, {DagId: "off", IsPaused: true}})
	runs := []models.DAGRun{
		run("bad", "1", "failed", time.Hour, time.Minute),
		run("bad", "2", "success", 72*time.Hour, time.Minute),
		run("good", "now", "running", 30*time.Minute, 0),
	}
	for i := range 3 {
		runs = append(runs, run("good", string(rune('a'+i)), "success", time.Duration(i+2)*time.Hour, 10*time.Minute))
	}
	v.UpdateRuns(runs, false)
	v.render(now)

	if v.rows[0].DagId != "bad" || v.table.GetCell(1, 4).Text != "50%" {
		t.Errorf("first row %q at %q, want bad at 50%%", v.rows[0].DagId, v.table.GetCell(1, 4).Text)
	}
	if last := v.table.GetCell(2, 7).Text; !strings.Contains(last, "3.0x") {
		t.Errorf("slow run not flagged: %q", last)
	}
	header := v.header.GetText(true)
	for _, want := range []string{"2 DAGs", "1 paused", "80%", "running 1", "slow 1"} {
		if !strings.Contains(header, want) {
			t.Errorf("header %q lacks %q", header, want)
		}
	}

	// The cursor follows its DAG when a shorter window reorders the list.
	var opened string
	v.SetOnSelected(func(id string) { opened = id })
	v.table.Select(2, 0)
	v.CycleWindow(-1)
	v.render(now)
	if v.table.GetCell(1, 4).Text != "0%" {
		t.Errorf("24h window: bad at %q, want 0%%", v.table.GetCell(1, 4).Text)
	}
	v.table.InputHandler()(tcell.NewEventKey(tcell.KeyEnter, 0, tcell.ModNone), nil)
	if opened != "good" || v.Selected() != "good" {
		t.Errorf("Enter opened %q, want good", opened)
	}
}

func TestFleetClickKeepsArrowsInStep(t *testing.T) {
	v := NewFleetView()
	v.UpdateDAGs([]models.DAG{{DagId: "a"}, {DagId: "b"}, {DagId: "c"}, {DagId: "d"}})
	v.UpdateRuns(nil, false)
	v.render(time.Now())
	v.table.Select(4, -1) // a click right of the last column
	v.table.InputHandler()(tcell.NewEventKey(tcell.KeyUp, 0, tcell.ModNone), nil)
	if row, _ := v.table.GetSelection(); row != 3 {
		t.Errorf("Up after a click on row 4 went to row %d", row)
	}
}
