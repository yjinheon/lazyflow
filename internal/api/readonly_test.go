package api

import (
	"context"
	"errors"
	"net/http"
	"testing"

	"github.com/yjinheon/lazyflow/pkg/airflow/models"
)

// A read-only client sends previews and lists, and nothing that changes Airflow.
func TestReadOnly(t *testing.T) {
	var got []string
	c, srv := newTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = append(got, r.Method+" "+r.URL.Path)
		_, _ = w.Write([]byte(`{}`))
	}))
	defer srv.Close()
	c.readOnly = true
	ctx := context.Background()
	tis := []models.TaskInstance{{TaskId: "a", MapIndex: -1}}

	for name, write := range map[string]func() error{
		"trigger":  func() error { _, err := c.TriggerDAGRun(ctx, "etl", nil); return err },
		"pause":    func() error { return c.PauseDAG(ctx, "etl") },
		"unpause":  func() error { return c.UnpauseDAG(ctx, "etl") },
		"clear":    func() error { _, err := c.ClearTasks(ctx, "etl", "r", tis, false); return err },
		"backfill": func() error { _, err := c.CreateBackfill(ctx, models.BackfillRequest{}); return err },
		"cancel":   func() error { return c.CancelBackfill(ctx, 1) },
		"hold":     func() error { return c.PauseBackfill(ctx, 1) },
		"resume":   func() error { return c.UnpauseBackfill(ctx, 1) },
	} {
		if err := write(); !errors.Is(err, ErrReadOnly) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if len(got) != 0 {
		t.Fatalf("sent %q", got)
	}

	if _, err := c.PreviewClear(ctx, ClearRequest{DagId: "etl", RunId: "r"}); err != nil {
		t.Error(err)
	}
	if _, err := c.DryRunBackfill(ctx, models.BackfillRequest{}); err != nil {
		t.Error(err)
	}
	if len(got) != 2 {
		t.Errorf("previews sent %q", got)
	}
}
