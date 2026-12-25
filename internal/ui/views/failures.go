package views

import (
	"fmt"
	"strings"
	"time"

	"github.com/gdamore/tcell/v2"
	"github.com/rivo/tview"
	"github.com/yjinheon/lazyflow/internal/ui/theme"
	"github.com/yjinheon/lazyflow/pkg/airflow/models"
)

var failureWindows = []time.Duration{24 * time.Hour, 7 * 24 * time.Hour}

// TryKey identifies one try of a task instance, whose log no longer changes once
// it has failed.
type TryKey struct {
	DagId, RunId, TaskId string
	MapIndex, Try        int
}

func KeyOfTry(ti models.TaskInstance) TryKey {
	return TryKey{ti.DagId, ti.RunId, ti.TaskId, ti.MapIndex, ti.TryNumber}
}

// FailuresView lists the task instances of all DAGs that are failed right now,
// newest first, each with the line that explains it. Rerunning one that then
// succeeds takes it off the list.
type FailuresView struct {
	*tview.Flex
	header *tview.TextView
	table  *tview.Table

	windowIdx  int
	loaded     bool
	failure    string // why the last load failed
	items      []models.TaskInstance
	total      int
	errors     map[TryKey]string
	dirty      bool
	onSelected func(ti models.TaskInstance)
}

func NewFailuresView() *FailuresView {
	th := theme.ActiveTheme()
	v := &FailuresView{
		Flex:   tview.NewFlex().SetDirection(tview.FlexRow),
		header: tview.NewTextView().SetDynamicColors(true),
		table:  tview.NewTable().SetFixed(1, 0),
		errors: map[TryKey]string{},
		dirty:  true,
	}
	v.SetBorder(true).SetTitle(" Failures ")
	v.table.SetSelectedStyle(tcell.StyleDefault.
		Background(th.TableSelected).Foreground(th.PrimaryText).Attributes(tcell.AttrBold))
	v.table.SetSelectedFunc(func(int, int) {
		if ti, ok := v.Selected(); ok && v.onSelected != nil {
			v.onSelected(ti)
		}
	})
	keepFirstColumn(v.table)
	v.AddItem(v.header, 2, 0, false).AddItem(v.table, 0, 1, true)
	return v
}

// SetOnSelected registers a callback for Enter on a failure.
func (v *FailuresView) SetOnSelected(fn func(ti models.TaskInstance)) { v.onSelected = fn }

// Selected returns the failure under the cursor.
func (v *FailuresView) Selected() (ti models.TaskInstance, ok bool) {
	row, _ := v.table.GetSelection()
	if row < 1 || row > len(v.items) {
		return ti, false
	}
	return v.items[row-1], true
}

func (v *FailuresView) Window() time.Duration { return failureWindows[v.windowIdx] }

// CycleWindow moves to a shorter (-1) or longer (+1) window, stopping at either
// end. The caller must load the new window.
func (v *FailuresView) CycleWindow(delta int) {
	v.windowIdx = min(max(v.windowIdx+delta, 0), len(failureWindows)-1)
	v.dirty = true
}

// Update replaces the failures of window; total counts those not loaded too. A
// result for a window that is no longer shown is dropped.
func (v *FailuresView) Update(window time.Duration, items []models.TaskInstance, total int) {
	if window != v.Window() {
		return
	}
	selected, had := v.Selected()
	v.items, v.total, v.loaded, v.failure, v.dirty = items, total, true, "", true

	keep := make(map[TryKey]string, len(items))
	cursor, _ := v.table.GetSelection()
	for i, ti := range items {
		key := KeyOfTry(ti)
		if text, ok := v.errors[key]; ok {
			keep[key] = text
		}
		if had && key == KeyOfTry(selected) {
			cursor = i + 1
		}
	}
	v.errors = keep
	// When the selected failure is gone the cursor stays on the same line. The
	// table is drawn anew, but Selected must be right before that.
	if len(items) > 0 {
		v.table.Select(min(max(cursor, 1), len(items)), 0)
	}
}

// SetLoadError reports a failed load; the last good list stays.
func (v *FailuresView) SetLoadError(msg string) { v.failure, v.dirty = msg, true }

// SetError fills in the line that explains a failure.
func (v *FailuresView) SetError(key TryKey, text string) { v.errors[key], v.dirty = text, true }

// ForgetErrors makes the view ask for every explanation again, for logs that
// could not be read the first time.
func (v *FailuresView) ForgetErrors() { v.errors, v.dirty = map[TryKey]string{}, true }

// Unexplained returns the failures that still lack an explanation.
func (v *FailuresView) Unexplained() []models.TaskInstance {
	var out []models.TaskInstance
	for _, ti := range v.items {
		if _, ok := v.errors[KeyOfTry(ti)]; !ok {
			out = append(out, ti)
		}
	}
	return out
}

func (v *FailuresView) Draw(screen tcell.Screen) {
	if v.dirty {
		v.dirty = false
		v.render(time.Now())
	}
	v.Flex.Draw(screen)
}

func (v *FailuresView) render(now time.Time) {
	th := theme.ActiveTheme()
	v.renderHeader()
	row, _ := v.table.GetSelection()
	v.table.Clear()
	if len(v.items) == 0 {
		v.table.SetSelectable(false, false) // see DagListView.setup: header-only loop
		hint := "Loading failures..."
		if v.failure != "" {
			hint = "Failures unavailable: " + v.failure
		} else if v.loaded {
			hint = fmt.Sprintf("No failed tasks in the last %s.", monitorWindowLabel(v.Window()))
		}
		setEmptyHint(v.table, tview.Escape(hint))
		return
	}
	v.table.SetSelectable(true, false)
	for col, h := range []string{"Ended", "DAG", "Task", "Try", "Time", "Error"} {
		v.table.SetCell(0, col, tview.NewTableCell(h).SetTextColor(th.TableHeaderText).SetSelectable(false))
	}
	for i, ti := range v.items {
		ended := "-"
		if ti.EndDate != nil {
			ended = formatDuration(now.Sub(*ti.EndDate)) + " ago"
		}
		reason, color := "...", th.MutedText
		if text, ok := v.errors[KeyOfTry(ti)]; ok {
			reason, color = text, th.StatusFailed
			if text == "" {
				reason, color = "no error in the log", th.MutedText
			}
		}
		for col, c := range []struct {
			text  string
			color tcell.Color
		}{
			{ended, th.SecondaryText},
			{truncate(ti.DagId, 28), th.PrimaryText},
			{InstanceLabel(ti), th.PrimaryText},
			{fmt.Sprint(ti.TryNumber), th.SecondaryText},
			{formatDuration(effectiveDuration(ti, now)), th.SecondaryText},
			{reason, color},
		} {
			v.table.SetCell(i+1, col, tview.NewTableCell(tview.Escape(c.text)).SetTextColor(c.color))
		}
	}
	v.table.Select(min(max(row, 1), len(v.items)), 0)
}

func (v *FailuresView) renderHeader() {
	labels := make([]string, len(failureWindows))
	for i, w := range failureWindows {
		labels[i] = "[gray]" + monitorWindowLabel(w) + "[-]"
		if i == v.windowIdx {
			labels[i] = "[blue::b]" + monitorWindowLabel(w) + "[-::-]"
		}
	}
	count := fmt.Sprintf("[red]%d failed[-]", v.total)
	if v.total > len(v.items) {
		count += fmt.Sprintf(" [yellow](newest %d shown)[-]", len(v.items))
	}
	if v.failure != "" && len(v.items) > 0 {
		count += "  [yellow]out of date: " + tview.Escape(truncate(v.failure, 60)) + "[-]"
	}
	v.header.SetText(fmt.Sprintf(" window: %s   %s   [gray]Enter log  x rerun[-]", strings.Join(labels, "  "), count))
}

// InstanceLabel names a task instance, with its index if it is mapped.
func InstanceLabel(ti models.TaskInstance) string {
	label := truncate(ti.TaskId, 34)
	if ti.MapIndex >= 0 {
		label += fmt.Sprintf(" [%d]", ti.MapIndex)
	}
	return label
}
