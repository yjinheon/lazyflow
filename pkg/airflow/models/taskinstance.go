package models

import "time"

type TaskInstance struct {
	TaskId          string     `json:"task_id"`
	TaskDisplayName string     `json:"task_display_name"`
	DagId           string     `json:"dag_id"`
	RunId           string     `json:"dag_run_id"`
	MapIndex        int        `json:"map_index"` // -1 for unmapped tasks
	State           string     `json:"state"`
	StartDate       *time.Time `json:"start_date"`
	EndDate         *time.Time `json:"end_date"`
	QueuedDttm      *time.Time `json:"queued_when"`
	Duration        float64    `json:"duration"`
	TryNumber       int        `json:"try_number"`
	Operator        string     `json:"operator_name"`
	Pool            string     `json:"pool"`
	Queue           string     `json:"queue"`
	Hostname        string     `json:"hostname"`
}

type TaskInstanceCollection struct {
	TaskInstances []TaskInstance `json:"task_instances"`
	TotalEntries  int           `json:"total_entries"`
}

// PickInstance returns the instance of taskId most worth looking at. A mapped
// task has one per map index: a failed one wins, then a running one, then the
// lowest index. ok is false when the task has no instance.
func PickInstance(tis []TaskInstance, taskId string) (best TaskInstance, ok bool) {
	rank := func(ti TaskInstance) int {
		switch ti.State {
		case "failed":
			return 0
		case "running":
			return 1
		default:
			return 2
		}
	}
	for _, ti := range tis {
		if ti.TaskId != taskId {
			continue
		}
		if !ok || rank(ti) < rank(best) || (rank(ti) == rank(best) && ti.MapIndex < best.MapIndex) {
			best, ok = ti, true
		}
	}
	return best, ok
}
