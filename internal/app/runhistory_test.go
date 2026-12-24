package app

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/yjinheon/lazyflow/pkg/airflow/models"
)

func TestRunHistoryFetchesFinishedRunsOnce(t *testing.T) {
	end := time.Date(2026, 12, 24, 10, 0, 0, 0, time.UTC)
	state := "success"
	var asked [][]string
	h := NewRunHistory(func(_ context.Context, dagId string, runIds []string, _ int) (*models.TaskInstanceCollection, error) {
		asked = append(asked, slices.Clone(runIds))
		col := &models.TaskInstanceCollection{}
		for _, id := range runIds {
			col.TaskInstances = append(col.TaskInstances, models.TaskInstance{DagId: dagId, RunId: id, TaskId: "t", State: state})
		}
		col.TotalEntries = len(col.TaskInstances)
		return col, nil
	})
	load := func(dag string, runs ...models.DAGRun) RunInstances {
		t.Helper()
		got, partial, err := h.Load(context.Background(), dag, runs)
		if err != nil || partial {
			t.Fatalf("Load: partial=%v err=%v", partial, err)
		}
		return got
	}
	done := models.DAGRun{RunId: "done", State: "success", EndDate: end}
	live := models.DAGRun{RunId: "live", State: "running"}

	if got := load("etl", done, live); len(got["done"]) != 1 || len(got["live"]) != 1 {
		t.Fatalf("first load=%v", got)
	}
	if got := load("etl", done, live); len(got["done"]) != 1 {
		t.Fatalf("a cached run lost its instances: %v", got)
	}
	// The finished run is cleared, reruns and fails.
	state = "failed"
	done.State, done.EndDate = "failed", end.Add(time.Hour)
	if got := load("etl", done); got["done"][0].State != "failed" {
		t.Fatalf("a rerun kept its old state: %v", got)
	}
	load("other", done) // same run id, another DAG

	want := [][]string{{"done", "live"}, {"live"}, {"done"}, {"done"}}
	if !slices.EqualFunc(asked, want, slices.Equal) {
		t.Fatalf("requested %v, want %v", asked, want)
	}
}

func TestRunHistoryReportsMissingInstances(t *testing.T) {
	runs := []models.DAGRun{{RunId: "r", State: "success", EndDate: time.Now()}}
	h := NewRunHistory(func(context.Context, string, []string, int) (*models.TaskInstanceCollection, error) {
		return &models.TaskInstanceCollection{TaskInstances: make([]models.TaskInstance, 100), TotalEntries: 5000}, nil
	})
	for range 2 { // the second answer comes from memory and must still say so
		if _, partial, err := h.Load(context.Background(), "etl", runs); err != nil || !partial {
			t.Fatalf("partial=%v err=%v, want partial", partial, err)
		}
	}

	h = NewRunHistory(func(context.Context, string, []string, int) (*models.TaskInstanceCollection, error) {
		return nil, errors.New("down")
	})
	if _, _, err := h.Load(context.Background(), "etl", runs); err == nil {
		t.Fatal("a failed fetch must be reported, not shown as an empty run")
	}
}
