package views

import (
	"fmt"
	"strings"
	"time"

	"github.com/gdamore/tcell/v2"
	"github.com/rivo/tview"
	"github.com/yjinheon/lazyflow/internal/metrics"
	"github.com/yjinheon/lazyflow/internal/ui/theme"
	"github.com/yjinheon/lazyflow/pkg/airflow/models"
)

var fleetWindows = []time.Duration{24 * time.Hour, GanttSpan} // no longer than the runs we hold

// FleetView lists every unpaused DAG, least healthy first. Like the gantt it is
// rebuilt on Draw, so updates while it is hidden cost nothing.
type FleetView struct {
	*tview.Flex
	header *tview.TextView
	table  *tview.Table

	dags       []models.DAG
	runs       []models.DAGRun
	truncated  bool
	loaded     bool // the first run history has arrived
	windowIdx  int
	rows       []metrics.FleetRow
	dirty      bool
	onSelected func(dagId string)
}

func NewFleetView() *FleetView {
	th := theme.ActiveTheme()
	v := &FleetView{
		Flex:      tview.NewFlex().SetDirection(tview.FlexRow),
		header:    tview.NewTextView().SetDynamicColors(true),
		table:     tview.NewTable().SetFixed(1, 0),
		windowIdx: len(fleetWindows) - 1,
		dirty:     true,
	}
	v.SetBorder(true).SetTitle(" Fleet ")
	v.table.SetSelectedStyle(tcell.StyleDefault.
		Background(th.TableSelected).Foreground(th.PrimaryText).Attributes(tcell.AttrBold))
	v.table.SetSelectedFunc(func(row, _ int) {
		if row > 0 && row <= len(v.rows) && v.onSelected != nil {
			v.onSelected(v.rows[row-1].DagId)
		}
	})
	keepFirstColumn(v.table)
	v.AddItem(v.header, 2, 0, false).AddItem(v.table, 0, 1, true)
	return v
}

func (v *FleetView) SetOnSelected(fn func(dagId string)) { v.onSelected = fn }

// Selected returns the DAG under the cursor, or "".
func (v *FleetView) Selected() string {
	if row, _ := v.table.GetSelection(); row > 0 && row <= len(v.rows) {
		return v.rows[row-1].DagId
	}
	return ""
}

// UpdateDAGs replaces the DAGs to list.
func (v *FleetView) UpdateDAGs(dags []models.DAG) {
	v.dags, v.dirty = dags, true
}

// UpdateRuns replaces the runs. truncated marks them as an incomplete window.
func (v *FleetView) UpdateRuns(runs []models.DAGRun, truncated bool) {
	v.runs, v.truncated, v.loaded, v.dirty = runs, truncated, true, true
}

// CycleWindow moves to a shorter (-1) or longer (+1) window, stopping at either
// end.
func (v *FleetView) CycleWindow(delta int) {
	v.windowIdx = min(max(v.windowIdx+delta, 0), len(fleetWindows)-1)
	v.dirty = true
}

func (v *FleetView) Draw(screen tcell.Screen) {
	if v.dirty {
		v.dirty = false
		v.render(time.Now())
	}
	v.Flex.Draw(screen)
}

func (v *FleetView) render(now time.Time) {
	selected := v.Selected()
	v.table.Clear()
	if !v.loaded || len(v.dags) == 0 {
		v.rows = nil
		v.header.SetText("")
		v.table.SetSelectable(false, false) // see DagListView.setup: header-only loop
		setEmptyHint(v.table, "Loading DAGs and their runs...")
		return
	}
	v.rows = metrics.Fleet(v.dags, v.runs, now.Add(-fleetWindows[v.windowIdx]), now)
	v.renderHeader()
	if len(v.rows) == 0 {
		v.table.SetSelectable(false, false)
		setEmptyHint(v.table, "Every DAG is paused.")
		return
	}
	v.table.SetSelectable(true, false)

	th := theme.ActiveTheme()
	for col, h := range []string{"DAG", "Schedule", "Runs", "Failed", "Success", "Avg time", "Slow", "Last run"} {
		cell := tview.NewTableCell(h).SetTextColor(th.TableHeaderText).SetSelectable(false)
		if col >= 2 && col <= 6 {
			cell.SetAlign(tview.AlignRight)
		}
		v.table.SetCell(0, col, cell)
	}
	cursor := 1
	for i, r := range v.rows {
		if r.DagId == selected {
			cursor = i + 1
		}
		count := func(n int, color tcell.Color) *tview.TableCell {
			if n == 0 {
				return tview.NewTableCell("-").SetTextColor(th.MutedText)
			}
			return tview.NewTableCell(fmt.Sprint(n)).SetTextColor(color)
		}
		rate, rateColor := "-", th.MutedText
		if share, ok := r.SuccessRate(); ok {
			rate, rateColor = fmt.Sprintf("%d%%", metrics.SuccessPercent(r.Success, r.Failed)), rateTone(share)
		}
		last, lastColor := lastRunText(r, now)
		for col, cell := range []*tview.TableCell{
			tview.NewTableCell(tview.Escape(truncate(r.DagId, ganttMaxLabel))).SetTextColor(th.PrimaryText),
			tview.NewTableCell(tview.Escape(truncate(r.Schedule, 24))).SetTextColor(th.SecondaryText),
			count(r.Runs, th.PrimaryText),
			count(r.Failed, th.StatusFailed),
			tview.NewTableCell(rate).SetTextColor(rateColor),
			tview.NewTableCell(observedDuration(r.Average)).SetTextColor(th.PrimaryText),
			count(r.Slow, th.StatusPaused),
			tview.NewTableCell(last).SetTextColor(lastColor),
		} {
			if col >= 2 && col <= 6 {
				cell.SetAlign(tview.AlignRight)
			}
			v.table.SetCell(i+1, col, cell)
		}
	}
	v.table.Select(cursor, 0)
}

func (v *FleetView) renderHeader() {
	var success, failed, running, slowNow int
	for _, r := range v.rows {
		success += r.Success
		failed += r.Failed
		running += r.Running
		if r.Last.State == "running" && r.LastRatio > 0 {
			slowNow++
		}
	}
	rate := "-"
	if success+failed > 0 {
		rate = fmt.Sprintf("%d%%", metrics.SuccessPercent(success, failed))
	}
	slow := "[gray]0[-]"
	if slowNow > 0 {
		slow = fmt.Sprintf("[yellow]%d ▲[-]", slowNow)
	}
	labels := make([]string, len(fleetWindows))
	for i, w := range fleetWindows {
		labels[i] = "[gray]" + monitorWindowLabel(w) + "[-]"
		if i == v.windowIdx {
			labels[i] = "[blue::b]" + monitorWindowLabel(w) + "[-::-]"
		}
	}
	paused := ""
	if n := len(v.dags) - len(v.rows); n > 0 {
		paused = fmt.Sprintf(" [gray](+%d paused)[-]", n)
	}
	text := fmt.Sprintf(" window: %s   %d DAGs%s   success %s   [blue]running %d[-], slow %s",
		strings.Join(labels, "  "), len(v.rows), paused, rate, running, slow)
	if v.truncated {
		text += "\n [yellow]Too many runs to load: the oldest ones are not counted.[-]"
	}
	v.header.SetText(text)
}

func rateTone(share float64) tcell.Color {
	th := theme.ActiveTheme()
	switch {
	case share < 0.5:
		return th.StatusFailed
	case share < 1:
		return th.StatusPaused
	}
	return th.StatusSuccess
}

// lastRunText describes a DAG's latest run, with how far it overran if slow.
func lastRunText(r metrics.FleetRow, now time.Time) (string, tcell.Color) {
	th := theme.ActiveTheme()
	if r.Last.RunId == "" {
		return "-", th.MutedText
	}
	sym, color := th.StatusStyle(r.Last.State)
	text := fmt.Sprintf("%s %s %s ago", sym, stateLabel(r.Last.State), formatDuration(now.Sub(r.Last.StartDate)))
	if r.Last.State == "running" {
		text = fmt.Sprintf("%s running %s", sym, formatDuration(now.Sub(r.Last.StartDate)))
	}
	if r.LastRatio > 0 {
		text += fmt.Sprintf("  [yellow]%.1fx avg ▲[-]", r.LastRatio)
	}
	return text, color
}
