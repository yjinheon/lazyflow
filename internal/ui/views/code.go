package views

import (
	"github.com/rivo/tview"
)

type CodeView struct {
	*tview.TextView
	source string // what CopyText returns; empty while there is no code on screen
}

func NewCodeView() *CodeView {
	v := &CodeView{
		TextView: tview.NewTextView(),
	}
	v.SetBorder(true).SetTitle(" DAG Code ")
	v.SetDynamicColors(true).SetScrollable(true).SetWrap(false)
	v.SetText("[gray]Select a DAG to view source code")
	return v
}

func (v *CodeView) SetContent(code string) {
	v.source = code
	v.SetText(tview.Escape(code))
	v.ScrollToBeginning()
}

// SetHighlighted takes the code and its pre-rendered tview markup (see
// HighlightPython), which is produced off the tview goroutine because highlighting
// is CPU-bound.
func (v *CodeView) SetHighlighted(code, markup string) {
	v.source = code
	v.SetText(markup)
	v.ScrollToBeginning()
}

func (v *CodeView) SetMessage(msg string) {
	v.source = ""
	v.SetText("[gray]" + tview.Escape(msg))
	v.ScrollToBeginning()
}

func (v *CodeView) SetError(msg string) {
	v.source = ""
	v.SetText("[red]" + tview.Escape(msg))
	v.ScrollToBeginning()
}

// CopyText returns the source code on screen.
func (v *CodeView) CopyText() string { return v.source }

func (v *CodeView) Root() *tview.TextView {
	return v.TextView
}
