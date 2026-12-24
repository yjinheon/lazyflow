package main

import (
	"fmt"
	"strings"
	"time"

	"github.com/rivo/tview"
	"github.com/yjinheon/lazyflow/pkg/airflow/models"
)

// runWatch notices when runs the user opened or started come to an end. It belongs
// to the UI goroutine.
type runWatch struct {
	// since holds, by DAG and run id, the last thing known to have happened to a run
	// when the watch began, in the server's time. An end before that is an old one:
	// the lists still show it for a while after a run is started over.
	since map[[2]string]time.Time
}

// Opened watches a run the user looks at, unless it has already ended. The run must
// be fresh from Airflow, or its end may be told twice.
func (w *runWatch) Opened(run models.DAGRun) {
	if run.State == "running" || run.State == "queued" {
		w.Started(run)
	}
}

// Started watches a run that was just triggered, or that is about to be started over.
func (w *runWatch) Started(run models.DAGRun) {
	if run.RunId == "" {
		return
	}
	if w.since == nil {
		w.since = map[[2]string]time.Time{}
	}
	last := run.QueuedAt
	for _, t := range []time.Time{run.StartDate, run.EndDate} {
		if t.After(last) {
			last = t
		}
	}
	w.since[[2]string{run.DagId, run.RunId}] = last
}

// Finished returns the watched runs that have ended, each only once.
func (w *runWatch) Finished(runs []models.DAGRun) (out []models.DAGRun) {
	if len(w.since) == 0 {
		return nil
	}
	for _, r := range runs {
		key := [2]string{r.DagId, r.RunId}
		since, ok := w.since[key]
		if ok && (r.State == "success" || r.State == "failed") && r.EndDate.After(since) {
			delete(w.since, key)
			out = append(out, r)
		}
	}
	return out
}

// describeEnded names the runs that have ended, for the status line.
func describeEnded(runs []models.DAGRun) string {
	failed := 0
	names := make([]string, len(runs))
	for i, r := range runs {
		names[i] = r.DagId
		if r.State == "failed" {
			failed++
		}
	}
	color := "green"
	if failed > 0 {
		color = "red"
	}
	if len(runs) == 1 {
		return fmt.Sprintf("[%s]%s ended: %s[-]  %s", color, runs[0].DagId, runs[0].State, tview.Escape(runs[0].RunId))
	}
	return fmt.Sprintf("[%s]%d runs ended, %d failed[-]  %s", color, len(runs), failed, strings.Join(names, ", "))
}
