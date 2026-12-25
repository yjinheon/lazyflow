package views

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/gdamore/tcell/v2"
	"github.com/rivo/tview"
	"github.com/yjinheon/lazyflow/internal/ui/theme"
	"github.com/yjinheon/lazyflow/pkg/airflow/models"
)

// AssetTrace is how a run is linked to others through assets. The two halves come
// from separate requests, so either can fail alone.
type AssetTrace struct {
	TriggeredBy []models.AssetEvent
	ByErr       error
	Produced    []models.AssetEvent
	ProducedErr error
	More        int // produced events that were not read
}

// AssetTraceView lists the runs before and after a run, linked by assets.
type AssetTraceView struct {
	*tview.Table
	onOpen  func(dagId, runId string)
	targets map[int]models.RunOfAsset // by table row
}

// NewAssetTraceView calls onOpen on Enter with the run of the selected row.
func NewAssetTraceView(dagId, runId string, onOpen func(dagId, runId string)) *AssetTraceView {
	v := &AssetTraceView{Table: tview.NewTable(), onOpen: onOpen}
	v.SetBorder(true).SetTitle(" Assets of " + tview.Escape(dagId+"  "+runId) + " ").
		SetBorderColor(theme.ActiveTheme().BorderFocused)
	v.SetSelectedStyle(tcell.StyleDefault.
		Background(theme.ActiveTheme().TableSelected).Foreground(theme.ActiveTheme().PrimaryText).Attributes(tcell.AttrBold))
	v.SetSelectedFunc(func(row, _ int) {
		if run, ok := v.targets[row]; ok {
			v.onOpen(run.DagId, run.RunId)
		}
	})
	v.note(0, "Loading...")
	return v
}

// Update shows the answer of Airflow.
func (v *AssetTraceView) Update(t AssetTrace) {
	by, produced := assetSources(t.TriggeredBy), assetTargets(t.Produced)
	widths := make([]int, 4)
	for _, l := range slices.Concat(by, produced) {
		for i, text := range l.columns() {
			widths[i] = max(widths[i], tview.TaggedStringWidth(tview.Escape(text)))
		}
	}

	v.Clear()
	v.targets = map[int]models.RunOfAsset{}
	v.heading("Triggered by")
	switch {
	case t.ByErr != nil:
		v.note(v.GetRowCount(), t.ByErr.Error())
	case len(by) == 0:
		v.note(v.GetRowCount(), "No asset triggered this run.")
	}
	v.links(by, widths)
	v.note(v.GetRowCount(), "")
	v.heading("Updated by this run")
	switch {
	case t.ProducedErr != nil:
		v.note(v.GetRowCount(), t.ProducedErr.Error())
	case len(produced) == 0:
		v.note(v.GetRowCount(), "This run has not updated any asset.")
	}
	v.links(produced, widths)
	if t.More > 0 {
		v.note(v.GetRowCount(), fmt.Sprintf("and %d more updates", t.More))
	}

	// A selectable table without a selectable row hangs tview.
	v.SetSelectable(len(v.targets) > 0, false)
	if len(v.targets) > 0 {
		v.Select(slices.Min(slices.Collect(maps.Keys(v.targets))), 0)
	}
	v.ScrollToBeginning()
}

// Size is what the dialog needs to show everything. The title may be cut short, as
// it only repeats the run the user was on.
func (v *AssetTraceView) Size() (width, height int) {
	for row := range v.GetRowCount() {
		width = max(width, tview.TaggedStringWidth(v.GetCell(row, 0).Text))
	}
	return max(width+4, 72), v.GetRowCount() + 2 // the border, and a gap on the right
}

// assetLink ties an asset event to a run, or to none.
type assetLink struct {
	event models.AssetEvent
	run   models.RunOfAsset
	about string
}

func (l assetLink) columns() []string {
	return []string{truncate(l.event.Label(), 36), l.run.DagId, l.about, l.event.Timestamp.Format("01-02 15:04:05")}
}

func assetSources(events []models.AssetEvent) (links []assetLink) {
	for _, e := range events {
		if e.SourceDagId == "" || e.SourceRunId == "" {
			links = append(links, assetLink{event: e, about: "reported from outside"})
			continue
		}
		links = append(links, assetLink{e, models.RunOfAsset{DagId: e.SourceDagId, RunId: e.SourceRunId}, "task " + e.SourceTaskId})
	}
	return links
}

func assetTargets(events []models.AssetEvent) (links []assetLink) {
	for _, e := range events {
		if len(e.Runs) == 0 {
			links = append(links, assetLink{event: e, about: "has not triggered a run"})
		}
		for _, run := range e.Runs {
			links = append(links, assetLink{e, run, run.State})
		}
	}
	return links
}

func (v *AssetTraceView) heading(text string) {
	v.SetCell(v.GetRowCount(), 0, tview.NewTableCell(text).
		SetTextColor(theme.ActiveTheme().TableHeaderText).SetAttributes(tcell.AttrBold).SetSelectable(false))
}

func (v *AssetTraceView) note(row int, text string) {
	v.SetCell(row, 0, tview.NewTableCell("  "+tview.Escape(text)).
		SetTextColor(theme.ActiveTheme().MutedText).SetSelectable(false))
}

// links adds a row for each link. The columns are laid out here rather than by the
// table, whose first column would be as wide as the longest note.
func (v *AssetTraceView) links(links []assetLink, widths []int) {
	th := theme.ActiveTheme()
	for _, l := range links {
		row, color, marked := v.GetRowCount(), th.MutedText, l.run.RunId != ""
		if marked {
			v.targets[row], color = l.run, th.PrimaryText
		}
		var b strings.Builder
		for i, text := range l.columns() {
			pad := strings.Repeat(" ", widths[i]-tview.TaggedStringWidth(tview.Escape(text)))
			text = tview.Escape(text)
			if i == 2 && l.run.State != "" {
				_, c := th.StatusStyle(l.run.State)
				text = "[" + theme.MarkupHex(c) + "]" + text + "[-]"
			}
			b.WriteString("  " + text + pad)
		}
		b.WriteString("  " + tview.Escape(truncate(l.run.RunId, 40))) // up to the time
		v.SetCell(row, 0, tview.NewTableCell(b.String()).SetTextColor(color).SetSelectable(marked))
	}
}
