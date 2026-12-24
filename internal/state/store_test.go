package state

import (
	"sync/atomic"
	"testing"
	"time"

	"github.com/yjinheon/lazyflow/pkg/airflow/models"
)

func TestSetDAGRuns_notifies(t *testing.T) {
	s := NewStore()
	var got atomic.Int32
	s.Subscribe(EventDAGRunsUpdated, func(_ any) { got.Add(1) })
	s.SetDAGRuns("etl", []models.DAGRun{{}})
	if got.Load() != 1 {
		t.Fatalf("expected 1 notify, got %d", got.Load())
	}
}

func TestSetTaskInstances_notifies(t *testing.T) {
	s := NewStore()
	var got atomic.Int32
	s.Subscribe(EventTaskInstancesUpdated, func(_ any) { got.Add(1) })
	s.SetTaskInstances("etl", "run1", []models.TaskInstance{{}})
	if got.Load() != 1 {
		t.Fatalf("expected 1 notify")
	}
}

func TestSetTasks_notifies(t *testing.T) {
	s := NewStore()
	var got atomic.Int32
	s.Subscribe(EventLineageUpdated, func(_ any) { got.Add(1) })
	s.SetTasks("etl", []models.Task{{TaskId: "a"}})
	if got.Load() != 1 {
		t.Fatalf("expected 1 notify")
	}
	if tasks := s.GetTasks("etl"); len(tasks) != 1 {
		t.Fatalf("GetTasks=%+v", tasks)
	}
}

func TestBackfills_setGetSelect(t *testing.T) {
	s := NewStore()
	var bfEvt, selEvt atomic.Int32
	s.Subscribe(EventBackfillsUpdated, func(_ any) { bfEvt.Add(1) })
	s.Subscribe(EventBackfillSelected, func(_ any) { selEvt.Add(1) })

	s.SetBackfills("etl", []models.Backfill{{ID: 1}, {ID: 2}})
	if got := s.GetBackfills("etl"); len(got) != 2 {
		t.Fatalf("got=%+v", got)
	}
	if bfEvt.Load() != 1 {
		t.Fatalf("backfills notify=%d", bfEvt.Load())
	}

	s.SelectBackfill(2)
	if s.SelectedBackfill() != 2 {
		t.Fatal("select did not stick")
	}
	if selEvt.Load() != 1 {
		t.Fatal("select notify missing")
	}
}

func TestTaskAverages_notifyOnlyOnChange(t *testing.T) {
	s := NewStore()
	var got atomic.Int32
	s.Subscribe(EventTaskAveragesChanged, func(_ any) { got.Add(1) })
	for range 2 {
		s.SetTaskAverages(map[string]time.Duration{"load": time.Minute})
	}
	if got.Load() != 1 || s.GetTaskAverages()["load"] != time.Minute {
		t.Fatalf("notify=%d averages=%v", got.Load(), s.GetTaskAverages())
	}
}

func TestCriticalPath_setAndQuery(t *testing.T) {
	s := NewStore()
	var got atomic.Int32
	s.Subscribe(EventCriticalPathChanged, func(_ any) { got.Add(1) })
	s.SetCriticalPath(map[string]bool{"a": true, "b": true})
	if !s.IsOnCriticalPath("a") || s.IsOnCriticalPath("c") {
		t.Fatalf("critical path lookup wrong")
	}
	if got.Load() != 1 {
		t.Fatalf("expected 1 notify")
	}
	// Same content → no notify.
	s.SetCriticalPath(map[string]bool{"a": true, "b": true})
	if got.Load() != 1 {
		t.Fatalf("expected no notify on equal map, got %d", got.Load())
	}
	cp := s.GetCriticalPath()
	if len(cp) != 2 {
		t.Fatalf("GetCriticalPath=%+v", cp)
	}
}

func TestSetPools_notifies(t *testing.T) {
	s := NewStore()
	var got atomic.Int32
	s.Subscribe(EventPoolsUpdated, func(_ any) { got.Add(1) })
	s.SetPools([]models.Pool{{Name: "default"}})
	if got.Load() != 1 {
		t.Fatalf("expected 1 notify, got %d", got.Load())
	}
}

func TestGetPools_copyIsolation(t *testing.T) {
	s := NewStore()
	s.SetPools([]models.Pool{{Name: "default", Slots: 8}})
	out := s.GetPools()
	out[0].Slots = 999 // mutate caller copy
	if again := s.GetPools(); again[0].Slots != 8 {
		t.Fatalf("internal slice was mutated via returned copy: got %d", again[0].Slots)
	}
}
