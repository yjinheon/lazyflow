package layout

import (
	"fmt"
	"time"

	"github.com/gdamore/tcell/v2"
	"github.com/rivo/tview"
	"github.com/yjinheon/lazyflow/internal/ui/theme"
	"github.com/yjinheon/lazyflow/internal/ui/views"
)

type TriggerParams struct {
	LogicalDate string
	Conf        string
}

type BackfillParams struct {
	FromDate      string
	ToDate        string
	MaxActiveRuns string
	DagRunConf    string
}

func (m *MainLayout) ShowTriggerModal(dagId string, onSubmit func(TriggerParams)) {
	if dagId == "" {
		return
	}

	form := tview.NewForm()
	form.SetBorder(true).
		SetTitle(fmt.Sprintf(" Trigger DAG: %s ", dagId)).
		SetBorderColor(theme.ActiveTheme().BorderFocused)

	now := time.Now().UTC().Format(time.RFC3339)
	form.AddInputField("Logical Date", now, 40, nil, nil)
	form.AddTextArea("Conf (JSON)", "{}", 40, 4, 0, nil)

	submit := func() {
		logicalDate := form.GetFormItemByLabel("Logical Date").(*tview.InputField).GetText()
		conf := form.GetFormItemByLabel("Conf (JSON)").(*tview.TextArea).GetText()
		m.dismissModal()
		onSubmit(TriggerParams{LogicalDate: logicalDate, Conf: conf})
	}

	form.AddButton("Trigger", submit)
	form.AddButton("Cancel", func() {
		m.dismissModal()
	})

	form.SetCancelFunc(func() {
		m.dismissModal()
	})
	form.SetFocus(0)
	form.SetInputCapture(func(event *tcell.EventKey) *tcell.EventKey {
		formItem, _ := form.GetFocusedItemIndex()
		switch event.Key() {
		case tcell.KeyEsc:
			m.dismissModal()
			return nil
		case tcell.KeyCtrlJ, tcell.KeyCtrlM:
			submit()
			return nil
		case tcell.KeyEnter:
			if formItem != 1 {
				submit()
				return nil
			}
		}
		return event
	})

	m.showModal(form, 60, 14)
}

func (m *MainLayout) ShowBackfillModal(dagId string, onSubmit func(BackfillParams)) {
	if dagId == "" {
		return
	}

	form := tview.NewForm()
	form.SetBorder(true).
		SetTitle(fmt.Sprintf(" Backfill DAG: %s ", dagId)).
		SetBorderColor(theme.ActiveTheme().BorderFocused)

	yesterday := time.Now().AddDate(0, 0, -1).UTC().Format(time.RFC3339)
	now := time.Now().UTC().Format(time.RFC3339)

	form.AddInputField("From Date", yesterday, 40, nil, nil)
	form.AddInputField("To Date", now, 40, nil, nil)
	form.AddInputField("Max Active Runs", "10", 10, nil, nil)
	form.AddTextArea("Conf (JSON)", "{}", 40, 4, 0, nil)

	submit := func() {
		fromDate := form.GetFormItemByLabel("From Date").(*tview.InputField).GetText()
		toDate := form.GetFormItemByLabel("To Date").(*tview.InputField).GetText()
		maxRuns := form.GetFormItemByLabel("Max Active Runs").(*tview.InputField).GetText()
		conf := form.GetFormItemByLabel("Conf (JSON)").(*tview.TextArea).GetText()
		m.dismissModal()
		onSubmit(BackfillParams{
			FromDate:      fromDate,
			ToDate:        toDate,
			MaxActiveRuns: maxRuns,
			DagRunConf:    conf,
		})
	}

	form.AddButton("Backfill", submit)
	form.AddButton("Cancel", func() {
		m.dismissModal()
	})

	form.SetCancelFunc(func() {
		m.dismissModal()
	})
	form.SetFocus(0)
	form.SetInputCapture(func(event *tcell.EventKey) *tcell.EventKey {
		formItem, _ := form.GetFocusedItemIndex()
		switch event.Key() {
		case tcell.KeyEsc:
			m.dismissModal()
			return nil
		case tcell.KeyCtrlJ, tcell.KeyCtrlM:
			submit()
			return nil
		case tcell.KeyEnter:
			if formItem != 3 {
				submit()
				return nil
			}
		}
		return event
	})

	m.showModal(form, 60, 18)
}

func (m *MainLayout) ShowConfirmModal(title, message string, onConfirm func()) {
	modal := tview.NewModal().
		SetText(message).
		AddButtons([]string{"Confirm", "Cancel"}).
		SetDoneFunc(func(_ int, label string) {
			m.dismissModal()
			if label == "Confirm" {
				onConfirm()
			}
		})
	modal.SetTitle(title).SetBorder(true).SetBorderColor(theme.ActiveTheme().StatusPaused)
	modal.SetInputCapture(func(event *tcell.EventKey) *tcell.EventKey {
		if event.Key() == tcell.KeyEsc {
			m.dismissModal()
			return nil
		}
		return event
	})

	m.openModal(modal, modal)
}

func (m *MainLayout) ShowNotification(message string) {
	modal := tview.NewModal().
		SetText(message).
		AddButtons([]string{"OK"}).
		SetDoneFunc(func(_ int, _ string) {
			m.dismissModal()
		})

	m.openModal(modal, modal)
}

func (m *MainLayout) showModal(content tview.Primitive, width, height int) {
	m.openModal(centerPrimitive(content, width, height), content)
}

// backdrop shows the main layout behind a dialog, out of reach of the mouse.
type backdrop struct{ tview.Primitive }

func (backdrop) MouseHandler() func(tview.MouseAction, *tcell.EventMouse, func(tview.Primitive)) (bool, tview.Primitive) {
	return func(tview.MouseAction, *tcell.EventMouse, func(tview.Primitive)) (bool, tview.Primitive) {
		return false, nil
	}
}

// openModal lays a dialog over the main layout and focuses the given part of it.
func (m *MainLayout) openModal(dialog, focus tview.Primitive) {
	overlay := tview.NewPages().
		AddPage("main", backdrop{m.root}, true, true).
		AddPage("modal", dialog, true, true)
	if !m.modalOpen { // else keep the panel behind the first one
		m.modalReturn = m.app.GetFocus()
	}
	m.modalOpen = true
	m.app.SetRoot(overlay, true)
	m.app.SetFocus(focus)
}

func (m *MainLayout) dismissModal() {
	m.modalOpen = false
	m.app.SetRoot(m.root, true)
	if m.modalReturn == nil {
		m.modalReturn = m.dagList
	}
	m.app.SetFocus(m.modalReturn)
	m.modalReturn = nil
}

// ShowRerun opens the rerun dialog.
func (m *MainLayout) ShowRerun(view *views.RerunView) { m.showModal(view, 84, 24) }

// ShowText opens a dialog with plain text and returns a function to replace the
// text later. Enter and Esc close it.
func (m *MainLayout) ShowText(title, text string) (update func(string)) {
	view := tview.NewTextView().SetText(text)
	view.SetBorder(true).SetTitle(title).SetBorderColor(theme.ActiveTheme().BorderFocused)
	view.SetBorderPadding(1, 1, 2, 2)
	view.SetDoneFunc(func(tcell.Key) { m.dismissModal() })
	m.showModal(view, 90, 14)
	return func(text string) { view.SetText(text) }
}

func (m *MainLayout) IsModalVisible() bool { return m.modalOpen }

func (m *MainLayout) DismissModal() { m.dismissModal() }

// ShowBackfillCancelModal asks for confirmation, then calls onConfirm if accepted.
// In-flight runs are governed by Airflow's policy; we only stop scheduling.
func (m *MainLayout) ShowBackfillCancelModal(id int, onConfirm func()) {
	msg := fmt.Sprintf(
		"Cancel backfill #%d?\nIn-flight runs will be allowed to complete by Airflow's policy.",
		id,
	)
	m.ShowConfirmModal("Cancel Backfill", msg, onConfirm)
}
