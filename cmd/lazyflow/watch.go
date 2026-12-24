package main

import (
	"time"

	"github.com/yjinheon/lazyflow/pkg/airflow/models"
)

// runWatch notices when runs the user opened or started come to an end. It belongs
// to the UI goroutine.
type runWatch struct {
	// ended holds, by DAG and run id, the end date known when the watch began. A
	// run that is started over still shows its old one for a while.
	ended map[[2]string]time.Time
}

// Opened watches a run the user looks at, unless it has already ended.
func (w *runWatch) Opened(run models.DAGRun) {
	if run.State == "running" || run.State == "queued" {
		w.Started(run)
	}
}

// Started watches a run that was just triggered or started over.
func (w *runWatch) Started(run models.DAGRun) {
	if run.RunId == "" {
		return
	}
	if w.ended == nil {
		w.ended = map[[2]string]time.Time{}
	}
	w.ended[[2]string{run.DagId, run.RunId}] = run.EndDate
}

// Finished returns the watched runs that have ended, each only once.
func (w *runWatch) Finished(runs []models.DAGRun) (out []models.DAGRun) {
	if len(w.ended) == 0 {
		return nil
	}
	for _, r := range runs {
		key := [2]string{r.DagId, r.RunId}
		before, ok := w.ended[key]
		if ok && (r.State == "success" || r.State == "failed") && !r.EndDate.Equal(before) {
			delete(w.ended, key)
			out = append(out, r)
		}
	}
	return out
}
