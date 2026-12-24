package metrics

import (
	"cmp"
	"slices"
	"time"

	"github.com/yjinheon/lazyflow/pkg/airflow/models"
)

const (
	// slowRunFactor and slowRunMinimum decide when a run counts as slow. The
	// minimum keeps a 2s DAG that took 5s off the list.
	slowRunFactor  = 2.0
	slowRunMinimum = 5 * time.Minute
)

// FleetRow is one DAG's health over a time window.
type FleetRow struct {
	DagId    string
	Schedule string
	Runs     int
	Success  int
	Failed   int
	Running  int
	Average  time.Duration // mean of successful runs; zero when there are none
	Slow     int           // runs that took far longer than Average
	Last     models.DAGRun // latest run to start; RunId is empty when there is none
	// LastRatio compares Last with Average. Zero unless Last is slow.
	LastRatio float64
}

// SuccessPercent is SuccessRate in whole percent. It rounds down, so 100 means
// that every finished run succeeded.
func SuccessPercent(success, failed int) int { return 100 * success / (success + failed) }

// SuccessRate is the share of finished runs that succeeded. ok is false when no
// run has finished.
func (r FleetRow) SuccessRate() (rate float64, ok bool) {
	if r.Success+r.Failed == 0 {
		return 0, false
	}
	return float64(r.Success) / float64(r.Success+r.Failed), true
}

// Fleet summarises every unpaused DAG over the runs that started since the given
// time, least healthy first. DAGs without a finished run come last. A run that
// is still going counts however long ago it started.
func Fleet(dags []models.DAG, runs []models.DAGRun, since, now time.Time) []FleetRow {
	byDag := map[string][]models.DAGRun{}
	for _, r := range runs {
		if !r.StartDate.IsZero() && (r.State == "running" || !r.StartDate.Before(since)) {
			byDag[r.DagId] = append(byDag[r.DagId], r)
		}
	}
	var rows []FleetRow
	for _, d := range dags {
		if !d.IsPaused {
			rows = append(rows, fleetRow(d, byDag[d.DagId], now))
		}
	}
	slices.SortFunc(rows, func(a, b FleetRow) int {
		ra, aok := a.SuccessRate()
		rb, bok := b.SuccessRate()
		if aok != bok {
			if aok {
				return -1
			}
			return 1
		}
		return cmp.Or(cmp.Compare(ra, rb), cmp.Compare(b.Failed, a.Failed), cmp.Compare(a.DagId, b.DagId))
	})
	return rows
}

func fleetRow(d models.DAG, runs []models.DAGRun, now time.Time) FleetRow {
	row := FleetRow{DagId: d.DagId, Schedule: d.Schedule(), Runs: len(runs)}
	var total time.Duration
	for _, r := range runs {
		switch r.State {
		case "success":
			row.Success++
			total += runTime(r, now)
		case "failed":
			row.Failed++
		case "running":
			row.Running++
		}
		if row.Last.RunId == "" || r.StartDate.After(row.Last.StartDate) {
			row.Last = r
		}
	}
	if row.Success > 0 {
		row.Average = total / time.Duration(row.Success)
	}
	if row.Success < minAverageRuns || row.Average <= 0 {
		return row // too little history to call anything slow
	}
	for _, r := range runs {
		took := runTime(r, now)
		ratio := float64(took) / float64(row.Average)
		if took < slowRunMinimum || ratio < slowRunFactor {
			continue
		}
		row.Slow++
		if r.RunId == row.Last.RunId {
			row.LastRatio = ratio
		}
	}
	return row
}

func runTime(r models.DAGRun, now time.Time) time.Duration {
	switch {
	case r.StartDate.IsZero():
		return 0
	case r.EndDate.IsZero():
		return now.Sub(r.StartDate)
	}
	return r.EndDate.Sub(r.StartDate)
}
