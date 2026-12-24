package api

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"time"

	"github.com/yjinheon/lazyflow/pkg/airflow/models"
)

const (
	EndpointTaskInstanceBatch = "/api/v2/dags/~/dagRuns/~/taskInstances/list"
	EndpointTaskTries         = "/api/v2/dags/%s/dagRuns/%s/taskInstances/%s/tries?map_index=%d"
	EndpointTaskDependencies  = "/api/v2/dags/%s/dagRuns/%s/taskInstances/%s/dependencies?map_index=%d"
	EndpointClearTasks        = "/api/v2/dags/%s/clearTaskInstances"
)

// ListRunTaskInstances reads one page of the task instances of several runs of a
// DAG, newest first.
func (c *Client) ListRunTaskInstances(ctx context.Context, dagId string, runIds []string, offset int) (*models.TaskInstanceCollection, error) {
	return c.listTaskInstances(ctx, map[string]any{
		"dag_ids": []string{dagId}, "dag_run_ids": runIds,
		"page_offset": offset, "page_limit": PageSize,
		"order_by": "-id", // time-ordered UUIDs
	})
}

// ListFailedTaskInstances reads the latest failures of all DAGs, newest first:
// one page of the task instances that ended since the given time and are still
// failed now.
func (c *Client) ListFailedTaskInstances(ctx context.Context, since time.Time) (*models.TaskInstanceCollection, error) {
	return c.listTaskInstances(ctx, map[string]any{
		"state": []string{"failed"}, "end_date_gte": since.UTC().Format(time.RFC3339),
		"page_limit": PageSize, "order_by": "-end_date",
	})
}

func (c *Client) listTaskInstances(ctx context.Context, filter map[string]any) (*models.TaskInstanceCollection, error) {
	var out models.TaskInstanceCollection
	if err := c.query(ctx, EndpointTaskInstanceBatch, filter, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// GetTaskTries returns every try of a task instance, the current one included.
func (c *Client) GetTaskTries(ctx context.Context, ti models.TaskInstance) ([]models.TaskInstance, error) {
	var out models.TaskInstanceCollection
	if err := c.get(ctx, taskPath(EndpointTaskTries, ti), nil, &out); err != nil {
		return nil, err
	}
	return out.TaskInstances, nil
}

// GetTaskDependencies returns what keeps a task instance from being scheduled.
// Airflow only answers for instances without a state and for scheduled ones; for
// any other the list is empty.
func (c *Client) GetTaskDependencies(ctx context.Context, ti models.TaskInstance) ([]models.TaskDependency, error) {
	var out struct {
		Dependencies []models.TaskDependency `json:"dependencies"`
	}
	if err := c.get(ctx, taskPath(EndpointTaskDependencies, ti), nil, &out); err != nil {
		return nil, err
	}
	return out.Dependencies, nil
}

func taskPath(format string, ti models.TaskInstance) string {
	return fmt.Sprintf(format, url.PathEscape(ti.DagId), url.PathEscape(ti.RunId), url.PathEscape(ti.TaskId), ti.MapIndex)
}

// ClearRequest selects task instances of one run to run again.
type ClearRequest struct {
	DagId      string
	RunId      string
	Tasks      []models.TaskRef // empty means every task of the run
	OnlyFailed bool             // leave out instances that are not failed or upstream_failed
	Downstream bool             // add everything downstream of Tasks
}

// PreviewClear returns the task instances that req covers. It changes nothing.
func (c *Client) PreviewClear(ctx context.Context, req ClearRequest) ([]models.TaskInstance, error) {
	body := map[string]any{
		"dry_run": true, "dag_run_id": req.RunId,
		"only_failed": req.OnlyFailed, "include_downstream": req.Downstream,
	}
	if len(req.Tasks) > 0 {
		ids := make([]any, len(req.Tasks))
		for i, t := range req.Tasks {
			if t.MapIndex < 0 {
				ids[i] = t.TaskId
			} else {
				ids[i] = []any{t.TaskId, t.MapIndex}
			}
		}
		body["task_ids"] = ids
	}
	return c.clearTasks(ctx, req.DagId, body)
}

// ClearTasks resets the given task instances of a run, so that Airflow runs them
// again, and reopens the run if it had finished. It returns what was reset,
// which with onlyFailed leaves out those that are no longer failed. Airflow
// refuses the whole request if one of them is running.
func (c *Client) ClearTasks(ctx context.Context, dagId, runId string, tis []models.TaskInstance, onlyFailed bool) ([]models.TaskInstance, error) {
	if len(tis) == 0 {
		return nil, errors.New("no tasks to clear") // Airflow must never read this as "all"
	}
	ids := make([]any, len(tis))
	for i, ti := range tis {
		// Always with the index: a bare id would also reset the instances that a
		// mapped task has gained since.
		ids[i] = []any{ti.TaskId, ti.MapIndex}
	}
	return c.clearTasks(ctx, dagId, map[string]any{
		"dry_run": false, "dag_run_id": runId, "task_ids": ids, "only_failed": onlyFailed,
		"reset_dag_runs": true, "prevent_running_task": true,
	})
}

func (c *Client) clearTasks(ctx context.Context, dagId string, body map[string]any) ([]models.TaskInstance, error) {
	var out models.TaskInstanceCollection
	do := c.post
	if body["dry_run"] == true {
		do = c.query
	}
	if err := do(ctx, fmt.Sprintf(EndpointClearTasks, url.PathEscape(dagId)), body, &out); err != nil {
		return nil, err
	}
	return out.TaskInstances, nil
}
