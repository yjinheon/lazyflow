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

type fakeSized struct {
	*tview.TextView
	width, height int
}

func (s *fakeSized) Size() (int, int) { return s.width, s.height }

func TestFittedDialogFollowsItsContent(t *testing.T) {
	scr := tcell.NewSimulationScreen("UTF-8")
	if err := scr.Init(); err != nil {
		t.Fatal(err)
	}
	defer scr.Fini()
	content := &fakeSized{TextView: tview.NewTextView()}
	dialog := &fitted{sized: content}
	dialog.SetRect(0, 0, 140, 50)
	for size, want := range map[[2]int][4]int{
		{72, 8}:    {34, 21, 72, 8},
		{100, 20}:  {20, 15, 100, 20},
		{300, 400}: {10, 5, 120, 40}, // more than fits
	} {
		content.width, content.height = size[0], size[1]
		dialog.Draw(scr)
		x, y, w, h := content.GetRect()
		if got := [4]int{x, y, w, h}; got != want {
			t.Errorf("%v is drawn at %v, want %v", size, got, want)
		}
	}
}
