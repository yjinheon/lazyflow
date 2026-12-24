package views

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/gdamore/tcell/v2"
	"github.com/yjinheon/lazyflow/pkg/airflow/models"
)

func gridFixture() GridData {
	t0 := time.Date(2026, 12, 24, 0, 0, 0, 0, time.UTC)
	data := GridData{DagId: "etl", Defs: []models.Task{taskOf("extract"), taskOf("load", "extract")}, Instances: map[string][]models.TaskInstance{}}
	for i := range 3 {
		id := fmt.Sprint("r", i)
		start := t0.Add(time.Duration(i) * time.Hour)
		data.Runs = append(data.Runs, models.DAGRun{DagId: "etl", RunId: id, State: "failed", StartDate: start, EndDate: start.Add(time.Duration(i+1) * time.Minute)})
		data.Instances[id] = []models.TaskInstance{
			tiOf("load", "failed", start, start.Add(time.Minute)),
			tiOf("extract", "success", start, start.Add(time.Minute)),
		}
	}
	data.Instances["r0"] = data.Instances["r0"][1:] // load did not exist yet
	return data
}

func gridRow(v *RunGridView, row int) string {
	var b strings.Builder
	for col := range v.table.GetColumnCount() {
		b.WriteString(v.table.GetCell(row, col).Text + "|")
	}
	return b.String()
}

func TestRunGridShowsTasksByRun(t *testing.T) {
	v := NewRunGridView()
	v.Update(gridFixture())

	// Dependency order, oldest run first, failures counted, gaps visible.
	if got := gridRow(v, 1); got != "extract||■|■|■|" {
		t.Errorf("extract row=%q", got)
	}
	if got := gridRow(v, 2); got != "load|2/3|·|✗|✗|" {
		t.Errorf("load row=%q", got)
	}
	if got := gridRow(v, 0); !strings.HasSuffix(got, "|▃|▅|█|") {
		t.Errorf("run durations=%q", got)
	}
	if text := v.detail.GetText(true); !strings.Contains(text, "r2") || !strings.Contains(text, "extract") {
		t.Errorf("the cursor should start on the newest run: %q", text)
	}
}

func TestRunGridCursorAndEnter(t *testing.T) {
	v := NewRunGridView()
	data := gridFixture()
	v.Update(data)
	var got string
	v.SetOnSelected(func(runId, taskId string) { got = runId + "/" + taskId })
	enter := func() string {
		v.table.InputHandler()(tcell.NewEventKey(tcell.KeyEnter, 0, tcell.ModNone), nil)
		return got
	}

	v.table.Select(2, gridFirstRun+1)
	if enter() != "r1/load" {
		t.Fatalf("Enter opened %q, want r1/load", got)
	}
	// A new run pushes the oldest one out; the cursor stays on r1.
	data.Runs = append(data.Runs[1:], models.DAGRun{DagId: "etl", RunId: "r3", State: "queued"})
	v.Update(data)
	if enter() != "r1/load" {
		t.Fatalf("after a refresh Enter opened %q, want r1/load", got)
	}
	v.table.Select(0, 0) // a click on the corner
	if enter() != "r1/extract" {
		t.Fatalf("after a click on the header Enter opened %q, want the nearest cell", got)
	}
	data.DagId = "other"
	v.Update(data)
	if enter() != "r3/extract" {
		t.Fatalf("another DAG should start on its newest run, got %q", got)
	}
}

func TestRunGridCursorStopsAtEdges(t *testing.T) {
	v := NewRunGridView()
	v.Update(gridFixture())
	v.SetRect(0, 0, 80, 20)
	first, last := gridFirstRun, gridFirstRun+2
	for _, c := range []struct {
		key      tcell.Key
		r        rune
		from, to [2]int
	}{
		{tcell.KeyUp, 0, [2]int{1, last}, [2]int{1, last}},
		{tcell.KeyRune, 'k', [2]int{1, last}, [2]int{1, last}},
		{tcell.KeyUp, 0, [2]int{2, last}, [2]int{1, last}},
		{tcell.KeyPgUp, 0, [2]int{2, last}, [2]int{1, last}},
		{tcell.KeyLeft, 0, [2]int{2, first}, [2]int{2, first}},
		{tcell.KeyRight, 0, [2]int{1, last}, [2]int{1, last}},
		{tcell.KeyRune, 'h', [2]int{2, last}, [2]int{2, last - 1}},
		{tcell.KeyDown, 0, [2]int{2, last}, [2]int{2, last}},
	} {
		v.table.Select(c.from[0], c.from[1])
		v.table.InputHandler()(tcell.NewEventKey(c.key, c.r, tcell.ModNone), nil)
		if row, col := v.table.GetSelection(); [2]int{row, col} != c.to {
			t.Errorf("key %v %q from %v went to (%d,%d), want %v", c.key, c.r, c.from, row, col, c.to)
		}
	}
}

func TestRunGridTellsNotLoadedFromNotRun(t *testing.T) {
	v := NewRunGridView()
	data := gridFixture()
	delete(data.Instances, "r1")
	v.Update(data)
	if got := gridRow(v, 2); got != "load|1/3|·|?|✗|" {
		t.Errorf("load row=%q", got)
	}
}

func TestLatestRuns(t *testing.T) {
	t0 := time.Date(2026, 12, 24, 0, 0, 0, 0, time.UTC)
	runs := []models.DAGRun{{DagId: "etl", RunId: "queued", RunAfter: t0}}
	for i := range 30 {
		runs = append(runs, models.DAGRun{DagId: "etl", RunId: fmt.Sprint(i), StartDate: t0.Add(-time.Duration(i) * time.Hour)})
	}
	got := LatestRuns("etl", runs, runs, []models.DAGRun{{DagId: "other", RunId: "x", StartDate: t0}})
	if len(got) != GridRuns || got[len(got)-1].RunId != "queued" || got[len(got)-2].RunId != "0" || got[0].RunId != "18" {
		t.Fatalf("got %d runs, first %q, last %q", len(got), got[0].RunId, got[len(got)-1].RunId)
	}

	// A backfill queues 40 runs at once: the history must stay visible.
	for i := range 40 {
		runs = append(runs, models.DAGRun{DagId: "etl", RunId: fmt.Sprint("bf", i), RunAfter: t0.AddDate(0, 0, -i)})
	}
	got = LatestRuns("etl", runs)
	if len(got) != GridRuns || got[GridRuns-gridMaxWaiting-1].RunId != "0" || got[GridRuns-gridMaxWaiting].RunId != "bf39" {
		t.Fatalf("queued runs took over the grid: %+v", got)
	}
}

func TestExecutionFocusTaskOpensItsGroup(t *testing.T) {
	t0 := time.Date(2026, 12, 24, 0, 0, 0, 0, time.UTC)
	v := NewExecutionView()
	v.UpdateRun(RunData{Run: models.DAGRun{RunId: "r"}, Instances: []models.TaskInstance{
		tiOf("start", "success", t0, t0.Add(time.Second)),
		tiOf("etl.a", "success", t0, t0.Add(time.Second)),
		tiOf("etl.b", "failed", t0, t0.Add(time.Second)),
	}})
	v.FocusTask("etl.b")
	if row, _ := v.taskList.GetSelection(); row < 1 || v.rows[row-1].taskId != "etl.b" {
		t.Fatalf("cursor on row %d of %+v", row, v.rows)
	}
}
