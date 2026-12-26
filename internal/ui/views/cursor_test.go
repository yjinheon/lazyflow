package views

import (
	"fmt"
	"testing"

	"github.com/gdamore/tcell/v2"
	"github.com/rivo/tview"
	"github.com/yjinheon/lazyflow/pkg/airflow/models"
)

// drawTable returns a function that draws tbl, ten rows high below its header, and
// reports the row the cursor is on, or fails if that row is not on the screen.
func drawTable(t *testing.T, tbl *tview.Table) func(when string) int {
	t.Helper()
	screen := tcell.NewSimulationScreen("")
	if err := screen.Init(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(screen.Fini)
	tbl.SetRect(0, 0, 80, 13)
	return func(when string) int {
		t.Helper()
		tbl.Draw(screen)
		row, _ := tbl.GetSelection()
		offset, _ := tbl.GetOffset()
		if row <= offset || row > offset+10 {
			t.Errorf("%s: the cursor is on row %d, the screen shows %d to %d", when, row, offset+1, offset+10)
		}
		return row
	}
}

func dagsNamed(prefix string, n int) (dags []models.DAG) {
	for i := range n {
		dags = append(dags, models.DAG{DagId: fmt.Sprintf("%s%02d", prefix, i)})
	}
	return dags
}

func TestDagListCursorSurvivesASearch(t *testing.T) {
	v := NewDagListView()
	draw := drawTable(t, v.Table)
	v.Update(append(dagsNamed("etl", 60), dagsNamed("report", 2)...))
	draw("opened")
	for _, start := range []int{30, 58} { // the middle, and near the end
		v.Select(start, 0)
		draw("moved")

		v.Search("report")
		if got := v.Selected(); got != "report00" {
			t.Errorf("from row %d: a search that hides the cursor's DAG selects %q before it is drawn", start, got)
		}
		draw("searched")
		v.Search("")
		if got := v.Selected(); got != "report00" {
			t.Errorf("from row %d: clearing the search moved the cursor to %q", start, got)
		}
		draw("cleared")

		v.Search("nothing")
		if got := v.Selected(); got != "" {
			t.Errorf("an empty list selects %q", got)
		}
		v.Search("")
		draw("cleared an empty search")
	}
}

// A typo in a search empties the list; correcting it must bring the cursor back.
func TestDagListCursorSurvivesAnEmptyList(t *testing.T) {
	v := NewDagListView()
	draw := drawTable(t, v.Table)
	v.Update(dagsNamed("etl", 60))
	draw("opened")
	for name, empty := range map[string]func(){
		"a typo":           func() { v.Search("etx"); v.Search("etxx"); v.Search("et") },
		"a poll in a typo": func() { v.Search("etx"); v.Update(dagsNamed("etl", 60)); v.Search("") },
		"an empty poll":    func() { v.Update(nil); v.Update(dagsNamed("etl", 60)) },
	} {
		v.Select(50, 0)
		draw("moved")
		empty()
		if got := v.Selected(); got != "etl49" {
			t.Errorf("%s moved the cursor from etl49 to %q", name, got)
		}
		draw(name)
	}
}

// Without moving the cursor off the first row, the wheel scrolls it out of sight.
func TestDagListSearchShowsTheCursorAfterTheWheel(t *testing.T) {
	v := NewDagListView()
	draw := drawTable(t, v.Table)
	v.Update(append(dagsNamed("a", 1), dagsNamed("etl", 60)...))
	draw("opened")
	v.SetOffset(30, 0)
	v.Search("a0")
	v.Search("")
	draw("searched")
	v.SetOffset(30, 0)
	v.SetFilter("active")
	draw("filtered")
}

func TestDagListPollKeepsTheCursorOnItsDag(t *testing.T) {
	v := NewDagListView()
	draw := drawTable(t, v.Table)
	v.Update(dagsNamed("etl", 40))
	draw("opened")
	v.Select(20, 0)
	draw("moved")

	v.Update(append(dagsNamed("a", 3), dagsNamed("etl", 40)...)) // three new DAGs above
	draw("polled")
	if got := v.Selected(); got != "etl19" {
		t.Errorf("new DAGs above moved the cursor from etl19 to %q", got)
	}

	v.Update(dagsNamed("etl", 5)) // the cursor's DAG and the end of the list are gone
	draw("shrunk")
	if got := v.Selected(); got != "etl04" {
		t.Errorf("a shorter list selects %q, want its last DAG", got)
	}
}

func TestTaskDefinitionsOpenWithTheCursorAtTheTop(t *testing.T) {
	tasks := func(prefix string) (l []models.Task) {
		for i := range 60 {
			l = append(l, models.Task{TaskId: fmt.Sprintf("%s%02d", prefix, i)})
		}
		return l
	}
	for _, drawnWhileLoading := range []bool{false, true} {
		v := NewTasksView()
		draw := drawTable(t, v.table)
		v.UpdateDefinitions("one", tasks("a"))
		draw("opened")
		v.table.Select(56, 0)
		draw("moved")
		v.UpdateDefinitions("one", tasks("a"))
		if got := draw("refreshed"); got != 56 {
			t.Errorf("a refresh moved the cursor from row 56 to %d", got)
		}

		v.UpdateDefinitions("two", nil) // as when a DAG is opened
		if drawnWhileLoading {
			v.table.Draw(tcell.NewSimulationScreen(""))
		}
		v.UpdateDefinitions("two", tasks("b"))
		if got := draw("another DAG"); got != 1 {
			t.Errorf("another DAG opens with the cursor on row %d", got)
		}
	}
}

func TestRunsShowTheCursorAfterTheWheel(t *testing.T) {
	runs := func(prefix string) (l []models.DAGRun) {
		for i := range 40 {
			l = append(l, models.DAGRun{RunId: fmt.Sprintf("%s%02d", prefix, i), State: "running"})
		}
		return l
	}
	v := NewRunsView()
	draw := drawTable(t, v.Table)
	v.Update(runs("a"))
	draw("opened")

	v.SetOffset(20, 0)
	v.SetLoading()
	v.Update(runs("b")) // known from an earlier visit, so there is no draw in between
	if got := draw("another DAG"); got != 1 {
		t.Errorf("another DAG opens with the cursor on row %d", got)
	}

	v.SetOffset(20, 0)
	v.SetStateFilter("running", v.since)
	draw("filtered")
	v.SetOffset(20, 0)
	v.ClearFilter()
	draw("filter cleared")
}
