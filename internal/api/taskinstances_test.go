package api

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"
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
