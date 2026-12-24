package views

import (
	"testing"

	"github.com/yjinheon/lazyflow/pkg/airflow/models"
)

// Pause, unpause and cancel act on the reported id, so it must always match the
// row under the cursor, including before the first arrow key and after a poll.
func TestBackfillsViewReportsRowUnderCursor(t *testing.T) {
	v := NewBackfillsView()
	got := 0
	v.SetOnSelected(func(id int) { got = id })

	v.UpdateList([]models.Backfill{{ID: 7}})
	if got != 7 {
		t.Fatalf("single backfill: selected %d, want 7", got)
	}
	v.UpdateList([]models.Backfill{{ID: 9}, {ID: 7}}) // a newer one arrives on top
	if row, _ := v.list.GetSelection(); got != 7 || row != 2 {
		t.Fatalf("after a poll: selected %d on row %d, want 7 on row 2", got, row)
	}
	v.UpdateList(nil)
	if got != noBackfill {
		t.Fatalf("empty list: selected %d, want none", got)
	}
}
