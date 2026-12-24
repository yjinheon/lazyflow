package models

import "time"

// AssetEvent is one update of an asset. The source fields are empty when it did not
// come from a task, but was reported by hand or through the API.
type AssetEvent struct {
	ID           int          `json:"id"`
	Name         string       `json:"name"`
	URI          string       `json:"uri"`
	SourceDagId  string       `json:"source_dag_id"`
	SourceRunId  string       `json:"source_run_id"`
	SourceTaskId string       `json:"source_task_id"`
	PartitionKey string       `json:"partition_key"`
	Timestamp    time.Time    `json:"timestamp"`
	Runs         []RunOfAsset `json:"created_dagruns"` // that it triggered
}

// RunOfAsset is a run as asset events refer to it.
type RunOfAsset struct {
	DagId        string `json:"dag_id"`
	RunId        string `json:"run_id"`
	State        string `json:"state"`
	PartitionKey string `json:"partition_key"`
}

// Label names the asset.
func (e AssetEvent) Label() string {
	if e.Name != "" {
		return e.Name
	}
	return e.URI
}

type AssetEventCollection struct {
	AssetEvents  []AssetEvent `json:"asset_events"`
	TotalEntries int          `json:"total_entries"`
}

// ImportError is a DAG file that Airflow could not load.
type ImportError struct {
	ID         int       `json:"import_error_id"`
	Timestamp  time.Time `json:"timestamp"`
	Filename   string    `json:"filename"`
	BundleName string    `json:"bundle_name"`
	StackTrace string    `json:"stack_trace"`
}

type ImportErrorCollection struct {
	ImportErrors []ImportError `json:"import_errors"`
	TotalEntries int           `json:"total_entries"` // counts a file once for each of its DAGs
	More         bool          `json:"-"`             // not all files were read
}
