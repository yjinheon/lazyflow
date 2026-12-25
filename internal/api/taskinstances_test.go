package api

import (
	"context"
	"encoding/json"
	"net/http"
	"reflect"
	"testing"
	"time"

	"github.com/yjinheon/lazyflow/pkg/airflow/models"
)

func TestListRunTaskInstances(t *testing.T) {
	c, srv := newTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/api/v2/dags/~/dagRuns/~/taskInstances/list" {
			t.Errorf("%s %s", r.Method, r.URL.Path)
		}
		var body struct {
			DagIds    []string `json:"dag_ids"`
			DagRunIds []string `json:"dag_run_ids"`
			Offset    int      `json:"page_offset"`
			Limit     int      `json:"page_limit"`
			OrderBy   string   `json:"order_by"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
		}
		if len(body.DagIds) != 1 || len(body.DagRunIds) != 2 || body.Offset != 100 || body.Limit != PageSize || body.OrderBy != "-id" {
			t.Errorf("body=%+v", body)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"task_instances": []map[string]any{{"task_id": "t", "dag_run_id": "r1"}}, "total_entries": 101,
		})
	}))
	defer srv.Close()

	got, err := c.ListRunTaskInstances(context.Background(), "etl", []string{"r1", "r2"}, 100)
	if err != nil || got.TotalEntries != 101 || got.TaskInstances[0].RunId != "r1" {
		t.Fatalf("got=%+v err=%v", got, err)
	}
}

// A preview must never clear, and a real request must say so explicitly: the
// server's default is a dry run.
func TestClearTasks(t *testing.T) {
	var body map[string]any
	c, srv := newTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/api/v2/dags/etl/clearTaskInstances" {
			t.Errorf("%s %s", r.Method, r.URL.Path)
		}
		body = nil
		_ = json.NewDecoder(r.Body).Decode(&body)
		_ = json.NewEncoder(w).Encode(map[string]any{"task_instances": []map[string]any{{"task_id": "a", "map_index": -1}}})
	}))
	defer srv.Close()
	req := ClearRequest{
		DagId: "etl", RunId: "r1", OnlyFailed: true, Downstream: true,
		Tasks: []models.TaskRef{{TaskId: "a", MapIndex: -1}, {TaskId: "m", MapIndex: 2}},
	}

	got, err := c.PreviewClear(context.Background(), req)
	if err != nil || len(got) != 1 || body["dry_run"] != true {
		t.Fatalf("preview: got=%v err=%v body=%v", got, err, body)
	}
	ids := []any{"a", []any{"m", float64(2)}}
	if !reflect.DeepEqual(body["task_ids"], ids) || body["only_failed"] != true || body["include_downstream"] != true {
		t.Errorf("preview body=%v", body)
	}

	tis := []models.TaskInstance{{TaskId: "a", MapIndex: -1}, {TaskId: "m", MapIndex: 2}}
	if _, err := c.ClearTasks(context.Background(), "etl", "r1", tis, true); err != nil {
		t.Fatal(err)
	}
	want := map[string]any{
		"dry_run": false, "dag_run_id": "r1", "only_failed": true,
		"reset_dag_runs": true, "prevent_running_task": true,
		// "a" with its index: alone it would mean every instance of a mapped task.
		"task_ids": []any{[]any{"a", float64(-1)}, []any{"m", float64(2)}},
	}
	if !reflect.DeepEqual(body, want) {
		t.Errorf("body=%v\nwant %v", body, want)
	}
	body = nil
	if _, err := c.ClearTasks(context.Background(), "etl", "r1", nil, true); err == nil || body != nil {
		t.Errorf("clearing nothing sent %v", body)
	}

	req.Tasks = nil // the whole run: the server rejects an empty list
	if _, err := c.PreviewClear(context.Background(), req); err != nil {
		t.Fatal(err)
	}
	if _, sent := body["task_ids"]; sent {
		t.Errorf("whole run sent task_ids: %v", body)
	}
}

func TestListFailedTaskInstances(t *testing.T) {
	since := time.Date(2026, 12, 24, 9, 0, 0, 0, time.FixedZone("KST", 9*3600))
	c, srv := newTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		want := map[string]any{
			"state": []any{"failed"}, "end_date_gte": "2026-12-24T00:00:00Z",
			"page_limit": float64(PageSize), "order_by": "-end_date",
		}
		if !reflect.DeepEqual(body, want) {
			t.Errorf("body=%v", body)
		}
		_, _ = w.Write([]byte(`{"task_instances":[],"total_entries":0}`))
	}))
	defer srv.Close()
	if _, err := c.ListFailedTaskInstances(context.Background(), since); err != nil {
		t.Fatal(err)
	}
}

func TestTaskTriesAndDependencies(t *testing.T) {
	c, srv := newTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("map_index") != "3" {
			t.Errorf("map_index=%q", r.URL.Query().Get("map_index"))
		}
		switch r.URL.Path {
		case "/api/v2/dags/etl/dagRuns/manual__2026-01-01T00:00:00+00:00/taskInstances/t/tries":
			_, _ = w.Write([]byte(`{"task_instances":[{"try_number":1,"state":"failed"},{"try_number":2,"state":null}]}`))
		case "/api/v2/dags/etl/dagRuns/manual__2026-01-01T00:00:00+00:00/taskInstances/t/dependencies":
			_, _ = w.Write([]byte(`{"dependencies":[{"name":"Pool","reason":"full"}]}`))
		default:
			t.Errorf("path=%q", r.URL.Path)
		}
	}))
	defer srv.Close()
	ti := models.TaskInstance{DagId: "etl", RunId: "manual__2026-01-01T00:00:00+00:00", TaskId: "t", MapIndex: 3}
	if tries, err := c.GetTaskTries(context.Background(), ti); err != nil || len(tries) != 2 || tries[0].State != "failed" {
		t.Errorf("tries=%+v err=%v", tries, err)
	}
	if deps, err := c.GetTaskDependencies(context.Background(), ti); err != nil || len(deps) != 1 || deps[0].Reason != "full" {
		t.Errorf("deps=%+v err=%v", deps, err)
	}
}
