package views

import (
	"github.com/rivo/tview"
)

type LogsView struct {
	*tview.TextView
}

func NewLogsView() *LogsView {
	v := &LogsView{
		TextView: tview.NewTextView(),
	}
	v.SetBorder(true).SetTitle(" Task Logs ")
	v.SetDynamicColors(true).SetScrollable(true)
	v.SetText("[gray]Select a task to view logs")
	return v
}

func (v *LogsView) SetContent(text string) {
	v.SetText(tview.Escape(text))
	v.ScrollToEnd()
}

// SetHighlighted takes pre-rendered markup from HighlightLogs.
func (v *LogsView) SetHighlighted(markup string) {
	v.SetText(markup)
	v.ScrollToEnd()
}

func (v *LogsView) SetMessage(msg string) {
	v.SetText("[gray]" + tview.Escape(msg))
	v.ScrollToBeginning()
}

// SetLogTitle names the log on screen; empty restores the plain title.
func (v *LogsView) SetLogTitle(text string) {
	if text != "" {
		text = "- " + tview.Escape(text) + " "
	}
	v.SetTitle(" Task Logs " + text)
}

func (v *LogsView) SetError(msg string) {
	v.SetText("[red]" + tview.Escape(msg))
	v.ScrollToEnd()
}

func (v *LogsView) Root() *tview.TextView {
	return v.TextView
}
