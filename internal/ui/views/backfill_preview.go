package views

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/gdamore/tcell/v2"
	"github.com/rivo/tview"
	"github.com/yjinheon/lazyflow/internal/ui/theme"
	"github.com/yjinheon/lazyflow/pkg/airflow/models"
)

// BackfillPreview is what is known about a backfill before it is created.
type BackfillPreview struct {
	Request   models.BackfillRequest
	Runs      []models.DryRunBackfill // what Airflow would create
	Active    int                     // id of a backfill of the DAG that has not ended; 0 if none
	DAGPaused bool
}

// BackfillPreviewView asks for confirmation before a backfill is created. Enter
// works only once Airflow has listed the runs, and creates that very request.
type BackfillPreviewView struct {
	*tview.TextView
	dagId     string
	preview   *BackfillPreview
	failure   string
	onEdit    func()
	onConfirm func(BackfillPreview)
}

func NewBackfillPreviewView(dagId string, onEdit func(), onConfirm func(BackfillPreview)) *BackfillPreviewView {
	v := &BackfillPreviewView{
		TextView: tview.NewTextView().SetDynamicColors(true).SetWrap(false),
		dagId:    dagId, onEdit: onEdit, onConfirm: onConfirm,
	}
	v.SetBorder(true).SetTitle(" Backfill ").SetBorderColor(theme.ActiveTheme().StatusPaused)
	v.SetInputCapture(v.handle)
	v.render()
	return v
}

// SetPreview fills in the answer.
func (v *BackfillPreviewView) SetPreview(p BackfillPreview, err error) {
	v.preview, v.failure = &p, ""
	if err != nil {
		v.preview, v.failure = nil, err.Error()
	}
	v.render()
}

// blocked says why Enter does nothing, or "" when the backfill may be created.
func (v *BackfillPreviewView) blocked() string {
	switch {
	case v.failure != "":
		return "No preview: " + v.failure
	case v.preview == nil:
		return "Asking Airflow which runs this creates..."
	case v.preview.Active > 0:
		return fmt.Sprintf("Backfill #%d of this DAG has not ended. Airflow allows one at a time.", v.preview.Active)
	case len(v.preview.Runs) == 0:
		return "Nothing to create for these dates."
	}
	return ""
}

func (v *BackfillPreviewView) handle(event *tcell.EventKey) *tcell.EventKey {
	switch {
	case event.Key() == tcell.KeyEnter:
		if v.blocked() == "" {
			v.onConfirm(*v.preview)
		}
		return nil
	case event.Rune() == 'e':
		v.onEdit()
		return nil
	}
	return event // scrolling
}

func (v *BackfillPreviewView) render() {
	var b strings.Builder
	fmt.Fprintf(&b, " [yellow]DAG:[-]       %s\n", tview.Escape(v.dagId))
	if v.preview != nil {
		req := v.preview.Request
		const layout = "2006-01-02 15:04 MST"
		fmt.Fprintf(&b, " [yellow]From:[-]      %s\n [yellow]To:[-]        %s\n", req.FromDate.Format(layout), req.ToDate.Format(layout))
		fmt.Fprintf(&b, " [yellow]Runs for:[-]  %s\n [yellow]At once:[-]   %d\n", ReprocessLabel(req.Reprocess), req.MaxActiveRuns)
		if len(req.Conf) > 0 {
			conf, _ := json.Marshal(req.Conf)
			fmt.Fprintf(&b, " [yellow]Conf:[-]      %s\n", tview.Escape(truncate(string(conf), 60)))
		}
	}
	b.WriteString("\n")
	if reason := v.blocked(); reason != "" {
		fmt.Fprintf(&b, " [yellow]%s[-]\n [::b]e[::-] edits, [::b]Esc[::-] cancels\n", tview.Escape(reason))
	} else {
		runs := fmt.Sprintf("these %d runs", len(v.preview.Runs))
		if len(v.preview.Runs) == 1 {
			runs = "this run"
		}
		fmt.Fprintf(&b, " [::b]Enter[::-] creates %s, [::b]e[::-] edits, [::b]Esc[::-] cancels\n", runs)
	}
	if v.preview != nil {
		if v.preview.DAGPaused {
			b.WriteString(" [yellow]The DAG is paused: they wait until it is unpaused.[-]\n")
		}
		b.WriteString("\n")
		for _, r := range v.preview.Runs {
			fmt.Fprintf(&b, "  %s\n", tview.Escape(r.Label()))
		}
	}
	v.SetText(b.String())
	v.ScrollToBeginning()
}

// ReprocessBehaviors lists the choices in the order they are offered.
var ReprocessBehaviors = []string{models.ReprocessNone, models.ReprocessFailed, models.ReprocessCompleted}

// ReprocessLabel says which dates a reprocess behaviour covers.
func ReprocessLabel(behavior string) string {
	switch behavior {
	case models.ReprocessNone:
		return "missing dates only"
	case models.ReprocessFailed:
		return "missing and failed dates"
	case models.ReprocessCompleted:
		return "all dates, successful ones again"
	}
	return behavior
}
