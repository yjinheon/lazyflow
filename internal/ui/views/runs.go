package views

import (
	"fmt"
	"slices"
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
	missing     string          // run the cursor was on when it left the list; see applyFilter
	loading     bool            // no answer yet for the DAG on screen
	failure     string          // why loading failed
	onSelected  func(runId string)
}

func NewRunsView() *RunsView {
	v := &RunsView{
		Table: tview.NewTable(),
	}
	v.setup()
	v.SetSelectionChangedFunc(func(int, int) { v.settleCursor() }) // incl. mouse clicks
	v.SetInputCapture(func(event *tcell.EventKey) *tcell.EventKey {
		if v.missing != "" {
			v.settleCursor()
			if event.Key() == tcell.KeyEnter {
				return nil // show where the cursor is before opening anything
			}
		}
		return event
	})
	return v
}

// settleCursor accepts the line the cursor is on as the user's choice.
func (v *RunsView) settleCursor() {
	v.missing = ""
	v.styleCursor()
}

// showCursor settles the cursor and scrolls to it. The user changed the list, so the
// first run it lands on is no surprise.
func (v *RunsView) showCursor() {
	v.settleCursor()
	v.Select(v.GetSelection())
}

func (v *RunsView) styleCursor() {
	th := theme.ActiveTheme()
	style := tcell.StyleDefault.Background(th.TableSelected).Foreground(th.PrimaryText).Attributes(tcell.AttrBold)
	if v.missing != "" {
		style = tcell.StyleDefault.Background(th.PrimaryBg).Foreground(th.PrimaryText)
	}
	v.SetSelectedStyle(style)
}

func (v *RunsView) setup() {
	v.SetBorder(true).SetTitle(v.titleText())
	// Selectable is enabled only when Update populates data rows. With a
	// header-only table (all cells NotSelectable), tview's draw-time clamp
	// pushes selectedRow out of bounds, and the next Down arrow enters an
	// infinite loop in Table.InputHandler down→backwards (table.go:1428).
	v.SetSelectable(false, false)
	v.SetFixed(1, 0)
	v.styleCursor()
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
	if v.failure != "" {
		return "Runs unavailable: " + tview.Escape(v.failure)
	}
	if v.loading {
		return "Loading runs..."
	}
	if v.stateFilter != "" {
		return "No runs in this state."
	}
	return "No runs for this DAG — press t to trigger one, or b to backfill."
}

// Selected returns the run under the cursor. There is none while that run is
// missing from the list.
func (v *RunsView) Selected() (run models.DAGRun, ok bool) {
	row, _ := v.GetSelection()
	if row < 1 || row > len(v.runs) || v.missing != "" {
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
	v.showCursor()
	v.render()
}

// ClearFilter removes any active state filter.
func (v *RunsView) ClearFilter() {
	v.stateFilter = ""
	v.since = time.Time{}
	v.applyFilter()
	v.showCursor()
	v.render()
}

// SetLoading empties the view for another DAG, so that nothing can act on the
// previous one's runs, which may share their run ids with the new DAG's.
func (v *RunsView) SetLoading() {
	v.allRuns, v.activeRunId, v.loading, v.failure = nil, "", true, ""
	v.ClearFilter()
}

// SetLoadError says why there are no runs to show. Runs already shown stay.
func (v *RunsView) SetLoadError(msg string) {
	if !v.loading {
		return
	}
	v.failure = msg
	v.render()
}

func (v *RunsView) Update(runs []models.DAGRun) {
	v.allRuns, v.loading, v.failure = runs, false, ""
	v.applyFilter()
	v.render()
}

// applyFilter picks the runs to show and keeps the cursor on its run. A run can
// leave the list by itself: a rerun one has no start date until it starts, which
// may sort it past the end. The cursor then points at nothing, rather than at a
// neighbour, until the run is back or the user presses a key.
func (v *RunsView) applyFilter() {
	want := v.missing
	if run, ok := v.Selected(); ok {
		want = run.RunId
	}
	v.filterRuns()

	before, col := v.GetSelection()
	row := min(max(before, 1), max(len(v.runs), 1))
	found := slices.IndexFunc(v.runs, func(r models.DAGRun) bool { return r.RunId == want })
	if found >= 0 {
		row = found + 1
	}
	if row != before { // Select also scrolls to the row, away from what is being read
		v.Select(row, col)
	}
	v.missing = ""
	if found < 0 && len(v.runs) > 0 {
		v.missing = want
	}
}

func (v *RunsView) filterRuns() {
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
	showRows(v.Table)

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
