package views

import (
	"github.com/rivo/tview"
	"github.com/yjinheon/lazyflow/internal/ui/theme"
)

type HelpView struct {
	*tview.Table
}

func NewHelpView() *HelpView {
	v := &HelpView{
		Table: tview.NewTable(),
	}
	v.SetBorder(true).SetTitle(" Keymap ")
	v.SetSelectable(false, false).SetFixed(1, 0)
	v.render()
	return v
}

func (v *HelpView) render() {
	v.SetCell(0, 0, tview.NewTableCell("Key").
		SetTextColor(theme.ActiveTheme().TableHeaderText).
		SetSelectable(false).
		SetExpansion(1))
	v.SetCell(0, 1, tview.NewTableCell("Action").
		SetTextColor(theme.ActiveTheme().TableHeaderText).
		SetSelectable(false).
		SetExpansion(4))

	row := 1
	row = v.addSection(row, "Navigation")
	row = v.addBinding(row, "j / k  ·  ↑ / ↓", "Move up / down")
	row = v.addBinding(row, "h / l  ·  ← / →", "Scroll columns left / right")
	row = v.addBinding(row, "g / G", "Jump to top / bottom")
	row = v.addBinding(row, "PgUp / PgDn", "Page up / down")
	row = v.addBinding(row, "Enter", "Select / drill down (DAG → runs → tasks → logs); show or hide a TaskGroup")
	row = v.addBinding(row, "Esc", "Back up one level (logs → tasks → runs), else focus DAG list")

	row = v.addSection(row+1, "Tabs")
	row = v.addBinding(row, "1-7", "Pipeline tabs: runs, tasks, logs, code, lineage, monitor, backfills")
	row = v.addBinding(row, "8 / 9 / 0", "Global tabs: connections, variables, config")
	row = v.addBinding(row, "< / >  ·  Shift+← / →", "Previous / next tab")
	row = v.addBinding(row, "B", "Backfills")
	row = v.addBinding(row, "g", "Tasks: grid of the last 20 runs  ·  Monitor: all DAGs, failures, selected DAG  ·  Lineage: graph")
	row = v.addBinding(row, "T", "DAG run gantt, full screen: [ / ] window, Enter opens the DAG's runs, Esc closes")
	row = v.addBinding(row, "?", "Open this keymap page")

	row = v.addSection(row+1, "DAG Actions")
	row = v.addBinding(row, "t", "Trigger selected DAG run")
	row = v.addBinding(row, "p", "Pause / unpause selected DAG")
	row = v.addBinding(row, "b", "Backfill selected DAG")

	row = v.addSection(row+1, "Task Actions")
	row = v.addBinding(row, "x", "Rerun the run or task under the cursor; lists what will run and asks first")
	row = v.addBinding(row, "w", "Why the task under the cursor is not running (Tasks)")
	row = v.addBinding(row, "u", "Runs that triggered the one under the cursor through an asset, and those it triggered")
	row = v.addBinding(row, "Y", "Copy the address of the task, run or DAG in Airflow's own UI")
	row = v.addBinding(row, "E", "DAG files Airflow could not load, with their tracebacks")
	row = v.addBinding(row, "y", "Copy what the tab shows: the log at its level, code, connections, variables, config")
	row = v.addBinding(row, "[ / ]", "Log of an older / newer try (Tasks, Logs)")
	row = v.addBinding(row, "e", "Show only log lines from INFO, WARN or ERROR up, or all again (Tasks, Logs)")

	row = v.addSection(row+1, "Modal Actions")
	row = v.addBinding(row, "Esc", "Close without running")
	row = v.addBinding(row, "Enter", "Submit when focused outside a JSON text area")
	row = v.addBinding(row, "Ctrl+J / Ctrl+M", "Submit from anywhere in the form")
	row = v.addBinding(row, "y / e", "In a backfill preview: create the listed runs / back to the form")

	row = v.addSection(row+1, "Backfill Actions")
	row = v.addBinding(row, "p / u", "Pause / unpause selected backfill")
	row = v.addBinding(row, "c", "Cancel selected backfill")
	row = v.addBinding(row, "g", "Calendar of the DAG's runs: v selects a range, b backfills it, [ / ] turn pages")

	row = v.addSection(row+1, "Monitor Tab")
	row = v.addBinding(row, "[ / ]", "Previous / next time window")
	row = v.addBinding(row, "r", "Refresh dashboard")

	row = v.addSection(row+1, "DAG Filters")
	row = v.addBinding(row, "← / → on KPI bar", "All / active / paused / run-state filters")
	row = v.addBinding(row, "a", "Active DAGs")
	row = v.addBinding(row, "A", "All DAGs")
	row = v.addBinding(row, "f", "Failed DAGs")

	row = v.addSection(row+1, "Focus")
	row = v.addBinding(row, "Tab / Shift+Tab", "Cycle panels: DAG list → filters → info → cluster → tab")
	row = v.addBinding(row, "d", "DAG list")
	row = v.addBinding(row, "i", "DAG info")
	row = v.addBinding(row, "o", "Cluster panel (press again to toggle pool compact/table)")

	row = v.addSection(row+1, "General")
	row = v.addBinding(row, "F5", "Refresh")
	row = v.addBinding(row, "/", "Search")
	_ = v.addBinding(row, "Ctrl+C", "Quit")
}

func (v *HelpView) addSection(row int, title string) int {
	cell := tview.NewTableCell(title).
		SetTextColor(theme.ActiveTheme().SectionHeader).
		SetSelectable(false).
		SetExpansion(1)
	v.SetCell(row, 0, cell)
	v.SetCell(row, 1, tview.NewTableCell("").SetSelectable(false))
	return row + 1
}

func (v *HelpView) addBinding(row int, key, action string) int {
	v.SetCell(row, 0, tview.NewTableCell(key).
		SetTextColor(theme.ActiveTheme().PrimaryText).
		SetSelectable(false).
		SetExpansion(1))
	v.SetCell(row, 1, tview.NewTableCell(action).
		SetTextColor(theme.ActiveTheme().SecondaryText).
		SetSelectable(false).
		SetExpansion(4))
	return row + 1
}

func (v *HelpView) Root() *tview.Table {
	return v.Table
}
