package views

import (
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/gdamore/tcell/v2"
	"github.com/rivo/tview"
	"github.com/yjinheon/lazyflow/internal/ui/theme"
	"github.com/yjinheon/lazyflow/pkg/airflow/models"
)

// GanttSpan is the longest window the gantt offers, and so how much run history
// it needs.
const GanttSpan = 7 * 24 * time.Hour

var ganttWindows = []time.Duration{6 * time.Hour, 24 * time.Hour, GanttSpan}

const ganttMaxLabel = 34

// RunGanttView is the full-screen gantt: one row per DAG, one bar per run.
// Rows are rebuilt on Draw, so updates while it is hidden cost nothing.
type RunGanttView struct {
	*tview.Flex
	header *tview.TextView
	table  *tview.Table

	runs       []models.DAGRun
	truncated  bool
	windowIdx  int
	rows       []string // dag_id per table row, below the axis row
	dirty      bool
	width      int
	onSelected func(dagId string)
}

func NewRunGanttView() *RunGanttView {
	th := theme.ActiveTheme()
	v := &RunGanttView{
		Flex:      tview.NewFlex().SetDirection(tview.FlexRow),
		header:    tview.NewTextView().SetDynamicColors(true),
		table:     tview.NewTable().SetFixed(1, 0),
		windowIdx: 1,
		dirty:     true,
	}
	v.SetBorder(true).SetTitle(" DAG run gantt ").SetBorderColor(th.BorderFocused)
	v.table.SetSelectedStyle(tcell.StyleDefault.
		Background(th.TableSelected).Foreground(th.PrimaryText).Attributes(tcell.AttrBold))
	v.table.SetSelectedFunc(func(row, _ int) {
		if row > 0 && row <= len(v.rows) && v.onSelected != nil {
			v.onSelected(v.rows[row-1])
		}
	})
	// A click on a bar selects that column, which is not selectable, and tview
	// would then skip a row on the next arrow key.
	v.table.SetSelectionChangedFunc(func(row, column int) {
		if column != 0 {
			v.table.Select(row, 0)
		}
	})
	v.AddItem(v.header, 2, 0, false).AddItem(v.table, 0, 1, true)
	return v
}

func (v *RunGanttView) SetOnSelected(fn func(dagId string)) { v.onSelected = fn }
func (v *RunGanttView) Root() tview.Primitive               { return v }

// Update replaces the runs. truncated marks them as an incomplete window.
func (v *RunGanttView) Update(runs []models.DAGRun, truncated bool) {
	v.runs, v.truncated = runs, truncated
	v.dirty = true
}

// CycleWindow moves to a shorter (-1) or longer (+1) time window, stopping at
// either end.
func (v *RunGanttView) CycleWindow(delta int) {
	v.windowIdx = min(max(v.windowIdx+delta, 0), len(ganttWindows)-1)
	v.dirty = true
}

func (v *RunGanttView) Draw(screen tcell.Screen) {
	if _, _, w, _ := v.GetInnerRect(); w != v.width || v.dirty {
		v.width, v.dirty = w, false
		v.render(time.Now())
	}
	v.Flex.Draw(screen)
}

func (v *RunGanttView) render(now time.Time) {
	th := theme.ActiveTheme()
	from := now.Add(-ganttWindows[v.windowIdx])
	v.renderHeader()

	byDag := map[string][]models.DAGRun{}
	for _, r := range v.runs {
		if start, end, ok := runSpan(r, now); ok && !end.Before(from) && !start.After(now) {
			byDag[r.DagId] = append(byDag[r.DagId], r)
		}
	}
	selected := ""
	if row, _ := v.table.GetSelection(); row > 0 && row <= len(v.rows) {
		selected = v.rows[row-1]
	}
	v.rows = v.rows[:0]
	for id := range byDag {
		v.rows = append(v.rows, id)
	}
	sort.Strings(v.rows)

	v.table.Clear()
	if len(v.rows) == 0 {
		v.table.SetSelectable(false, false) // see DagListView.setup: header-only loop
		setEmptyHint(v.table, "No DAG runs started in this window. Press ] for a longer one.")
		return
	}
	v.table.SetSelectable(true, false)

	labelW, countW := len("DAG"), len("Runs")
	counts := make([]string, len(v.rows))
	for i, id := range v.rows {
		labelW = max(labelW, len([]rune(id)))
		counts[i] = runCounts(byDag[id])
		countW = max(countW, displayLen(counts[i]))
	}
	labelW = min(labelW, ganttMaxLabel)
	barW := v.width - labelW - countW - 2 // two column separators

	for col, text := range []string{"DAG", "Runs", renderTimeAxis(from, now, barW)} {
		v.table.SetCell(0, col, tview.NewTableCell(text).
			SetTextColor(th.TableHeaderText).SetSelectable(false))
	}
	cursor := 1
	for i, id := range v.rows {
		if id == selected {
			cursor = i + 1
		}
		v.table.SetCell(i+1, 0, tview.NewTableCell(truncate(id, labelW)).SetTextColor(th.PrimaryText))
		// Not selectable: the cursor's highlight would repaint the state colors.
		v.table.SetCell(i+1, 1, tview.NewTableCell(counts[i]).SetTextColor(th.SecondaryText).SetSelectable(false))
		v.table.SetCell(i+1, 2, tview.NewTableCell(EmitRLE(renderRunCells(byDag[id], from, now, barW))).SetSelectable(false))
	}
	v.table.Select(cursor, 0)
}

func (v *RunGanttView) renderHeader() {
	labels := make([]string, len(ganttWindows))
	for i, w := range ganttWindows {
		labels[i] = "[gray]" + monitorWindowLabel(w) + "[-]"
		if i == v.windowIdx {
			labels[i] = "[blue::b]" + monitorWindowLabel(w) + "[-::-]"
		}
	}
	text := fmt.Sprintf(" window: %s    [green]█[-] success  [red]█[-] failed  [blue]█[-] running    [gray]%s window  Enter runs  Esc close[-]",
		strings.Join(labels, "  "), tview.Escape("[ ]"))
	if v.truncated {
		text += fmt.Sprintf("\n [yellow]Showing the latest %d runs only; older ones are missing.[-]", len(v.runs))
	}
	v.header.SetText(text)
}

// runCounts summarises a row, e.g. "12 ✗2".
func runCounts(runs []models.DAGRun) string {
	failed := 0
	for _, r := range runs {
		if r.State == "failed" {
			failed++
		}
	}
	if failed == 0 {
		return fmt.Sprint(len(runs))
	}
	return fmt.Sprintf("%d [red]✗%d[-]", len(runs), failed)
}
