package views

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/gdamore/tcell/v2"
	"github.com/rivo/tview"
	"github.com/yjinheon/lazyflow/internal/ui/theme"
	"github.com/yjinheon/lazyflow/pkg/airflow/models"
)

// runSummary holds aggregate counts for a run's task instances.
type runSummary struct {
	Total, Done, Failed, Queued, Running int
}

// summarize counts task instances by coarse state. Done means success-like
// terminal states that do not need more work.
func summarize(tis []models.TaskInstance) runSummary {
	var s runSummary
	s.Total = len(tis)
	for _, ti := range tis {
		switch ti.State {
		case "success", "skipped", "removed":
			s.Done++
		case "failed", "upstream_failed":
			s.Failed++
		case "queued", "scheduled":
			s.Queued++
		case "running":
			s.Running++
		}
	}
	return s
}

// RunData is everything the run dashboard renders.
type RunData struct {
	Run       models.DAGRun
	Instances []models.TaskInstance
	Defs      []models.Task
	Critical  map[string]bool          // task ids on the critical path
	Averages  map[string]time.Duration // usual duration per task id
	Total     int                      // instances the run has; more than len(Instances) when not all were loaded
}

// ExecutionView is the live dashboard of one DAG run.
type ExecutionView struct {
	*tview.Flex

	summary  *tview.TextView
	taskList *tview.Table
	detail   *tview.TextView
	logs     *tview.TextView
	miniDAG  *tview.TextView

	data      RunData
	rows      []taskRow
	expanded  map[string]bool // TaskGroup id → members shown
	onTaskSel func(taskId string)
}

func NewExecutionView() *ExecutionView {
	v := &ExecutionView{
		Flex:     tview.NewFlex(),
		summary:  tview.NewTextView(),
		taskList: tview.NewTable(),
		detail:   tview.NewTextView(),
		logs:     tview.NewTextView(),
		miniDAG:  tview.NewTextView(),
		expanded: map[string]bool{},
	}
	v.setup()
	return v
}

func (v *ExecutionView) setup() {
	th := theme.ActiveTheme()

	v.summary.SetDynamicColors(true)
	v.summary.SetBorder(true).SetTitle(" Run ")

	v.taskList.SetBorder(true).SetTitle(" Tasks ")
	v.taskList.SetSelectable(true, false)
	v.taskList.SetFixed(1, 0)
	v.taskList.SetSelectedStyle(tcell.StyleDefault.
		Background(th.TableSelected).Foreground(th.PrimaryText).Attributes(tcell.AttrBold))

	v.detail.SetDynamicColors(true)
	v.detail.SetBorder(true).SetTitle(" Task Detail ")

	v.logs.SetDynamicColors(true).SetScrollable(true)
	v.logs.SetBorder(true).SetTitle(" Logs ")

	v.miniDAG.SetDynamicColors(true).SetWrap(false)
	v.miniDAG.SetBorder(true).SetTitle(" DAG ")

	left := tview.NewFlex().SetDirection(tview.FlexRow).
		AddItem(v.taskList, 0, 3, true).
		AddItem(v.miniDAG, 0, 2, false)

	right := tview.NewFlex().SetDirection(tview.FlexRow).
		AddItem(v.detail, detailHeight, 0, false).
		AddItem(v.logs, 0, 1, false)

	body := tview.NewFlex().SetDirection(tview.FlexColumn).
		AddItem(left, 0, 1, true).
		AddItem(right, 0, 1, false)

	v.SetDirection(tview.FlexRow).
		AddItem(v.summary, 3, 0, false).
		AddItem(body, 0, 1, true)

	v.taskList.SetSelectedFunc(func(row, _ int) {
		if row < 1 || row > len(v.rows) {
			return
		}
		if r := v.rows[row-1]; r.group != "" {
			v.expanded[r.group] = !v.expanded[r.group]
			v.renderTaskList()
		} else if v.onTaskSel != nil {
			v.onTaskSel(r.taskId)
		}
	})
	v.taskList.SetSelectionChangedFunc(func(row, _ int) {
		if row > 0 && row <= len(v.rows) {
			v.renderDetail(v.rows[row-1])
		}
	})
}

func (v *ExecutionView) SetOnTaskSelected(fn func(taskId string)) { v.onTaskSel = fn }
func (v *ExecutionView) Root() tview.Primitive                    { return v.Flex }
func (v *ExecutionView) TaskList() *tview.Table                   { return v.taskList }

// Selected returns the task instances behind the row under the cursor: several
// for a mapped task or a TaskGroup.
func (v *ExecutionView) Selected() []models.TaskInstance {
	row, _ := v.taskList.GetSelection()
	if row < 1 || row > len(v.rows) {
		return nil
	}
	return v.rows[row-1].members
}

// FocusTask puts the cursor on taskId, opening its TaskGroup if it is folded.
func (v *ExecutionView) FocusTask(taskId string) {
	at := func() int {
		return slices.IndexFunc(v.rows, func(r taskRow) bool { return r.taskId == taskId })
	}
	if group, _, ok := strings.Cut(taskId, "."); ok && at() < 0 {
		v.expanded[group] = true
		v.renderTaskList()
	}
	if i := at(); i >= 0 {
		v.taskList.Select(i+1, 0)
	}
}

// UpdateRun renders data. Within one run the cursor and expanded groups survive
// poll-driven refreshes; another run starts afresh.
func (v *ExecutionView) UpdateRun(data RunData) {
	if data.Run.RunId != v.data.Run.RunId || data.Run.DagId != v.data.Run.DagId {
		clear(v.expanded)
		v.rows = nil
	}
	v.data = data
	v.renderTaskList()
	v.renderSummary()
	v.renderMiniDAG()
}

func (v *ExecutionView) renderSummary() {
	run, tis := v.data.Run, v.data.Instances
	th := theme.ActiveTheme()
	sym, color := th.StatusStyle(run.State)
	s := summarize(tis)
	start := ""
	if !run.StartDate.IsZero() {
		start = run.StartDate.Format("01-02 15:04:05")
	}
	critical := ""
	if slices.ContainsFunc(v.rows, func(r taskRow) bool { return r.critical }) {
		critical = fmt.Sprintf("  -  [%s]critical path[-]", theme.GanttMarkupColor("critical"))
	}
	partial := ""
	if v.data.Total > len(tis) {
		partial = fmt.Sprintf("  -  [yellow]only %d of %d task instances loaded[-]", len(tis), v.data.Total)
	}
	v.summary.SetText(fmt.Sprintf(
		" [%s]%s %s[-]  -  %s  -  [green]%d/%d done[-] - [red]%d failed[-] - [gray]%d queued[-]%s  -  [gray]Enter load logs / 3 full logs[-]%s",
		theme.MarkupHex(color), sym, run.RunId, start, s.Done, s.Total, s.Failed, s.Queued, partial, critical))
}

const (
	taskLabelWidth = 26
	taskBarWidth   = 12
	detailHeight   = 8 // six lines and the border
)

func (v *ExecutionView) renderTaskList() {
	th := theme.ActiveTheme()
	selected := ""
	if row, _ := v.taskList.GetSelection(); row > 0 && row <= len(v.rows) {
		selected = v.rows[row-1].key()
	}
	v.rows = buildTaskRows(taskRowInput{
		defs: v.data.Defs, instances: v.data.Instances,
		averages: v.data.Averages, critical: v.data.Critical,
		expanded: v.expanded, now: time.Now(),
	})

	v.taskList.Clear()
	for i, h := range []string{"Task", "State", "Time", "", "vs avg", "Wait", "Try"} {
		v.taskList.SetCell(0, i, tview.NewTableCell(h).SetTextColor(th.TableHeaderText).SetSelectable(false))
	}
	if len(v.rows) == 0 {
		v.taskList.SetSelectable(false, false) // see DagListView.setup: header-only loop
		v.detail.SetText("[gray]No task instances loaded.")
		return
	}
	v.taskList.SetSelectable(true, false)

	var longest time.Duration
	for _, r := range v.rows {
		longest = max(longest, r.duration)
	}
	cursor := 1
	for i, r := range v.rows {
		row := i + 1
		if r.key() == selected {
			cursor = row
		}
		sym, color := th.StatusStyle(r.state)
		labelColor := th.PrimaryText
		if r.critical {
			labelColor = th.CriticalPath
		}
		ratio, slow := ratioText(r)
		ratioColor := th.SecondaryText
		if slow {
			ratioColor = th.StatusPaused
		}
		for col, c := range []struct {
			text  string
			color tcell.Color
		}{
			{truncate(r.label, taskLabelWidth), labelColor},
			{sym + " " + stateLabel(r.state), color},
			{formatDuration(r.duration), th.PrimaryText},
			{fmt.Sprintf("%-*s", taskBarWidth, durationBar(r.duration, longest, taskBarWidth)), color},
			{ratio, ratioColor},
			{formatDuration(r.wait), th.SecondaryText},
			{fmt.Sprint(r.try), th.SecondaryText},
		} {
			v.taskList.SetCell(row, col, tview.NewTableCell(tview.Escape(c.text)).SetTextColor(c.color))
		}
	}
	v.taskList.Select(cursor, 0)
	v.renderDetail(v.rows[cursor-1])
}

func (v *ExecutionView) renderDetail(r taskRow) {
	if r.group != "" {
		v.detail.SetText(fmt.Sprintf(
			"[yellow]Group:[-] %s\n[yellow]Instances:[-] %s\n[yellow]Duration:[-] %s from first start to last end\n[gray]Enter shows or hides the group's tasks.[-]",
			tview.Escape(r.group), stateCounts(r.members), formatDuration(r.duration)))
		return
	}

	ti, _ := models.PickInstance(r.members, r.taskId)
	name := tview.Escape(r.taskId)
	if len(r.members) > 1 {
		name += fmt.Sprintf("  [gray]map index %d shown; all: %s[-]", ti.MapIndex, stateCounts(r.members))
	}
	stamp := func(t *time.Time) string {
		if t == nil || t.IsZero() {
			return "-"
		}
		return t.Format("01-02 15:04:05")
	}
	average := "-"
	if r.average > 0 {
		average = formatDuration(r.average)
	}
	v.detail.SetText(fmt.Sprintf(
		"[yellow]Task:[-] %s\n[yellow]State:[-] %s   [yellow]Try:[-] %d\n[yellow]Duration:[-] %s   [yellow]Average:[-] %s\n[yellow]Start:[-] %s   [yellow]End:[-] %s\n[yellow]Operator:[-] %s   [yellow]Host:[-] %s\n[yellow]Pool:[-] %s   [yellow]Queue:[-] %s",
		name, stateLabel(ti.State), ti.TryNumber,
		formatDuration(effectiveDuration(ti, time.Now())), average,
		stamp(ti.StartDate), stamp(ti.EndDate), ti.Operator, ti.Hostname, ti.Pool, ti.Queue))
}

// stateLabel names a state; Airflow reports null before a task is scheduled.
func stateLabel(state string) string {
	if state == "" {
		return "pending"
	}
	return state
}

// stateCounts summarises instances by state, most urgent first.
func stateCounts(tis []models.TaskInstance) string {
	counts := map[string]int{}
	for _, ti := range tis {
		counts[ti.State]++
	}
	var parts []string
	for _, state := range stateUrgency {
		if n := counts[state]; n > 0 {
			parts = append(parts, fmt.Sprintf("%d %s", n, stateLabel(state)))
		}
	}
	return strings.Join(parts, ", ")
}

func (v *ExecutionView) renderMiniDAG() {
	_, _, w, _ := v.miniDAG.GetInnerRect()
	if w <= 0 {
		w = 30
	}
	stateByTask := StateByTask(v.data.Instances)
	v.miniDAG.SetText(renderGraph(v.data.Defs, func(id string) NodeState {
		return NodeStateFromTI(stateByTask[id])
	}, w))
}

func (v *ExecutionView) SetLogs(text string) {
	v.logs.SetText(tview.Escape(text))
	v.logs.ScrollToEnd()
}

// SetHighlightedLogs takes pre-rendered markup from HighlightLogs.
func (v *ExecutionView) SetHighlightedLogs(markup string) {
	v.logs.SetText(markup)
	v.logs.ScrollToEnd()
}

func (v *ExecutionView) SetLogMessage(msg string) {
	v.logs.SetText("[gray]" + tview.Escape(msg))
}

// SetLogTitle names the log on screen; empty restores the plain title.
func (v *ExecutionView) SetLogTitle(text string) {
	if text != "" {
		text = "- " + tview.Escape(text) + " "
	}
	v.logs.SetTitle(" Logs " + text)
}

func (v *ExecutionView) SetLogError(msg string) {
	v.logs.SetText("[red]" + tview.Escape(msg))
}
