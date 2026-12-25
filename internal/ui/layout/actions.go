package layout

import (
	"fmt"
	"slices"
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
	FromDate      string // a date or an RFC 3339 time
	ToDate        string
	Reprocess     string // one of views.ReprocessBehaviors
	MaxActiveRuns string
	DagRunConf    string
	Zone          string // names the zone of the dates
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
		formItem, button := form.GetFocusedItemIndex()
		if button >= 0 && event.Key() != tcell.KeyEsc {
			return event // Enter presses the button, which may be Cancel
		}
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

// ShowBackfillModal asks for the dates of a backfill. onSubmit takes over from the
// form, or returns what is wrong, which the form then shows.
func (m *MainLayout) ShowBackfillModal(dagId string, params BackfillParams, onSubmit func(BackfillParams) error) {
	if dagId == "" {
		return
	}

	form := tview.NewForm()
	form.SetBorder(true).
		SetTitle(fmt.Sprintf(" Backfill DAG: %s ", dagId)).
		SetBorderColor(theme.ActiveTheme().BorderFocused)

	labels := make([]string, len(views.ReprocessBehaviors))
	for i, behavior := range views.ReprocessBehaviors {
		labels[i] = views.ReprocessLabel(behavior)
	}
	from := tview.NewInputField().SetLabel(fmt.Sprintf("From Date (%s)", params.Zone)).SetText(params.FromDate).SetFieldWidth(40)
	to := tview.NewInputField().SetLabel("To Date, included").SetText(params.ToDate).SetFieldWidth(40)
	reprocess := tview.NewDropDown().SetLabel("Runs for").SetOptions(labels, nil).
		SetCurrentOption(max(slices.Index(views.ReprocessBehaviors, params.Reprocess), 0))
	maxRuns := tview.NewInputField().SetLabel("Max Active Runs").SetText(params.MaxActiveRuns).SetFieldWidth(10)
	conf := tview.NewTextArea().SetLabel("Conf (JSON)").SetSize(4, 40).SetText(params.DagRunConf, false)
	problem := tview.NewTextView().SetTextColor(theme.ActiveTheme().StatusFailed).SetSize(2, 0)
	form.AddFormItem(from).AddFormItem(to).AddFormItem(reprocess).AddFormItem(maxRuns).AddFormItem(conf)

	submit := func() {
		choice, _ := reprocess.GetCurrentOption()
		m.dismissModal() // onSubmit may open the next dialog
		err := onSubmit(BackfillParams{
			FromDate:      from.GetText(),
			ToDate:        to.GetText(),
			Reprocess:     views.ReprocessBehaviors[max(choice, 0)],
			MaxActiveRuns: maxRuns.GetText(),
			DagRunConf:    conf.GetText(),
			Zone:          params.Zone,
		})
		if err != nil {
			problem.SetText(err.Error())
			m.showBackfillForm(form, problem)
		}
	}
	form.AddButton("Preview", submit)
	form.AddButton("Cancel", m.dismissModal)
	form.SetCancelFunc(m.dismissModal)
	form.SetFocus(0)
	form.SetInputCapture(func(event *tcell.EventKey) *tcell.EventKey {
		if event.Key() != tcell.KeyEnter {
			return event
		}
		// Enter submits from the one-line fields. It opens the choices, breaks the
		// line in the text area and presses the focused button.
		if from.HasFocus() || to.HasFocus() || maxRuns.HasFocus() {
			submit()
			return nil
		}
		return event
	})
	m.showBackfillForm(form, problem)
}

func (m *MainLayout) showBackfillForm(form, problem tview.Primitive) {
	m.showModal(tview.NewFlex().SetDirection(tview.FlexRow).
		AddItem(form, 0, 1, true).
		AddItem(problem, 2, 0, false), 66, 23)
}

// ShowBackfillPreview opens the last step before a backfill is created.
func (m *MainLayout) ShowBackfillPreview(view *views.BackfillPreviewView) { m.showModal(view, 84, 26) }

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
	m.overlay = tview.NewPages().
		AddPage("main", backdrop{m.root}, true, true).
		AddPage("modal", dialog, true, true)
	if !m.modalOpen { // else keep the panel behind the first one
		m.modalReturn = m.app.GetFocus()
	}
	m.modalOpen, m.modalContent = true, focus
	m.app.SetRoot(m.overlay, true)
	m.app.SetFocus(focus)
}

func (m *MainLayout) dismissModal() {
	m.modalOpen, m.modalContent = false, nil
	m.app.SetRoot(m.root, true)
	if m.modalReturn == nil {
		m.modalReturn = m.dagList
	}
	m.app.SetFocus(m.modalReturn)
	m.modalReturn = nil
}

// ShowRerun opens the rerun dialog.
func (m *MainLayout) ShowRerun(view *views.RerunView) { m.showModal(view, 84, 24) }

// ShowAssetTrace opens the list of runs linked by assets.
func (m *MainLayout) ShowAssetTrace(view *views.AssetTraceView) {
	m.openModal(&fitted{sized: view}, view)
}

// ShowLongText opens a scrollable dialog with plain text.
func (m *MainLayout) ShowLongText(title, text string) {
	view := tview.NewTextView().SetText(text).ScrollToBeginning()
	view.SetBorder(true).SetTitle(title).SetBorderColor(theme.ActiveTheme().BorderFocused)
	view.SetBorderPadding(0, 0, 1, 1)
	view.SetDoneFunc(func(tcell.Key) { m.dismissModal() })
	m.showLarge(view)
}

// showLarge opens a dialog that takes up most of the screen, whatever its size.
func (m *MainLayout) showLarge(content tview.Primitive) {
	m.openModal(tview.NewFlex().
		AddItem(nil, 0, 1, false).
		AddItem(tview.NewFlex().SetDirection(tview.FlexRow).
			AddItem(nil, 0, 1, false).
			AddItem(content, 0, 8, true).
			AddItem(nil, 0, 1, false), 0, 12, true).
		AddItem(nil, 0, 1, false), content)
}

type sized interface {
	tview.Primitive
	Size() (width, height int)
}

// fitted centers a dialog that is as large as its content, which may still change,
// but never larger than showLarge makes one.
type fitted struct {
	sized
	x, y, width, height int // the screen
}

func (f *fitted) SetRect(x, y, width, height int) { f.x, f.y, f.width, f.height = x, y, width, height }

func (f *fitted) Draw(screen tcell.Screen) {
	width, height := f.Size()
	width, height = min(width, f.width*12/14), min(height, f.height*8/10)
	f.sized.SetRect(f.x+(f.width-width)/2, f.y+(f.height-height)/2, width, height)
	f.sized.Draw(screen)
}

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

// ModalShows reports whether p is the content of the open dialog.
func (m *MainLayout) ModalShows(p tview.Primitive) bool { return m.modalOpen && m.modalContent == p }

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
