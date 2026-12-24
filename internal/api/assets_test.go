package api

import (
	"context"
	"errors"
	"net/http"
	"testing"
)

func TestAssetEvents(t *testing.T) {
	var got string
	c, srv := newTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r.URL.EscapedPath() + "?" + r.URL.RawQuery
		if r.URL.Path == "/api/v2/importErrors" {
			http.Error(w, "no", http.StatusForbidden)
			return
		}
		_, _ = w.Write([]byte(`{"asset_events":[
			{"name":"late","timestamp":"2026-12-02T00:00:00Z","source_dag_id":null,"created_dagruns":[]},
			{"name":"early","timestamp":"2026-12-01T00:00:00Z","source_dag_id":"up","created_dagruns":[{"dag_id":"d","run_id":"x","state":"failed"}]}
		],"total_entries":2}`))
	}))
	defer srv.Close()
	ctx := context.Background()

	events, err := c.GetTriggeringEvents(ctx, "etl", "asset__2026 a/b")
	if err != nil || len(events) != 2 || events[0].Name != "early" || events[0].Runs[0].RunId != "x" {
		t.Errorf("events=%+v err=%v", events, err)
	}
	if got != "/api/v2/dags/etl/dagRuns/asset__2026%20a%2Fb/upstreamAssetEvents?" {
		t.Errorf("asked %s", got)
	}
	if _, err = c.GetEventsOfRun(ctx, "etl", "r+1&x"); err != nil || got != "/api/v2/assets/events?limit=100&source_dag_id=etl&source_run_id=r%2B1%26x" {
		t.Errorf("asked %s, err=%v", got, err)
	}
	var status *StatusError
	if _, err = c.GetImportErrors(ctx); !errors.As(err, &status) || status.Code != http.StatusForbidden {
		t.Errorf("err=%v", err)
	}
}
