package layout

import (
	"errors"
	"testing"

	"github.com/gdamore/tcell/v2"
	"github.com/rivo/tview"
	"github.com/yjinheon/lazyflow/pkg/airflow/models"
)

func pressFocused(m *MainLayout, keys ...tcell.Key) {
	for _, k := range keys {
		m.overlay.InputHandler()(tcell.NewEventKey(k, 0, tcell.ModNone), func(p tview.Primitive) { m.app.SetFocus(p) })
	}
}

func TestEnterOnCancelDoesNotSubmit(t *testing.T) {
	m := NewMainLayout(tview.NewApplication())
	submitted := false
	m.ShowTriggerModal("etl", func(TriggerParams) { submitted = true })
	pressFocused(m, tcell.KeyTab, tcell.KeyTab, tcell.KeyTab, tcell.KeyEnter)
	if submitted || m.IsModalVisible() {
		t.Errorf("trigger: submitted=%v open=%v", submitted, m.IsModalVisible())
	}
	m.ShowBackfillModal("etl", BackfillParams{}, func(BackfillParams) error { submitted = true; return nil })
	pressFocused(m, tcell.KeyTab, tcell.KeyTab, tcell.KeyTab, tcell.KeyTab, tcell.KeyTab, tcell.KeyTab, tcell.KeyEnter)
	if submitted || m.IsModalVisible() {
		t.Errorf("backfill: submitted=%v open=%v", submitted, m.IsModalVisible())
	}
}

func TestBackfillFormKeepsWrongInput(t *testing.T) {
	m := NewMainLayout(tview.NewApplication())
	var got []BackfillParams
	params := BackfillParams{FromDate: "2026-12-32", ToDate: "2026-12-31", Reprocess: models.ReprocessFailed, MaxActiveRuns: "3", DagRunConf: "{}", Zone: "KST"}
	m.ShowBackfillModal("etl", params, func(p BackfillParams) error {
		if got = append(got, p); len(got) == 1 {
			return errors.New("no such date")
		}
		return nil
	})
	pressFocused(m, tcell.KeyEnter)
	if !m.IsModalVisible() {
		t.Fatal("the form closed on wrong input")
	}
	pressFocused(m, tcell.KeyBackspace2, tcell.KeyEnter)
	if m.IsModalVisible() || len(got) != 2 || got[0] != params || got[1].FromDate != "2026-12-3" {
		t.Errorf("open=%v submitted %+v", m.IsModalVisible(), got)
	}
}
