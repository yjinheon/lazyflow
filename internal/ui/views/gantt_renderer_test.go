package views

import (
	"strings"
	"testing"
	"time"

	"github.com/gdamore/tcell/v2"
	"github.com/yjinheon/lazyflow/pkg/airflow/models"
)

func cellText(cells []Cell) string {
	var b strings.Builder
	for _, c := range cells {
		b.WriteRune(c.Char)
	}
	return b.String()
}

func TestRenderRunCells(t *testing.T) {
	from := time.Date(2026, 8, 1, 0, 0, 0, 0, time.UTC)
	to := from.Add(10 * time.Hour) // one cell per hour
	run := func(state string, startH, endH float64) models.DAGRun {
		at := func(h float64) time.Time { return from.Add(time.Duration(h * float64(time.Hour))) }
		return models.DAGRun{State: state, StartDate: at(startH), EndDate: at(endH)}
	}
	unfinished := models.DAGRun{State: "running", StartDate: from.Add(8 * time.Hour)}

	tests := []struct {
		name string
		runs []models.DAGRun
		want string
	}{
		{"sits at its own time, not the window's edge", []models.DAGRun{run("success", 2, 4)}, "  ██      "},
		{"a short run still gets a cell", []models.DAGRun{run("success", 5, 5.01)}, "     █    "},
		{"back-to-back runs stay distinguishable", []models.DAGRun{run("success", 2, 4), run("success", 4, 6)}, "  ██▐█    "},
		{"an unfinished run reaches now", []models.DAGRun{unfinished}, "        ██"},
		{"clipped to the window", []models.DAGRun{run("success", -5, 1), run("success", -5, -1)}, "█         "},
		{"not started yet", []models.DAGRun{{State: "queued"}}, "          "},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := cellText(renderRunCells(tt.runs, from, to, 10)); got != tt.want {
				t.Errorf("got  %q\nwant %q", got, tt.want)
			}
		})
	}

	// A failure sharing a cell with a success must win, whatever the order.
	cells := renderRunCells([]models.DAGRun{run("failed", 3, 3.2), run("success", 3.3, 3.9)}, from, to, 10)
	if cells[3].Color != "failed" {
		t.Errorf("shared cell color=%q, want failed", cells[3].Color)
	}
}

func TestRenderTimeAxis(t *testing.T) {
	from := time.Date(2026, 8, 1, 13, 30, 0, 0, time.UTC)
	got := renderTimeAxis(from, from.Add(24*time.Hour), 96) // 4 cells per hour
	if len([]rune(got)) != 96 {
		t.Fatalf("width=%d", len([]rune(got)))
	}
	// 14:00 is half an hour in, midnight ten and a half.
	if i := strings.Index(got, "14:00"); i != 2 {
		t.Errorf("14:00 at %d, want 2 in %q", i, got)
	}
	if i := strings.Index(got, "08-02"); i != 42 {
		t.Errorf("midnight at %d, want 42 in %q", i, got)
	}
}

func TestEmitRLE_collapsesAdjacent(t *testing.T) {
	out := EmitRLE([]Cell{
		{Char: '█', Color: "success"}, {Char: '█', Color: "success"},
		{Char: ' '}, {Char: '█', Color: "failed"},
	})
	if got := strings.Count(out, "[#"); got != 2 {
		t.Fatalf("expected 2 color spans, got %d in %q", got, out)
	}
}

func drawText(t *testing.T, v interface {
	SetRect(x, y, w, h int)
	Draw(tcell.Screen)
}, w, h int) []string {
	t.Helper()
	scr := tcell.NewSimulationScreen("UTF-8")
	if err := scr.Init(); err != nil {
		t.Fatal(err)
	}
	defer scr.Fini()
	scr.SetSize(w, h)
	v.SetRect(0, 0, w, h)
	v.Draw(scr)
	scr.Show()
	cells, _, _ := scr.GetContents()
	lines := make([]string, h)
	for y := range lines {
		var b strings.Builder
		for x := range w {
			if r := cells[y*w+x].Runes; len(r) > 0 {
				b.WriteRune(r[0])
			}
		}
		lines[y] = b.String()
	}
	return lines
}

func TestRunGanttView(t *testing.T) {
	now := time.Now()
	at := func(ago time.Duration) time.Time { return now.Add(-ago) }
	v := NewRunGanttView()
	v.Update([]models.DAGRun{
		{DagId: "b_dag", State: "failed", StartDate: at(3 * time.Hour), EndDate: at(2 * time.Hour)},
		{DagId: "a_dag", State: "success", StartDate: at(20 * time.Hour), EndDate: at(19 * time.Hour)},
		{DagId: "b_dag", State: "success", StartDate: at(5 * time.Hour), EndDate: at(4 * time.Hour)},
	}, false)
	var opened string
	v.SetOnSelected(func(dagId string) { opened = dagId })

	screen := strings.Join(drawText(t, v, 100, 12), "\n")
	if !strings.Contains(screen, "a_dag") || !strings.Contains(screen, "2 ✗1") {
		t.Fatalf("24h window:\n%s", screen)
	}

	// A mouse click lands on the bar column; the next arrow must not skip a row.
	v.table.Select(1, 2)
	v.table.InputHandler()(tcell.NewEventKey(tcell.KeyDown, 0, tcell.ModNone), nil)
	if row, _ := v.table.GetSelection(); row != 2 {
		t.Errorf("Down after a click on row 1 went to row %d", row)
	}

	// The cursor follows its DAG when a shorter window drops the row above it.
	v.table.Select(2, 0)
	v.CycleWindow(-1)
	screen = strings.Join(drawText(t, v, 100, 12), "\n")
	if strings.Contains(screen, "a_dag") {
		t.Fatalf("6h window still lists a DAG that last ran 19h ago:\n%s", screen)
	}
	v.table.InputHandler()(tcell.NewEventKey(tcell.KeyEnter, 0, tcell.ModNone), nil)
	if opened != "b_dag" {
		t.Errorf("Enter opened %q, want b_dag", opened)
	}
}
