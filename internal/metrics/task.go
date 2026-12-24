package metrics

import (
	"time"

	"github.com/yjinheon/lazyflow/pkg/airflow/models"
)

// minAverageRuns is how many successful runs a task needs before "slower than
// usual" means anything.
const minAverageRuns = 3

// TaskAverages returns each task's mean duration over its successful runs,
// leaving out excludeRun (the one being compared) and tasks with too little
// history. A mapped task counts once per run, by its longest instance.
func TaskAverages(history []models.TaskInstance, excludeRun string) map[string]time.Duration {
	longest := map[[2]string]time.Duration{} // {task_id, run_id}
	for _, ti := range history {
		if ti.State != "success" || ti.RunId == excludeRun || ti.StartDate == nil || ti.EndDate == nil {
			continue
		}
		key := [2]string{ti.TaskId, ti.RunId}
		longest[key] = max(longest[key], ti.EndDate.Sub(*ti.StartDate))
	}
	total, runs := map[string]time.Duration{}, map[string]int{}
	for key, d := range longest {
		total[key[0]] += d
		runs[key[0]]++
	}
	out := map[string]time.Duration{}
	for id, n := range runs {
		if n >= minAverageRuns {
			out[id] = total[id] / time.Duration(n)
		}
	}
	return out
}
