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
	runs map[[2]string]watched // by DAG and run id
}

type watched struct {
	on bool // its end has not been told yet
	// since is the last thing known to have happened to the run, in the server's time.
	// An end that is not later is an old one: the lists still show it for a while
	// after a run is started over, and an answer about the run may arrive late.
	since time.Time
}

// Opened watches a run the user looks at, unless it has already ended. The run must
// come from Airflow just now, not from the lists.
func (w *runWatch) Opened(run models.DAGRun) {
	watching := w.runs[[2]string{run.DagId, run.RunId}].on
	if !watching && (run.State == "running" || run.State == "queued") {
		w.Started(run)
	}
}

// Triggered watches a run that did not exist before, so that any end of it counts.
func (w *runWatch) Triggered(run models.DAGRun) {
	w.Started(models.DAGRun{DagId: run.DagId, RunId: run.RunId})
}

// Started watches a run that is started over, given as it was before.
func (w *runWatch) Started(run models.DAGRun) {
	if run.RunId == "" {
		return
	}
	if w.runs == nil {
		w.runs = map[[2]string]watched{}
	}
	key := [2]string{run.DagId, run.RunId}
	last := w.runs[key].since
	for _, t := range []time.Time{run.QueuedAt, run.StartDate, run.EndDate} {
		if t.After(last) {
			last = t
		}
	}
	w.runs[key] = watched{on: true, since: last}
}

// Finished returns the watched runs that have ended, each only once.
func (w *runWatch) Finished(runs []models.DAGRun) (out []models.DAGRun) {
	for _, r := range runs {
		key := [2]string{r.DagId, r.RunId}
		known := w.runs[key]
		if known.on && (r.State == "success" || r.State == "failed") && r.EndDate.After(known.since) {
			w.runs[key] = watched{since: r.EndDate}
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
