package views

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/yjinheon/lazyflow/pkg/airflow/models"
)

// taskRow is one line of the run dashboard's task list: a task, or a TaskGroup
// standing in for its members.
type taskRow struct {
	label    string
	taskId   string // empty for a group
	group    string // group id, empty for a task
	state    string
	duration time.Duration
	average  time.Duration // zero when unknown
	wait     time.Duration
	try      int
	critical bool
	members  []models.TaskInstance // mapped instances, or a group's instances
}

// key identifies a row across refreshes.
func (r taskRow) key() string {
	if r.group != "" {
		return "group:" + r.group
	}
	return "task:" + r.taskId
}

// taskRowInput is everything the task list is derived from.
type taskRowInput struct {
	defs      []models.Task
	instances []models.TaskInstance
	averages  map[string]time.Duration
	critical  map[string]bool
	expanded  map[string]bool // TaskGroup id → show members
	now       time.Time
}

// orderTasks lists every task that has an instance, in dependency order. Tasks no
// longer in the DAG follow in arrival order.
func orderTasks(defs []models.Task, tis []models.TaskInstance) []string {
	pending := map[string]bool{}
	var order []string
	for _, ti := range tis {
		pending[ti.TaskId] = true
	}
	take := func(id string) {
		if pending[id] {
			delete(pending, id)
			order = append(order, id)
		}
	}
	for _, level := range topoLevels(defs) {
		for _, id := range level {
			take(id)
		}
	}
	for _, ti := range tis {
		take(ti.TaskId)
	}
	return order
}

// buildTaskRows lists tasks in dependency order, folding mapped instances into
// one row and TaskGroup members into their group's row unless it is expanded.
func buildTaskRows(in taskRowInput) []taskRow {
	byTask := map[string][]models.TaskInstance{}
	for _, ti := range in.instances {
		byTask[ti.TaskId] = append(byTask[ti.TaskId], ti)
	}
	ids := orderTasks(in.defs, in.instances)
	groups := map[string][]string{}
	for _, id := range ids {
		if g, _, ok := strings.Cut(id, "."); ok {
			groups[g] = append(groups[g], id)
		}
	}

	// Marking every task of a linear DAG as critical would say nothing.
	markCritical := slices.ContainsFunc(ids, func(id string) bool { return !in.critical[id] })
	task := func(id, label string) taskRow {
		members := byTask[id]
		if len(members) > 1 {
			label += fmt.Sprintf(" ×%d", len(members))
		}
		row := taskRow{
			label: label, taskId: id, members: members,
			state:    AggregateState(members),
			average:  in.averages[id],
			critical: markCritical && in.critical[id],
		}
		for _, ti := range members {
			row.duration = max(row.duration, effectiveDuration(ti, in.now))
			row.wait = max(row.wait, queueWait(ti, in.now))
			row.try = max(row.try, ti.TryNumber)
		}
		return row
	}

	var rows []taskRow
	for _, id := range ids {
		g, short, _ := strings.Cut(id, ".")
		members := groups[g]
		// A dot is legal in a plain task_id, so one lone match is not a group.
		if len(members) < 2 || !strings.Contains(id, ".") {
			rows = append(rows, task(id, id))
			continue
		}
		if id != members[0] {
			continue // drawn with its group
		}
		row := taskRow{group: g, label: fmt.Sprintf("+ %s (%d)", g, len(members))}
		if in.expanded[g] {
			row.label = fmt.Sprintf("- %s (%d)", g, len(members))
		}
		for _, m := range members {
			row.members = append(row.members, byTask[m]...)
		}
		row.state = AggregateState(row.members)
		row.duration = wallTime(row.members, in.now)
		for _, ti := range row.members {
			row.wait = max(row.wait, queueWait(ti, in.now))
			row.try = max(row.try, ti.TryNumber)
		}
		rows = append(rows, row)
		if in.expanded[g] {
			rows = append(rows, task(id, "  "+short))
			for _, m := range members[1:] {
				rows = append(rows, task(m, "  "+strings.TrimPrefix(m, g+".")))
			}
		}
	}
	return rows
}

// stateUrgency ranks states for a row that stands for several instances: the
// first one present is the row's state.
var stateUrgency = []string{
	"failed", "upstream_failed", "running", "restarting", "up_for_retry",
	"up_for_reschedule", "deferred", "queued", "scheduled", "", "success", "removed", "skipped",
}

// AggregateState returns the most urgent state among tis.
func AggregateState(tis []models.TaskInstance) string {
	for _, s := range stateUrgency {
		if slices.ContainsFunc(tis, func(ti models.TaskInstance) bool { return ti.State == s }) {
			return s
		}
	}
	return ""
}

// StateByTask maps each task id to its state; a mapped task reports its most
// urgent instance.
func StateByTask(tis []models.TaskInstance) map[string]string {
	byTask := map[string][]models.TaskInstance{}
	for _, ti := range tis {
		byTask[ti.TaskId] = append(byTask[ti.TaskId], ti)
	}
	out := make(map[string]string, len(byTask))
	for id, instances := range byTask {
		out[id] = AggregateState(instances)
	}
	return out
}

// effectiveDuration returns how long an instance ran, up to now if unfinished.
func effectiveDuration(ti models.TaskInstance, now time.Time) time.Duration {
	if ti.StartDate == nil {
		return 0
	}
	switch ti.State {
	case "success", "failed", "upstream_failed":
		if ti.EndDate == nil {
			return 0
		}
		return ti.EndDate.Sub(*ti.StartDate)
	case "running":
		return now.Sub(*ti.StartDate)
	default:
		return 0
	}
}

// queueWait returns the time between queueing and start, up to now while queued.
func queueWait(ti models.TaskInstance, now time.Time) time.Duration {
	if ti.QueuedDttm == nil {
		return 0
	}
	if ti.StartDate != nil && !ti.StartDate.Before(*ti.QueuedDttm) {
		return ti.StartDate.Sub(*ti.QueuedDttm)
	}
	if ti.State == "queued" {
		return now.Sub(*ti.QueuedDttm)
	}
	return 0
}

// wallTime spans the first start to the last end of tis.
func wallTime(tis []models.TaskInstance, now time.Time) time.Duration {
	var first, last time.Time
	for _, ti := range tis {
		d := effectiveDuration(ti, now)
		if d <= 0 {
			continue
		}
		if first.IsZero() || ti.StartDate.Before(first) {
			first = *ti.StartDate
		}
		if end := ti.StartDate.Add(d); end.After(last) {
			last = end
		}
	}
	return last.Sub(first)
}

// durationBar draws d relative to longest in eighths of a cell. Anything above
// zero shows at least a sliver.
func durationBar(d, longest time.Duration, width int) string {
	if d <= 0 || longest <= 0 || width <= 0 {
		return ""
	}
	eighths := max(int(float64(d)/float64(longest)*float64(width*8)+0.5), 1)
	eighths = min(eighths, width*8)
	bar := strings.Repeat("█", eighths/8)
	if rest := eighths % 8; rest > 0 {
		bar += string([]rune(" ▏▎▍▌▋▊▉")[rest])
	}
	return bar
}

// slowFactor is how many times its average a task must take to be flagged.
const slowFactor = 2.0

// ratioText compares a duration with the task's average, e.g. "2.1x ▲". A
// running task is only compared once it has overrun, since until then the
// number would just be its progress.
func ratioText(r taskRow) (text string, slow bool) {
	if r.average <= 0 || r.duration <= 0 {
		return "-", false
	}
	ratio := float64(r.duration) / float64(r.average)
	if r.state == "running" && ratio < 1 {
		return "-", false
	}
	if ratio >= slowFactor {
		return fmt.Sprintf("%.1fx ▲", ratio), true
	}
	return fmt.Sprintf("%.1fx", ratio), false
}
