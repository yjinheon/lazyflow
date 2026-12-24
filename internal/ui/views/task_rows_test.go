package views

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/gdamore/tcell/v2"
	"github.com/yjinheon/lazyflow/pkg/airflow/models"
)

var keyEnter = tcell.NewEventKey(tcell.KeyEnter, 0, tcell.ModNone)

var rowsT0 = time.Date(2026, 8, 1, 9, 0, 0, 0, time.UTC)

// inst builds an instance queued at q and running from s to e (seconds).
func inst(id string, mapIndex int, state string, q, s, e int) models.TaskInstance {
	at := func(sec int) *time.Time { t := rowsT0.Add(time.Duration(sec) * time.Second); return &t }
	return models.TaskInstance{TaskId: id, MapIndex: mapIndex, State: state, TryNumber: 1, QueuedDttm: at(q), StartDate: at(s), EndDate: at(e)}
}

func rowLabels(rows []taskRow) []string {
	out := make([]string, len(rows))
	for i, r := range rows {
		out[i] = r.label
	}
	return out
}

func linked(tasks ...models.Task) []models.Task {
	models.LinkUpstream(tasks)
	return tasks
}

func TestBuildTaskRows_dependencyOrderAndMapping(t *testing.T) {
	rows := buildTaskRows(taskRowInput{
		defs: linked(
			models.Task{TaskId: "a_merge"},
			models.Task{TaskId: "collect", DownstreamTaskIds: []string{"a_merge"}},
			models.Task{TaskId: "z_start", DownstreamTaskIds: []string{"collect"}},
		),
		instances: []models.TaskInstance{
			inst("a_merge", -1, "upstream_failed", 0, 0, 0),
			inst("collect", 0, "success", 10, 12, 40),
			inst("collect", 1, "failed", 10, 20, 30),
			inst("z_start", -1, "success", 0, 5, 10),
			inst("removed_task", -1, "success", 0, 1, 2),
		},
		now: rowsT0,
	})
	if got, want := rowLabels(rows), []string{"z_start", "collect ×2", "a_merge", "removed_task"}; !slices.Equal(got, want) {
		t.Fatalf("rows=%q, want %q", got, want)
	}
	if c := rows[1]; c.state != "failed" || c.duration != 28*time.Second || c.wait != 10*time.Second {
		t.Errorf("mapped row state=%s duration=%s wait=%s", c.state, c.duration, c.wait)
	}
}

func TestBuildTaskRows_taskGroup(t *testing.T) {
	in := taskRowInput{
		defs: linked(
			models.Task{TaskId: "start", DownstreamTaskIds: []string{"etl.extract"}},
			models.Task{TaskId: "etl.extract", DownstreamTaskIds: []string{"etl.load"}},
			models.Task{TaskId: "etl.load", DownstreamTaskIds: []string{"v1.done"}},
			models.Task{TaskId: "v1.done"}, // a dot in a plain task_id
		),
		instances: []models.TaskInstance{
			inst("start", -1, "success", 0, 0, 5),
			inst("etl.extract", -1, "success", 5, 10, 20),
			inst("etl.load", -1, "failed", 20, 25, 40),
			inst("v1.done", -1, "upstream_failed", 0, 0, 0),
		},
		now: rowsT0,
	}
	rows := buildTaskRows(in)
	if got, want := rowLabels(rows), []string{"start", "+ etl (2)", "v1.done"}; !slices.Equal(got, want) {
		t.Fatalf("folded=%q, want %q", got, want)
	}
	if g := rows[1]; g.state != "failed" || g.duration != 30*time.Second || g.taskId != "" {
		t.Errorf("group row=%+v, want failed over 30s of wall time", g)
	}

	in.expanded = map[string]bool{"etl": true}
	if got, want := rowLabels(buildTaskRows(in)), []string{"start", "- etl (2)", "  extract", "  load", "v1.done"}; !slices.Equal(got, want) {
		t.Fatalf("expanded=%q, want %q", got, want)
	}
}

func TestBuildTaskRows_criticalPathOnlyWhenItSaysSomething(t *testing.T) {
	in := taskRowInput{
		instances: []models.TaskInstance{inst("a", -1, "success", 0, 0, 1), inst("b", -1, "success", 0, 0, 1)},
		critical:  map[string]bool{"a": true, "b": true},
	}
	if rows := buildTaskRows(in); rows[0].critical || rows[1].critical {
		t.Error("a linear DAG marks every task critical")
	}
	in.critical = map[string]bool{"a": true}
	if rows := buildTaskRows(in); !rows[0].critical || rows[1].critical {
		t.Error("critical task not marked")
	}
}

func TestEffectiveDuration_states(t *testing.T) {
	now := rowsT0.Add(10 * time.Minute)
	running := inst("t", -1, "running", 0, 60, 0)
	running.EndDate = nil
	for _, tt := range []struct {
		ti   models.TaskInstance
		want time.Duration
	}{
		{inst("t", -1, "success", 0, 0, 300), 5 * time.Minute},
		{running, 9 * time.Minute},
		{inst("t", -1, "queued", 0, 0, 0), 0},
		{models.TaskInstance{State: "skipped"}, 0},
	} {
		if got := effectiveDuration(tt.ti, now); got != tt.want {
			t.Errorf("%s: got=%v want=%v", tt.ti.State, got, tt.want)
		}
	}
}

func TestDurationBar(t *testing.T) {
	for _, tt := range []struct {
		d    time.Duration
		want string
	}{
		{0, ""}, {time.Millisecond, "▏"}, {50 * time.Second, "██"}, {100 * time.Second, "████"},
	} {
		if got := durationBar(tt.d, 100*time.Second, 4); got != tt.want {
			t.Errorf("%s: got %q want %q", tt.d, got, tt.want)
		}
	}
}

func TestRatioText(t *testing.T) {
	row := func(state string, d, avg time.Duration) taskRow {
		return taskRow{state: state, duration: d, average: avg}
	}
	for _, tt := range []struct {
		row  taskRow
		want string
		slow bool
	}{
		{row("success", 60*time.Second, 60*time.Second), "1.0x", false},
		{row("success", 126*time.Second, 60*time.Second), "2.1x ▲", true},
		{row("success", 60*time.Second, 0), "-", false},
		{row("running", 20*time.Second, 60*time.Second), "-", false},
		{row("running", 150*time.Second, 60*time.Second), "2.5x ▲", true},
	} {
		if got, slow := ratioText(tt.row); got != tt.want || slow != tt.slow {
			t.Errorf("%+v: got %q/%v want %q/%v", tt.row, got, slow, tt.want, tt.slow)
		}
	}
}

// Enter on a TaskGroup opens it in place and leaves the cursor on it.
func TestExecutionViewTogglesGroup(t *testing.T) {
	v := NewExecutionView()
	selected := ""
	v.SetOnTaskSelected(func(id string) { selected = id })
	v.UpdateRun(RunData{Run: models.DAGRun{RunId: "r"}, Instances: []models.TaskInstance{
		inst("etl.a", -1, "success", 0, 0, 10), inst("etl.b", -1, "success", 0, 10, 40),
	}})
	screen := strings.Join(drawText(t, v, 160, 30), "\n")
	if !strings.Contains(screen, "+ etl (2)") {
		t.Fatalf("group row missing:\n%s", screen)
	}
	enter := func() { v.taskList.InputHandler()(keyEnter, nil) }
	enter()
	if row, _ := v.taskList.GetSelection(); len(v.rows) != 3 || row != 1 || selected != "" {
		t.Fatalf("after Enter rows=%d cursor=%d selected=%q", len(v.rows), row, selected)
	}
	v.taskList.Select(3, 0)
	enter()
	if selected != "etl.b" {
		t.Errorf("Enter on a member selected %q", selected)
	}
}
