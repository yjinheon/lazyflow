package metrics

import (
	"testing"
	"time"

	"github.com/yjinheon/lazyflow/pkg/airflow/models"
)

func TestTaskAverages(t *testing.T) {
	t0 := time.Date(2026, 8, 1, 0, 0, 0, 0, time.UTC)
	ti := func(task, run, state string, mapIndex, sec int) models.TaskInstance {
		end := t0.Add(time.Duration(sec) * time.Second)
		return models.TaskInstance{TaskId: task, RunId: run, State: state, MapIndex: mapIndex, StartDate: &t0, EndDate: &end}
	}
	got := TaskAverages([]models.TaskInstance{
		ti("load", "r1", "success", -1, 10), ti("load", "r2", "success", -1, 20), ti("load", "r3", "success", -1, 30),
		ti("load", "r4", "failed", -1, 500),       // failures end early or late, never "usual"
		ti("load", "current", "success", -1, 900), // the run being compared
		ti("map", "r1", "success", 0, 5), ti("map", "r1", "success", 1, 40), ti("map", "r2", "success", 0, 40), ti("map", "r3", "success", 0, 40),
		ti("new", "r1", "success", -1, 10), ti("new", "r2", "success", -1, 10),
	}, "current")
	if len(got) != 2 || got["load"] != 20*time.Second || got["map"] != 40*time.Second {
		t.Fatalf("averages=%v, want load=20s map=40s and nothing for the new task", got)
	}
}
