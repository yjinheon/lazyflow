package views

import (
	"fmt"
	"time"

	"github.com/gdamore/tcell/v2"
	"github.com/rivo/tview"
	"github.com/yjinheon/lazyflow/internal/ui/theme"
	"github.com/yjinheon/lazyflow/pkg/airflow/models"
)

type RunsView struct {
	*tview.Table
	allRuns     []models.DAGRun // unfiltered, as received from the poller
	runs        []models.DAGRun // currently displayed (after filter)
	stateFilter string          // "" = all
	since       time.Time       // window cutoff for success/failed (zero = none)
	activeRunId string          // committed via Enter; distinct from the cursor row
	onSelected  func(runId string)
}

func NewRunsView() *RunsView {
	v := &RunsView{
		Table: tview.NewTable(),
	}
	v.setup()
	return v
}

func (v *RunsView) setup() {
	v.SetBorder(true).SetTitle(v.titleText())
	// Selectable is enabled only when Update populates data rows. With a
	// header-only table (all cells NotSelectable), tview's draw-time clamp
	// pushes selectedRow out of bounds, and the next Down arrow enters an
	// infinite loop in Table.InputHandler down→backwards (table.go:1428).
	v.SetSelectable(false, false)
	v.SetFixed(1, 0)
	v.SetSelectedStyle(tcell.StyleDefault.
		Background(theme.ActiveTheme().TableSelected).
		Foreground(theme.ActiveTheme().PrimaryText).
		Attributes(tcell.AttrBold))
	v.SetFocusFunc(func() { v.SetBorderColor(theme.ActiveTheme().BorderFocused) })
	v.SetBlurFunc(func() { v.SetBorderColor(theme.ActiveTheme().BorderColor) })

	headers := []string{"Run ID", "State", "Start", "End", "Duration", "Type"}
	for i, h := range headers {
		cell := tview.NewTableCell(h).
			SetTextColor(theme.ActiveTheme().TableHeaderText).
			SetSelectable(false).
			SetAlign(tview.AlignLeft)
		if i == 0 {
			cell.SetExpansion(1)
		}
		v.SetCell(0, i, cell)
	}

	v.SetSelectedFunc(func(row, column int) {
		if row > 0 && row <= len(v.runs) {
			v.setActiveRun(v.runs[row-1].RunId)
			if v.onSelected != nil {
				v.onSelected(v.runs[row-1].RunId)
			}
		}
	})
}

func (v *RunsView) titleText() string {
	if v.stateFilter == "" {
		return " DAG Runs "
	}
	return fmt.Sprintf(" DAG Runs <%s> ", v.stateFilter)
}

func (v *RunsView) emptyHint() string {
	if v.stateFilter != "" {
		return "No runs in this state."
	}
	return "No runs for this DAG — press t to trigger one, or b to backfill."
}

// Selected returns the run under the cursor.
func (v *RunsView) Selected() (run models.DAGRun, ok bool) {
	row, _ := v.GetSelection()
	if row < 1 || row > len(v.runs) {
		return run, false
	}
	return v.runs[row-1], true
}

func (v *RunsView) SetOnSelected(handler func(runId string)) {
	v.onSelected = handler
}

// SetStateFilter narrows the displayed runs to a single state. The window
// (since) applies to success/failed only — running is current by definition —
// matching metrics.CountWindowStates so the DagInfo counts equal the row count.
func (v *RunsView) SetStateFilter(state string, since time.Time) {
	v.stateFilter = state
	v.since = since
	v.applyFilter()
	v.render()
}

// ClearFilter removes any active state filter.
func (v *RunsView) ClearFilter() {
	v.stateFilter = ""
	v.since = time.Time{}
	v.applyFilter()
	v.render()
}

func (v *RunsView) Update(runs []models.DAGRun) {
	v.allRuns = runs
	v.applyFilter()
	v.render()
}

func (v *RunsView) applyFilter() {
	if v.stateFilter == "" {
		v.runs = v.allRuns
		return
	}
	var out []models.DAGRun
	for _, r := range v.allRuns {
		if r.State != v.stateFilter {
			continue
		}
		if v.stateFilter != "running" && !v.since.IsZero() && runRecency(r).Before(v.since) {
			continue
		}
		out = append(out, r)
	}
	v.runs = out
}

func runRecency(r models.DAGRun) time.Time {
	if !r.RunAfter.IsZero() {
		return r.RunAfter
	}
	return r.LogicalDate
}

// setActiveRun re-marks the committed row in place; see DagListView.setActiveDag.
func (v *RunsView) setActiveRun(runId string) {
	if v.activeRunId == runId {
		return
	}
	v.activeRunId = runId
	for i, r := range v.runs {
		cell := v.GetCell(i+1, 0)
		if cell == nil {
			continue
		}
		active := r.RunId == runId
		cell.SetText(rowLabel(r.RunId, active)).SetTextColor(rowLabelColor(active))
	}
}

func (v *RunsView) render() {
	v.Clear()
	v.setup()
	if len(v.runs) == 0 {
		// keep table non-selectable while empty (see setup comment)
		setEmptyHint(v.Table, v.emptyHint())
		return
	}
	v.SetSelectable(true, false)

	t := theme.ActiveTheme()
	for i, run := range v.runs {
		row := i + 1
		bg := t.PrimaryBg
		if row%2 == 0 {
			bg = t.TableRowAlt
		}

		active := run.RunId == v.activeRunId
		v.SetCell(row, 0, tview.NewTableCell(rowLabel(run.RunId, active)).
			SetTextColor(rowLabelColor(active)).SetExpansion(1).SetBackgroundColor(bg))

		symbol, color := t.StatusStyle(run.State)
		v.SetCell(row, 1, tview.NewTableCell(fmt.Sprintf("%s %s", symbol, run.State)).
			SetTextColor(color).SetBackgroundColor(bg))

		startStr := ""
		if !run.StartDate.IsZero() {
			startStr = run.StartDate.Format("01-02 15:04:05")
		}
		v.SetCell(row, 2, tview.NewTableCell(startStr).
			SetTextColor(t.PrimaryText).SetBackgroundColor(bg))

		endStr := ""
		if !run.EndDate.IsZero() {
			endStr = run.EndDate.Format("01-02 15:04:05")
		}
		v.SetCell(row, 3, tview.NewTableCell(endStr).
			SetTextColor(t.PrimaryText).SetBackgroundColor(bg))

		v.SetCell(row, 4, tview.NewTableCell(formatDuration(run.Duration())).
			SetTextColor(t.PrimaryText).SetBackgroundColor(bg))

		v.SetCell(row, 5, tview.NewTableCell(run.RunType).
			SetTextColor(t.PrimaryText).SetBackgroundColor(bg))
	}
}

func (v *RunsView) Root() *tview.Table {
	return v.Table
}
