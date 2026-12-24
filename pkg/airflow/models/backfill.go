package models

import (
	"fmt"
	"time"
)

// Backfill is the canonical backfill record used across the app.
// (BackfillResponse is kept as an alias for compatibility with existing create code paths.)
type Backfill struct {
	ID                int       `json:"id"`
	DagId             string    `json:"dag_id"`
	FromDate          time.Time `json:"from_date"`
	ToDate            time.Time `json:"to_date"`
	DagRunConf        any       `json:"dag_run_conf"`
	IsPaused          bool      `json:"is_paused"`
	ReprocessBehavior string    `json:"reprocess_behavior"`
	MaxActiveRuns     int       `json:"max_active_runs"`
	CreatedAt         time.Time `json:"created_at"`
	CompletedAt       time.Time `json:"completed_at"`
	UpdatedAt         time.Time `json:"updated_at"`
	DagDisplayName    string    `json:"dag_display_name"`

	// Derived (not in API response, computed by ListBackfills caller).
	TotalRuns     int `json:"-"`
	CompletedRuns int `json:"-"`
	FailedRuns    int `json:"-"`
	RunningRuns   int `json:"-"`
	// MoreRuns is set when there are runs beyond those counted.
	MoreRuns bool `json:"-"`
}

// BackfillResponse remains the API response type for POST /backfills (create).
// We keep it as an alias so existing call sites keep compiling.
type BackfillResponse = Backfill

// BackfillRequest is the body of both the dry run and the creation of a
// backfill, so that a preview always describes what is then created.
type BackfillRequest struct {
	DagId         string         `json:"dag_id"`
	FromDate      time.Time      `json:"from_date"`
	ToDate        time.Time      `json:"to_date"`
	Reprocess     string         `json:"reprocess_behavior,omitempty"`
	MaxActiveRuns int            `json:"max_active_runs,omitempty"`
	Conf          map[string]any `json:"dag_run_conf,omitempty"` // the server rejects null
}

// What a backfill does with dates that already have a finished run. It never
// touches a run that is queued or running.
const (
	ReprocessNone      = "none"      // only dates without a run
	ReprocessFailed    = "failed"    // also dates whose run failed
	ReprocessCompleted = "completed" // every date
)

type BackfillCollection struct {
	Backfills    []Backfill `json:"backfills"`
	TotalEntries int        `json:"total_entries"`
}

// DryRunResponse lists the runs a backfill would create.
type DryRunResponse struct {
	Backfills    []DryRunBackfill `json:"backfills"`
	TotalEntries int              `json:"total_entries"`
}

// DryRunBackfill identifies one would-be run by date, or by partition for
// partitioned timetables.
type DryRunBackfill struct {
	LogicalDate   *time.Time `json:"logical_date"`
	PartitionKey  string     `json:"partition_key"`
	PartitionDate *time.Time `json:"partition_date"`
}

// Label names the run by its partition, or by its date in loc.
func (d DryRunBackfill) Label(loc *time.Location) string {
	if d.PartitionKey != "" || d.LogicalDate == nil {
		return d.PartitionKey
	}
	return d.LogicalDate.In(loc).Format("2006-01-02 15:04 MST")
}

// Progress returns the finished and the total runs, as "3/10", or "3/10+" when not
// all were counted.
func (b *Backfill) Progress() string {
	more := ""
	if b.MoreRuns {
		more = "+"
	}
	return fmt.Sprintf("%d/%d%s", b.CompletedRuns, b.TotalRuns, more)
}

// State derives a display state. Order matters: paused > completed > running.
func (b *Backfill) State() string {
	if b.IsPaused {
		return "paused"
	}
	if !b.CompletedAt.IsZero() {
		return "completed"
	}
	return "running"
}
