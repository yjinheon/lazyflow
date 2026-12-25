package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/yjinheon/lazyflow/pkg/airflow/models"
)

func newTestClient(t *testing.T, handler http.Handler) (*Client, *httptest.Server) {
	t.Helper()
	srv := httptest.NewServer(handler)
	c := NewClient(ClientConfig{BaseURL: srv.URL, Token: "test"})
	return c, srv
}

func TestListBackfills_ok(t *testing.T) {
	c, srv := newTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.URL.Path, "/api/v2/backfills") {
			t.Fatalf("unexpected path %q", r.URL.Path)
		}
		if got := r.URL.Query().Get("dag_id"); got != "etl_daily" {
			t.Fatalf("dag_id query=%q", got)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"backfills":     []map[string]any{{"id": 1, "dag_id": "etl_daily"}},
			"total_entries": 1,
		})
	}))
	defer srv.Close()

	got, err := c.ListBackfills(context.Background(), "etl_daily", nil)
	if err != nil {
		t.Fatalf("ListBackfills: %v", err)
	}
	if len(got.Backfills) != 1 || got.Backfills[0].ID != 1 {
		t.Fatalf("unexpected: %+v", got)
	}
}

// Airflow 3 controls a backfill through PUT /backfills/{id}/{action}.
func TestBackfillActions(t *testing.T) {
	var got []string
	c, srv := newTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = append(got, r.Method+" "+r.URL.Path)
		_ = json.NewEncoder(w).Encode(map[string]any{"id": 7})
	}))
	defer srv.Close()

	ctx := context.Background()
	for _, action := range []func(context.Context, int) error{c.PauseBackfill, c.UnpauseBackfill, c.CancelBackfill} {
		if err := action(ctx, 7); err != nil {
			t.Fatal(err)
		}
	}
	want := []string{
		"PUT /api/v2/backfills/7/pause",
		"PUT /api/v2/backfills/7/unpause",
		"PUT /api/v2/backfills/7/cancel",
	}
	if !slices.Equal(got, want) {
		t.Fatalf("requests=%q, want %q", got, want)
	}
}

func TestDryRunBackfill_ok(t *testing.T) {
	c, srv := newTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got := r.Method + " " + r.URL.Path; got != "POST /api/v2/backfills/dry_run" {
			t.Errorf("request=%q", got)
		}
		_, _ = w.Write([]byte(`{"backfills":[
			{"logical_date":"2026-05-01T00:00:00Z","partition_key":null,"partition_date":null},
			{"logical_date":null,"partition_key":"2026-05-02","partition_date":"2026-05-02T00:00:00Z"}
		],"total_entries":2}`))
	}))
	defer srv.Close()
	got, err := c.DryRunBackfill(context.Background(), models.BackfillRequest{DagId: "x"})
	if err != nil {
		t.Fatalf("DryRun: %v", err)
	}
	if len(got.Backfills) != 2 || got.Backfills[0].LogicalDate == nil || got.Backfills[1].PartitionKey != "2026-05-02" {
		t.Fatalf("dry run=%+v", got)
	}
}

func TestListBackfills_err(t *testing.T) {
	c, srv := newTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, `{"detail":"nope"}`, http.StatusInternalServerError)
	}))
	defer srv.Close()
	if _, err := c.ListBackfills(context.Background(), "x", nil); err == nil {
		t.Fatal("expected error")
	}
}

// Airflow ignores a filter it does not know, so a wrong name would go unnoticed.
func TestRunFilters(t *testing.T) {
	var got url.Values
	c, srv := newTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r.URL.Query()
		_, _ = w.Write([]byte(`{}`))
	}))
	defer srv.Close()
	at := time.Date(2026, 12, 1, 9, 0, 0, 0, time.FixedZone("KST", 9*3600))
	if _, err := c.GetDAGRuns(context.Background(), "etl", &ListOptions{
		RunTypes: []string{"manual", "asset_triggered"}, RunAfterGte: at, RunAfterLte: at, LogicalDateGte: at, LogicalDateLte: at,
	}); err != nil {
		t.Fatal(err)
	}
	utc := []string{"2026-12-01T00:00:00Z"}
	want := url.Values{
		"run_type":      {"manual", "asset_triggered"},
		"run_after_gte": utc, "run_after_lte": utc, "logical_date_gte": utc, "logical_date_lte": utc,
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("query=%v, want %v", got, want)
	}
}
