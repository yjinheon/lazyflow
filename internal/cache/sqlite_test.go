package cache

import (
	"database/sql"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/yjinheon/lazyflow/pkg/airflow/models"
)

func newTestSQLite(t *testing.T, retention time.Duration) Cache {
	t.Helper()
	c, err := NewSQLite(filepath.Join(t.TempDir(), "cache.db"), Options{
		Retention:   retention,
		WriteBuffer: 64,
	})
	if err != nil {
		t.Fatalf("NewSQLite: %v", err)
	}
	return c
}

func TestSQLite_schemaMigration(t *testing.T) {
	c := newTestSQLite(t, 24*time.Hour)
	defer c.Close()
	sc, ok := c.(*sqliteCache)
	if !ok {
		t.Fatal("expected sqliteCache")
	}

	var name string
	if err := sc.db.QueryRow("SELECT name FROM sqlite_master WHERE type='table' AND name='dag_runs'").Scan(&name); err != nil {
		t.Fatalf("dag_runs table missing: %v", err)
	}
}

func TestSQLite_putDAGRunsHistoryUpsert(t *testing.T) {
	now := time.Now().UTC()
	path := filepath.Join(t.TempDir(), "cache.db")
	c, err := NewSQLite(path, Options{Retention: 24 * time.Hour, WriteBuffer: 16})
	if err != nil {
		t.Fatalf("NewSQLite: %v", err)
	}
	c.PutDAGRuns("etl", []models.DAGRun{
		{DagId: "etl", RunId: "r1", State: "success", RunAfter: now.Add(-time.Hour)},
		{DagId: "etl", RunId: "r2", State: "running", RunAfter: now},
	})
	c.PutDAGRuns("etl", []models.DAGRun{
		{DagId: "etl", RunId: "r2", State: "failed", RunAfter: now},
	})
	if err := c.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	reopened, err := NewSQLite(path, Options{Retention: 24 * time.Hour, WriteBuffer: 16})
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	defer reopened.Close()
	got, ok := reopened.GetDAGRunsHistory("etl", now.Add(-2*time.Hour), 10)
	if !ok || len(got) != 2 {
		t.Fatalf("got=%+v ok=%v", got, ok)
	}
	if got[0].RunId != "r2" || got[0].State != "failed" {
		t.Fatalf("newest/upsert mismatch: %+v", got[0])
	}
}

func TestSQLite_dashboardAggregates(t *testing.T) {
	now := time.Now().UTC()
	path := filepath.Join(t.TempDir(), "cache.db")
	c, err := NewSQLite(path, Options{Retention: 24 * time.Hour, WriteBuffer: 16})
	if err != nil {
		t.Fatalf("NewSQLite: %v", err)
	}
	queued := now.Add(-2 * time.Minute)
	start := now.Add(-time.Minute)
	end := now
	c.PutDAGRuns("etl", []models.DAGRun{
		{DagId: "etl", RunId: "r1", State: "failed", RunAfter: now, StartDate: start, EndDate: end},
	})
	c.PutTaskInstances("etl", "r1", []models.TaskInstance{
		{DagId: "etl", RunId: "r1", TaskId: "extract", State: "failed", QueuedDttm: &queued, StartDate: &start, EndDate: &end, TryNumber: 2},
	})
	if err := c.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	reopened, err := NewSQLite(path, Options{Retention: 24 * time.Hour, WriteBuffer: 16})
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	defer reopened.Close()
	tasks, ok := reopened.GetTaskInstancesHistory("etl", now.Add(-time.Hour), 10)
	if !ok || len(tasks) != 1 || tasks[0].Duration != 60 {
		t.Fatalf("tasks=%+v ok=%v", tasks, ok)
	}
	rows, ok := reopened.GetDagDashboardRows(now.Add(-time.Hour), 10)
	if !ok || len(rows) != 1 {
		t.Fatalf("rows=%+v ok=%v", rows, ok)
	}
	if rows[0].Failed != 1 || rows[0].FailedTasks != 1 || rows[0].RetriedTasks != 1 || rows[0].AvgQueueTime != time.Minute {
		t.Fatalf("unexpected dashboard row: %+v", rows[0])
	}
}

func TestSQLite_retentionRemovesOldRows(t *testing.T) {
	now := time.Now().UTC()
	path := filepath.Join(t.TempDir(), "cache.db")
	c, err := NewSQLite(path, Options{Retention: time.Hour, WriteBuffer: 16})
	if err != nil {
		t.Fatalf("NewSQLite: %v", err)
	}
	c.PutDAGRuns("etl", []models.DAGRun{
		{DagId: "etl", RunId: "old", State: "success", RunAfter: now.Add(-2 * time.Hour)},
		{DagId: "etl", RunId: "new", State: "success", RunAfter: now},
	})
	if err := c.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	reopened, err := NewSQLite(path, Options{Retention: time.Hour, WriteBuffer: 16})
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	defer reopened.Close()
	got, ok := reopened.GetDAGRunsHistory("etl", now.Add(-3*time.Hour), 10)
	if !ok || len(got) != 1 || got[0].RunId != "new" {
		t.Fatalf("got=%+v ok=%v", got, ok)
	}
}

func TestSQLite_concurrentPutCloseDrains(t *testing.T) {
	path := filepath.Join(t.TempDir(), "cache.db")
	c, err := NewSQLite(path, Options{Retention: 24 * time.Hour, WriteBuffer: 256})
	if err != nil {
		t.Fatalf("NewSQLite: %v", err)
	}
	now := time.Now().UTC()
	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			c.PutDAGRuns("etl", []models.DAGRun{{DagId: "etl", RunId: string(rune('a' + i)), State: "success", RunAfter: now.Add(time.Duration(i) * time.Second)}})
		}(i)
	}
	wg.Wait()
	if err := c.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	reopened, err := NewSQLite(path, Options{Retention: 24 * time.Hour, WriteBuffer: 16})
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	defer reopened.Close()
	got, ok := reopened.GetDAGRunsHistory("etl", now.Add(-time.Hour), 100)
	if !ok || len(got) != 20 {
		t.Fatalf("got len=%d ok=%v", len(got), ok)
	}
}

// Mapped task instances share a task_id, so map_index must be part of the key.
func TestTaskInstances_keepEveryMapIndex(t *testing.T) {
	start := time.Now().Add(-time.Minute)
	mapped := []models.TaskInstance{
		{DagId: "etl", RunId: "r1", TaskId: "collect", MapIndex: 0, State: "success", StartDate: &start},
		{DagId: "etl", RunId: "r1", TaskId: "collect", MapIndex: 1, State: "failed", StartDate: &start},
	}
	for name, c := range map[string]Cache{"sqlite": newTestSQLite(t, 24*time.Hour), "memory": NewMemory(time.Minute)} {
		t.Run(name, func(t *testing.T) {
			defer c.Close()
			c.PutTaskInstances("etl", "r1", []models.TaskInstance{ // not expanded yet
				{DagId: "etl", RunId: "r1", TaskId: "collect", MapIndex: -1, StartDate: &start},
			})
			c.PutTaskInstances("etl", "r1", mapped)
			deadline := time.Now().Add(2 * time.Second)
			for {
				got, _ := c.GetTaskInstancesHistory("etl", time.Now().Add(-time.Hour), 10)
				if len(got) == 2 && got[0].MapIndex != got[1].MapIndex {
					return
				}
				if time.Now().After(deadline) {
					t.Fatalf("got=%+v, want both map indexes", got)
				}
				time.Sleep(10 * time.Millisecond)
			}
		})
	}
}

// A v1 cache keyed task instances without map_index; its rows must survive.
func TestSQLite_migratesV1TaskInstances(t *testing.T) {
	path := filepath.Join(t.TempDir(), "cache.db")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`
CREATE TABLE task_instances (
  dag_id TEXT NOT NULL, run_id TEXT NOT NULL, task_id TEXT NOT NULL, state TEXT NOT NULL,
  start_date TEXT, end_date TEXT, queued_at TEXT,
  duration_ms INTEGER NOT NULL DEFAULT 0, queue_ms INTEGER NOT NULL DEFAULT 0, try_number INTEGER NOT NULL DEFAULT 0,
  operator TEXT, pool TEXT, queue TEXT, hostname TEXT, updated_at TEXT NOT NULL, raw_json TEXT NOT NULL,
  PRIMARY KEY (dag_id, run_id, task_id)
);
CREATE INDEX idx_task_instances_run ON task_instances (dag_id, run_id);
INSERT INTO task_instances (dag_id, run_id, task_id, state, start_date, updated_at, raw_json)
VALUES ('etl', 'r1', 'load', 'success', ?, ?, '{}');`, formatTime(time.Now()), formatTime(time.Now())); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	for range 2 { // reopening an already migrated cache is a no-op
		c, err := NewSQLite(path, Options{Retention: 24 * time.Hour})
		if err != nil {
			t.Fatalf("NewSQLite: %v", err)
		}
		got, ok := c.GetTaskInstancesHistory("etl", time.Now().Add(-time.Hour), 10)
		if !ok || len(got) != 1 || got[0].TaskId != "load" || got[0].MapIndex != -1 {
			t.Fatalf("migrated rows=%+v", got)
		}
		var indexes int
		if err := c.(*sqliteCache).db.QueryRow(
			`SELECT COUNT(*) FROM sqlite_master WHERE type = 'index' AND tbl_name = 'task_instances' AND name LIKE 'idx_%'`,
		).Scan(&indexes); err != nil || indexes != 2 {
			t.Fatalf("indexes=%d err=%v, want both rebuilt", indexes, err)
		}
		if err := c.Close(); err != nil {
			t.Fatal(err)
		}
	}
}
