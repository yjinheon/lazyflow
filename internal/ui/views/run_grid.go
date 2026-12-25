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

// GridRuns is how many recent runs the grid shows.
const GridRuns = 20

const (
	gridMaxLabel = 34
	// gridMaxWaiting caps the runs that have not started, so that a large
	// backfill does not push the history out.
	gridMaxWaiting = 5
	gridFirstRun   = 2 // columns before the first run: task, failure count
)

// GridData is one DAG's recent history.
type GridData struct {
	DagId     string
	Runs      []models.DAGRun                  // oldest first
	Instances map[string][]models.TaskInstance // by run id; no entry until loaded
	Defs      []models.Task
	Partial   bool // some instances were not loaded
}

// LatestRuns picks the runs of dagId the grid shows: the most recent GridRuns,
// oldest first, then those next in line to start. lists may overlap and come in
// any order; the first copy of a run wins.
func LatestRuns(dagId string, lists ...[]models.DAGRun) []models.DAGRun {
	seen := map[string]bool{}
	var started, waiting []models.DAGRun
	for _, r := range slices.Concat(lists...) {
		if r.DagId != dagId || seen[r.RunId] {
			continue
		}
		seen[r.RunId] = true
		if r.StartDate.IsZero() {
			waiting = append(waiting, r)
		} else {
			started = append(started, r)
		}
	}
	slices.SortStableFunc(started, func(a, b models.DAGRun) int { return a.StartDate.Compare(b.StartDate) })
	slices.SortStableFunc(waiting, func(a, b models.DAGRun) int { return a.RunAfter.Compare(b.RunAfter) })
	out := append(started, waiting[:min(len(waiting), gridMaxWaiting)]...)
	return out[max(len(out)-GridRuns, 0):]
}

// RunGridView shows tasks by recent runs, one colored cell each, so a task that
// keeps failing reads as a horizontal line.
type RunGridView struct {
	*tview.Flex
	detail *tview.TextView
	table  *tview.Table

	data       GridData
	tasks      []string // per table row, below the header
	onSelected func(runId, taskId string)
}

func NewRunGridView() *RunGridView {
	th := theme.ActiveTheme()
	v := &RunGridView{
		Flex:   tview.NewFlex().SetDirection(tview.FlexRow),
		detail: tview.NewTextView().SetDynamicColors(true).SetWrap(false),
		table:  tview.NewTable().SetFixed(1, gridFirstRun),
	}
	v.SetBorder(true).SetTitle(" Grid ")
	v.table.SetSelectedStyle(tcell.StyleDefault.
		Background(th.TableSelected).Foreground(th.PrimaryText).Attributes(tcell.AttrBold))
	v.table.SetSelectionChangedFunc(func(row, column int) {
		if len(v.tasks) == 0 {
			return
		}
		// A mouse click can land on the header or a label, which hold no run.
		r := min(max(row, 1), len(v.tasks))
		c := min(max(column, gridFirstRun), gridFirstRun+len(v.data.Runs)-1)
		if r != row || c != column {
			v.table.Select(r, c)
			return
		}
		v.renderDetail(r, c)
	})
	v.table.SetSelectedFunc(func(row, column int) {
		if run, task, ok := v.at(row, column); ok && v.onSelected != nil {
			v.onSelected(run.RunId, task)
		}
	})
	v.table.SetInputCapture(v.keepInGrid)
	v.AddItem(v.detail, 3, 0, false).AddItem(v.table, 0, 1, true)
	v.SetMessage("Select a DAG to see its recent runs")
	return v
}

// keepInGrid stops the cursor at the edges. tview would wrap it to another row,
// or from the top row to the oldest run.
func (v *RunGridView) keepInGrid(event *tcell.EventKey) *tcell.EventKey {
	if len(v.tasks) == 0 {
		return event
	}
	row, column := v.table.GetSelection()
	key, r := event.Key(), event.Rune()
	is := func(k tcell.Key, alias rune) bool { return key == k || key == tcell.KeyRune && r == alias }
	switch {
	case is(tcell.KeyUp, 'k') && row <= 1,
		is(tcell.KeyLeft, 'h') && column <= gridFirstRun,
		is(tcell.KeyRight, 'l') && column >= gridFirstRun+len(v.data.Runs)-1:
		return nil
	case key == tcell.KeyPgUp || key == tcell.KeyCtrlB:
		_, _, _, height := v.table.GetInnerRect()
		v.table.Select(max(row-max(height-1, 1), 1), column)
		return nil
	}
	return event
}

// SetOnSelected registers a callback for Enter on a cell.
func (v *RunGridView) SetOnSelected(fn func(runId, taskId string)) { v.onSelected = fn }

// InstancesOf returns the task instances the grid holds for a run.
func (v *RunGridView) InstancesOf(runId string) []models.TaskInstance { return v.data.Instances[runId] }

// Selected returns the run and task under the cursor.
func (v *RunGridView) Selected() (run models.DAGRun, taskId string, ok bool) {
	return v.at(v.table.GetSelection())
}

// at maps a table cell to its run and task.
func (v *RunGridView) at(row, column int) (run models.DAGRun, task string, ok bool) {
	i := column - gridFirstRun
	if row < 1 || row > len(v.tasks) || i < 0 || i >= len(v.data.Runs) {
		return run, "", false
	}
	return v.data.Runs[i], v.tasks[row-1], true
}

// SetMessage replaces the grid with a hint.
func (v *RunGridView) SetMessage(msg string) {
	v.data, v.tasks = GridData{}, nil
	v.SetTitle(" Grid ")
	v.detail.SetText("")
	v.table.Clear()
	v.table.SetSelectable(false, false) // see DagListView.setup: header-only loop
	setEmptyHint(v.table, msg)
}

// Update redraws the grid. The cursor stays on its run and task; a DAG shown for
// the first time starts on the newest run.
func (v *RunGridView) Update(data GridData) {
	row, column := v.table.GetSelection()
	run, task, kept := v.at(row, column)
	kept = kept && data.DagId == v.data.DagId

	var all []models.TaskInstance
	for _, r := range slices.Backward(data.Runs) {
		all = append(all, data.Instances[r.RunId]...)
	}
	tasks := orderTasks(data.Defs, all)
	if len(tasks) == 0 {
		v.SetMessage("No task runs for " + data.DagId + " yet")
		return
	}
	v.data, v.tasks = data, tasks
	v.SetTitle(fmt.Sprintf(" Grid - %s, last %d runs ", tview.Escape(data.DagId), len(data.Runs)))

	th := theme.ActiveTheme()
	v.table.Clear()
	v.table.SetSelectable(true, true)
	header := func(col int, text string, color tcell.Color) {
		v.table.SetCell(0, col, tview.NewTableCell(text).SetTextColor(color).SetSelectable(false))
	}
	header(0, "Task", th.TableHeaderText)
	header(1, "Failed", th.TableHeaderText)

	now := time.Now()
	var longest time.Duration
	for _, r := range data.Runs {
		longest = max(longest, runLength(r, now))
	}
	states := make([]map[string]string, len(data.Runs))
	cursorRow, cursorCol := 1, gridFirstRun+len(data.Runs)-1
	for i, r := range data.Runs {
		states[i] = StateByTask(data.Instances[r.RunId])
		_, color := th.StatusStyle(r.State)
		header(gridFirstRun+i, levelGlyph(runLength(r, now), longest), color)
		if kept && r.RunId == run.RunId {
			cursorCol = gridFirstRun + i
		}
	}
	for i, id := range tasks {
		if kept && id == task {
			cursorRow = i + 1
		}
		failed := 0
		for col := range data.Runs {
			state, ran := states[col][id]
			sym, color := gridCell(state, ran)
			if _, loaded := data.Instances[data.Runs[col].RunId]; !loaded {
				sym = "?"
			}
			if state == "failed" {
				failed++
			}
			v.table.SetCell(i+1, gridFirstRun+col, tview.NewTableCell(sym).SetTextColor(color))
		}
		count := tview.NewTableCell("").SetSelectable(false)
		if failed > 0 {
			count.SetText(fmt.Sprintf("%d/%d", failed, len(data.Runs))).SetTextColor(th.StatusFailed)
		}
		v.table.SetCell(i+1, 0, tview.NewTableCell(tview.Escape(truncate(id, gridMaxLabel))).
			SetTextColor(th.PrimaryText).SetSelectable(false))
		v.table.SetCell(i+1, 1, count)
	}
	v.table.Select(cursorRow, cursorCol)
}

// renderDetail describes the cell under the cursor.
func (v *RunGridView) renderDetail(row, column int) {
	run, task, ok := v.at(row, column)
	if !ok {
		return
	}
	now := time.Now()
	th := theme.ActiveTheme()
	colored := func(state string) string {
		_, color := th.StatusStyle(state)
		return fmt.Sprintf("[%s]%s[-]", theme.MarkupHex(color), stateLabel(state))
	}
	start := "not started"
	if !run.StartDate.IsZero() {
		start = run.StartDate.Format("01-02 15:04") + "  " + formatDuration(runLength(run, now))
	}
	taskLine := "[gray]did not run[-]"
	if _, loaded := v.data.Instances[run.RunId]; !loaded {
		taskLine = "[gray]not loaded yet[-]"
	}
	var members []models.TaskInstance
	for _, ti := range v.data.Instances[run.RunId] {
		if ti.TaskId == task {
			members = append(members, ti)
		}
	}
	if ti, ok := models.PickInstance(members, task); ok {
		taskLine = fmt.Sprintf("%s  %s  [gray]try[-] %d", colored(ti.State), formatDuration(effectiveDuration(ti, now)), ti.TryNumber)
		if len(members) > 1 {
			taskLine = fmt.Sprintf("%s  %s", colored(AggregateState(members)), stateCounts(members))
		}
	}
	legend := "[gray]Newest run on the right. Top row: run duration.  Enter opens the task's log  g list[-]"
	if v.data.Partial {
		legend = "[yellow]Many task instances: some are not loaded yet.[-]  " + legend
	}
	v.detail.SetText(fmt.Sprintf(" [yellow]Run:[-]  %s  %s  %s\n [yellow]Task:[-] %s  %s\n %s",
		tview.Escape(run.RunId), colored(run.State), start, tview.Escape(task), taskLine, legend))
}

// gridCell uses shape as well as color, so failures stand out without color.
func gridCell(state string, ran bool) (string, tcell.Color) {
	th := theme.ActiveTheme()
	if !ran {
		return "·", th.MutedText
	}
	sym, color := th.StatusStyle(state)
	switch state {
	case "success":
		sym = "■"
	case "failed":
		sym = "✗"
	case "upstream_failed":
		sym = "▲"
	}
	return sym, color
}

func runLength(r models.DAGRun, now time.Time) time.Duration {
	start, end, ok := runSpan(r, now)
	if !ok {
		return 0
	}
	return end.Sub(start)
}

// levelGlyph draws d relative to longest as a one-cell column.
func levelGlyph(d, longest time.Duration) string {
	levels := []rune("▁▂▃▄▅▆▇█")
	if longest <= 0 {
		return string(levels[0])
	}
	i := int(float64(d) / float64(longest) * float64(len(levels)-1))
	return string(levels[min(max(i, 0), len(levels)-1)])
}
