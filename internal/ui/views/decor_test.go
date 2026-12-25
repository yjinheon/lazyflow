package views

import (
	"fmt"
	"testing"

	"github.com/gdamore/tcell/v2"
	"github.com/rivo/tview"
	"github.com/yjinheon/lazyflow/pkg/airflow/models"
)

// A long list must open at its top, after a hint or a list that fit on the screen,
// and a poll must not move it.
func TestTablesKeepTheirScrollPosition(t *testing.T) {
	runs, dags, conns, vars, config, tasks := NewRunsView(), NewDagListView(), NewConnectionsView(), NewVariablesView(), NewConfigView(), NewTasksView()
	fill := func(n int, add func(id string)) {
		for i := range n {
			add(fmt.Sprintf("id%02d", i))
		}
	}
	for name, c := range map[string]struct {
		table  *tview.Table
		update func(n int)
	}{
		"runs": {runs.Table, func(n int) {
			var l []models.DAGRun
			fill(n, func(id string) { l = append(l, models.DAGRun{RunId: id}) })
			runs.Update(l)
		}},
		"dags": {dags.Table, func(n int) {
			var l []models.DAG
			fill(n, func(id string) { l = append(l, models.DAG{DagId: id}) })
			dags.Update(l)
		}},
		"connections": {conns.Table, func(n int) {
			var l []models.Connection
			fill(n, func(id string) { l = append(l, models.Connection{ConnId: id}) })
			conns.Update(l)
		}},
		"variables": {vars.Table, func(n int) {
			var l []models.Variable
			fill(n, func(id string) { l = append(l, models.Variable{Key: id}) })
			vars.Update(l)
		}},
		"config": {config.Table, func(n int) {
			var l []models.AirflowConfigOpt
			fill(n, func(id string) { l = append(l, models.AirflowConfigOpt{Key: id}) })
			config.Update(&models.AirflowConfigResponse{Sections: []models.AirflowConfigSection{{Section: "core", Options: l}}})
		}},
		"task definitions": {tasks.table, func(n int) {
			var l []models.Task
			fill(n, func(id string) { l = append(l, models.Task{TaskId: id}) })
			tasks.UpdateDefinitions("etl", l)
		}},
	} {
		screen := tcell.NewSimulationScreen("")
		if err := screen.Init(); err != nil {
			t.Fatal(err)
		}
		c.table.SetRect(0, 0, 80, 12)
		show := func(n int) int {
			c.update(n)
			c.table.Draw(screen)
			offset, _ := c.table.GetOffset()
			return offset
		}
		c.table.Draw(screen) // before any data
		for _, n := range []int{40, 0, 40, 3, 40} {
			if got := show(n); got != 0 {
				t.Errorf("%s: %d rows open at row %d", name, n, got)
			}
		}
		c.table.SetOffset(7, 0)
		if got := show(40); got != 7 {
			t.Errorf("%s: a poll scrolled from row 7 to %d", name, got)
		}
	}
}
