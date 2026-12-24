package layout

import (
	"testing"

	"github.com/gdamore/tcell/v2"
	"github.com/rivo/tview"
)

// Keys go to whatever has the focus, so a click beside a dialog must not reach
// the panels behind it.
func TestBackdropTakesNoClicks(t *testing.T) {
	scr := tcell.NewSimulationScreen("UTF-8")
	if err := scr.Init(); err != nil {
		t.Fatal(err)
	}
	defer scr.Fini()
	scr.SetSize(100, 40)
	table := tview.NewTable().SetCellSimple(0, 0, "behind")
	dialog := tview.NewTextView()
	pages := tview.NewPages().
		AddPage("main", backdrop{table}, true, true).
		AddPage("modal", centerPrimitive(dialog, 20, 10), true, true)
	pages.SetRect(0, 0, 100, 40)
	pages.Draw(scr)

	var focus tview.Primitive
	click := func(x, y int) {
		focus = nil
		pages.MouseHandler()(tview.MouseLeftDown, tcell.NewEventMouse(x, y, tcell.Button1, tcell.ModNone),
			func(p tview.Primitive) { focus = p })
	}
	click(2, 2)
	if focus != nil {
		t.Errorf("a click beside the dialog focused %T", focus)
	}
	click(50, 20)
	if focus != dialog {
		t.Errorf("a click on the dialog focused %T", focus)
	}
}
