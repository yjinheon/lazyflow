package metrics

import "github.com/yjinheon/lazyflow/pkg/airflow/models"

// CountBackfillRuns fills in the progress of a DAG's backfills. Airflow does not
// say which backfill a run belongs to, so each run counts towards the last one
// that had been created when the run was queued and whose range covers it.
func CountBackfillRuns(bfs []models.Backfill, runs []models.DAGRun) {
	for i := range bfs {
		bfs[i].TotalRuns, bfs[i].CompletedRuns, bfs[i].FailedRuns, bfs[i].RunningRuns = 0, 0, 0, 0
	}
	for _, r := range runs {
		if r.RunType != "backfill" {
			continue
		}
		at := r.LogicalDate
		if at.IsZero() {
			at = r.RunAfter // partitioned
		}
		var owner *models.Backfill
		for i := range bfs {
			bf := &bfs[i]
			if at.Before(bf.FromDate) || at.After(bf.ToDate) || !r.QueuedAt.IsZero() && r.QueuedAt.Before(bf.CreatedAt) {
				continue
			}
			if owner == nil || bf.CreatedAt.After(owner.CreatedAt) {
				owner = bf
			}
		}
		if owner == nil {
			continue
		}
		owner.TotalRuns++
		switch r.State {
		case "success":
			owner.CompletedRuns++
		case "failed":
			owner.FailedRuns++
		case "running", "queued":
			owner.RunningRuns++
		}
	}
}
