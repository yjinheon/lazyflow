package views

import (
	"fmt"
	"strings"
	"time"

	"github.com/yjinheon/lazyflow/pkg/airflow/models"
)

// Waiting is what is known about a task instance that may not be running yet.
type Waiting struct {
	Instance    models.TaskInstance
	Run         models.DAGRun
	DAG         models.DAG
	RunningRuns int // of the same DAG
	Pools       []models.Pool
	Health      *models.HealthInfo
	Asked       bool // Airflow has answered with Blockers or Err
	Blockers    []models.TaskDependency
	Err         error
}

// AsksAirflow reports whether Airflow can say what blocks an instance in this
// state. For the others it always answers with an empty list.
func AsksAirflow(state string) bool { return state == "" || state == "scheduled" }

// ExplainWaiting says in plain text why a task is not running.
func ExplainWaiting(w Waiting, now time.Time) string {
	ti := w.Instance
	var lines []string
	add := func(format string, args ...any) { lines = append(lines, fmt.Sprintf(format, args...)) }

	switch ti.State {
	case "", "scheduled":
		switch {
		case !w.Asked:
			add("Asking Airflow...")
		case w.Err != nil:
			add("Airflow did not answer: %v", w.Err)
		case len(w.Blockers) == 0:
			add("Airflow reports nothing in the way. The scheduler should pick it up shortly.")
		}
		for _, b := range w.Blockers {
			add("- %s: %s", b.Name, b.Reason)
		}
	case "queued":
		add("Handed to the executor %sand waiting for a free worker.", queuedFor(ti, now))
	case "up_for_retry":
		add("Try %d failed. It waits for its retry delay to pass.", ti.TryNumber)
	case "up_for_reschedule":
		add("A sensor between two checks. It runs again at its next poke.")
	case "deferred":
		add("Deferred: the triggerer waits for an external event.")
		if w.Health != nil && w.Health.Triggerer != nil && w.Health.Triggerer.Status != "healthy" {
			add("- The triggerer is not healthy, so the event may go unnoticed.")
		}
	case "upstream_failed":
		add("A task before it failed, so it will not run. Rerun that one with x.")
	case "running", "restarting":
		add("It is running now.")
	default:
		add("It has finished: %s.", ti.State)
		return strings.Join(lines, "\n")
	}

	if w.Run.State == "queued" {
		add("- The DAG run itself is still queued.")
		if limit := w.DAG.MaxActiveRuns; limit > 0 && w.RunningRuns >= limit {
			add("- %d of at most %d runs of this DAG are active.", w.RunningRuns, limit)
		}
	}
	if w.DAG.IsPaused {
		add("- The DAG is paused. Press p to unpause it.")
	}
	for _, p := range w.Pools {
		if p.Name == ti.Pool && ti.State != "running" {
			add("- Pool %s: %d of %d slots taken, %d tasks queued.", p.Name, p.OccupiedSlots, p.Slots, p.QueuedSlots)
		}
	}
	return strings.Join(lines, "\n")
}

func queuedFor(ti models.TaskInstance, now time.Time) string {
	if ti.QueuedDttm == nil {
		return ""
	}
	return formatDuration(now.Sub(*ti.QueuedDttm)) + " ago "
}

// PickWaiting returns the instance worth explaining: the first that has not
// started, else the one most worth looking at.
func PickWaiting(tis []models.TaskInstance) (models.TaskInstance, bool) {
	for _, ti := range tis {
		switch ti.State {
		case "", "scheduled", "queued", "up_for_retry", "up_for_reschedule", "deferred":
			return ti, true
		}
	}
	if len(tis) == 0 {
		return models.TaskInstance{}, false
	}
	return models.PickInstance(tis, tis[0].TaskId)
}
