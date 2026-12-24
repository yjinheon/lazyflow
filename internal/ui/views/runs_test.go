package views

import (
	"strings"
	"testing"
	"time"

	"github.com/yjinheon/lazyflow/pkg/airflow/models"
)

func TestRunsViewStateFilter(t *testing.T) {
	now := time.Date(2026, 6, 10, 0, 0, 0, 0, time.UTC)
	since := now.Add(-7 * 24 * time.Hour)
	runs := []models.DAGRun{
		{RunId: "s1", State: "success", RunAfter: now.Add(-time.Hour)},
		{RunId: "s_old", State: "success", RunAfter: now.Add(-30 * 24 * time.Hour)}, // outside window
		{RunId: "f1", State: "failed", RunAfter: now.Add(-2 * time.Hour)},
		{RunId: "r_old", State: "running", RunAfter: now.Add(-40 * 24 * time.Hour)}, // running ignores window
	}

	v := NewRunsView()
	v.Update(runs)
	if len(v.runs) != 4 {
		t.Fatalf("no filter: displayed = %d, want 4", len(v.runs))
	}

	v.SetStateFilter("success", since)
	if len(v.runs) != 1 || v.runs[0].RunId != "s1" {
		t.Fatalf("success+window filter = %v, want [s1]", runIDs(v.runs))
	}

	v.SetStateFilter("running", since)
	if len(v.runs) != 1 || v.runs[0].RunId != "r_old" {
		t.Fatalf("running filter should ignore window, got %v", runIDs(v.runs))
	}

	v.ClearFilter()
	if len(v.runs) != 4 {
		t.Fatalf("clear filter: displayed = %d, want 4", len(v.runs))
	}
}

// Polling adds runs on top while the user is about to press a key on one.
func TestRunsViewKeepsTheCursorOnItsRun(t *testing.T) {
	v := NewRunsView()
	r1, r2, r3 := models.DAGRun{RunId: "r1", State: "failed"}, models.DAGRun{RunId: "r2", State: "failed"}, models.DAGRun{RunId: "r3"}
	at := func(want string) {
		t.Helper()
		if got, ok := v.Selected(); !ok || got.RunId != want {
			t.Errorf("cursor on %q (%v), want %q", got.RunId, ok, want)
		}
	}
	v.Update([]models.DAGRun{r2, r1})
	at("r2")
	v.Update([]models.DAGRun{r3, r2, r1})
	at("r2")
	v.SetStateFilter("failed", time.Time{})
	at("r2")
	v.ClearFilter()
	at("r2")
	v.Update([]models.DAGRun{r1})
	at("r1")

	v.SetLoading()
	if got, ok := v.Selected(); ok {
		t.Errorf("still on %q of the previous DAG", got.RunId)
	}
	v.SetLoadError("timeout")
	if got := v.GetCell(1, 0).Text; !strings.Contains(got, "timeout") {
		t.Errorf("hint=%q", got)
	}
	v.Update([]models.DAGRun{r3, r1})
	at("r3")
	v.SetLoadError("timeout")
	at("r3")
}

func runIDs(runs []models.DAGRun) []string {
	ids := make([]string, len(runs))
	for i, r := range runs {
		ids[i] = r.RunId
	}
	return ids
}
