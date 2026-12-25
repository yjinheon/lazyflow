package views

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/gdamore/tcell/v2"
	"github.com/rivo/tview"
	"github.com/yjinheon/lazyflow/internal/metrics"
	"github.com/yjinheon/lazyflow/internal/ui/theme"
	"github.com/yjinheon/lazyflow/pkg/airflow/models"
)

// CalendarView shows for every date whether a DAG has a run, one row a week. The
// cursor is a date, not a cell, so it survives reloads and page changes.
type CalendarView struct {
	*tview.Flex
	header *tview.TextView
	table  *tview.Table
	detail *tview.TextView

	page     metrics.CalendarPage
	data     metrics.CalendarData
	loaded   bool
	message  string // shown instead of the calendar until it is loaded
	stale    string // why the last reload failed
	cursor   time.Time
	mark     time.Time // other end of the selected range; zero if there is none
	onOpen   func(run models.DAGRun)
	onChange func()
}

func NewCalendarView() *CalendarView {
	v := &CalendarView{
		Flex:   tview.NewFlex().SetDirection(tview.FlexRow),
		header: tview.NewTextView().SetDynamicColors(true).SetWrap(false),
		table:  tview.NewTable().SetFixed(1, 0),
		detail: tview.NewTextView().SetDynamicColors(true).SetWrap(false),
	}
	v.SetBorder(true).SetTitle(" Calendar ")
	v.detail.SetBorderPadding(0, 0, 2, 0)
	v.table.SetInputCapture(v.handle)
	v.table.SetMouseCapture(v.click)
	v.table.SetDrawFunc(v.scrollToCursor)
	body := tview.NewFlex().
		AddItem(v.table, 7+7*calendarCell, 0, true).
		AddItem(v.detail, 0, 1, false)
	v.AddItem(v.header, 2, 0, false).AddItem(body, 0, 1, true)
	return v
}

const calendarCell = 8 // width of a day, the gap to the next one included

// scrollToCursor keeps the cursor's week in sight when not all of them fit. The
// table cannot do it, having no cursor of its own.
func (v *CalendarView) scrollToCursor(_ tcell.Screen, x, y, width, height int) (int, int, int, int) {
	if v.loaded {
		week := int(v.cursor.Sub(v.data.First).Hours() / (24 * 7))
		offset, _ := v.table.GetOffset()
		offset = min(max(offset, week-(height-2)), week) // the header takes a line
		v.table.SetOffset(offset, 0)
	}
	return x, y, width, height
}

// SetOnOpen registers a callback for Enter on a date with a run.
func (v *CalendarView) SetOnOpen(fn func(run models.DAGRun)) { v.onOpen = fn }

// Page returns what the view shows or waits for.
func (v *CalendarView) Page() metrics.CalendarPage { return v.page }

// SetDAG starts over with another DAG, dropping everything about the last one.
func (v *CalendarView) SetDAG(dagId string) {
	v.page = metrics.CalendarPage{DagId: dagId}
	v.data, v.loaded, v.stale = metrics.CalendarData{}, false, ""
	v.cursor, v.mark = time.Time{}, time.Time{}
	v.message = "Loading calendar..."
	if dagId == "" {
		v.message = "Select a DAG to see its calendar."
	}
	v.render()
}

// Turn moves to an older (-1) or newer (+1) page. The caller must load it. It drops
// the selected range, whose other end would be out of sight.
func (v *CalendarView) Turn(delta int) (turned bool) {
	back := max(v.page.Back-delta, 0)
	if back == v.page.Back || !v.loaded && v.stale == "" {
		return false
	}
	if !v.cursor.IsZero() {
		v.cursor = v.cursor.AddDate(0, 0, -7*metrics.CalendarWeeks*(back-v.page.Back))
	}
	v.mark = time.Time{}
	v.page.Back = back
	v.loaded, v.stale, v.message = false, "", "Loading calendar..."
	v.render()
	return true
}

// Update shows a loaded page. One that is no longer wanted is dropped.
func (v *CalendarView) Update(data metrics.CalendarData) {
	if data.CalendarPage != v.page {
		return
	}
	v.data, v.loaded, v.stale = data, true, ""
	if v.cursor.IsZero() {
		v.cursor = data.Today
	}
	v.moveTo(v.cursor)
}

// SetError reports a failed load of a page. A calendar already shown stays.
func (v *CalendarView) SetError(page metrics.CalendarPage, msg string) {
	if page != v.page {
		return
	}
	v.stale, v.message = msg, "Calendar unavailable: "+msg
	v.render()
}

// Run finds a run on the current page.
func (v *CalendarView) Run(dagId, runId string) (models.DAGRun, bool) {
	if dagId == v.data.DagId {
		for _, slots := range v.data.Days {
			for _, s := range slots {
				if s.Run != nil && s.Run.RunId == runId {
					return *s.Run, true
				}
			}
		}
	}
	return models.DAGRun{}, false
}

// Selection returns the dates to backfill, the first and the last one included,
// and the state of the runs in between that most needs attention.
func (v *CalendarView) Selection() (from, to time.Time, state string, ok bool) {
	if !v.loaded {
		return from, to, "", false
	}
	from, to = v.selected()
	state, _ = metrics.WorstState(v.slots(from, to))
	return from, to, state, true
}

func (v *CalendarView) selected() (from, to time.Time) {
	switch {
	case v.mark.IsZero():
		return v.cursor, v.cursor
	case v.mark.After(v.cursor):
		return v.cursor, v.mark
	}
	return v.mark, v.cursor
}

func (v *CalendarView) slots(from, to time.Time) []metrics.Slot {
	var out []metrics.Slot
	for d := from; !d.After(to); d = d.AddDate(0, 0, 1) {
		out = append(out, v.data.Days[d]...)
	}
	return out
}

// ClearRange drops the selected range and reports whether there was one.
func (v *CalendarView) ClearRange() bool {
	had := !v.mark.IsZero()
	v.mark = time.Time{}
	v.render()
	return had
}

func (v *CalendarView) lastDay() time.Time {
	if end := v.data.First.AddDate(0, 0, 7*metrics.CalendarWeeks-1); end.Before(v.data.Today) {
		return end
	}
	return v.data.Today
}

func (v *CalendarView) moveTo(day time.Time) {
	if day.Before(v.data.First) {
		day = v.data.First
	}
	if last := v.lastDay(); day.After(last) {
		day = last
	}
	v.cursor = day
	v.render()
}

func (v *CalendarView) handle(event *tcell.EventKey) *tcell.EventKey {
	if !v.loaded {
		return nil
	}
	key := event.Key()
	if key == tcell.KeyRune {
		key = map[rune]tcell.Key{
			'h': tcell.KeyLeft, 'j': tcell.KeyDown, 'k': tcell.KeyUp, 'l': tcell.KeyRight, 'G': tcell.KeyEnd,
		}[event.Rune()]
	}
	days, ok := map[tcell.Key]int{
		tcell.KeyLeft: -1, tcell.KeyRight: 1, tcell.KeyUp: -7, tcell.KeyDown: 7,
		tcell.KeyPgUp: -28, tcell.KeyPgDn: 28,
	}[key]
	switch {
	case ok:
		// Up and down keep to their weekday: no move rather than a shorter one.
		if to := v.cursor.AddDate(0, 0, days); days*days == 1 || !to.Before(v.data.First) && !to.After(v.lastDay()) {
			v.moveTo(to)
		}
	case key == tcell.KeyHome:
		v.moveTo(v.data.First)
	case key == tcell.KeyEnd:
		v.moveTo(v.lastDay())
	case key == tcell.KeyEnter:
		if run, ok := v.RunUnderCursor(); ok && v.onOpen != nil {
			v.onOpen(run)
		}
	case event.Rune() == 'v':
		if !v.ClearRange() {
			v.mark = v.cursor
			v.render()
		}
	}
	return nil // the table has no cursor of its own
}

// RunUnderCursor returns the run of the date that most needs attention.
func (v *CalendarView) RunUnderCursor() (models.DAGRun, bool) {
	slots := v.data.Days[v.cursor]
	state, _ := metrics.WorstState(slices.DeleteFunc(slices.Clone(slots), func(s metrics.Slot) bool { return s.Run == nil }))
	for _, s := range slots {
		if s.Run == nil {
			continue
		}
		if st, _ := metrics.WorstState([]metrics.Slot{s}); st == state {
			return *s.Run, true
		}
	}
	return models.DAGRun{}, false
}

func (v *CalendarView) click(action tview.MouseAction, event *tcell.EventMouse) (tview.MouseAction, *tcell.EventMouse) {
	if action == tview.MouseLeftClick && v.loaded {
		row, col := v.table.CellAt(event.Position())
		day := v.data.First.AddDate(0, 0, 7*(row-1)+col-1)
		if row >= 1 && row <= metrics.CalendarWeeks && col >= 1 && col <= 7 && !day.After(v.lastDay()) {
			v.moveTo(day)
		}
	}
	return action, event
}

func dayMark(state string) (mark string, color tcell.Color) {
	th := theme.ActiveTheme()
	switch state {
	case "success":
		return "●", th.StatusSuccess
	case "failed":
		return "✗", th.StatusFailed
	case "running":
		return "▶", th.StatusRunning
	case metrics.StateMissing:
		return "○", th.StatusPaused
	}
	return " ", th.MutedText
}

func (v *CalendarView) render() {
	th := theme.ActiveTheme()
	v.table.Clear()
	v.detail.Clear()
	v.renderHeader()
	if !v.loaded {
		v.table.SetCell(0, 0, tview.NewTableCell(""))
		v.detail.SetText("[gray]" + tview.Escape(v.message) + "[-]")
		return
	}

	for i, name := range []string{"Mon", "Tue", "Wed", "Thu", "Fri", "Sat", "Sun"} {
		v.table.SetCell(0, i+1, tview.NewTableCell(name).SetTextColor(th.TableHeaderText))
	}
	from, to := v.selected()
	last := v.lastDay()
	for week := range metrics.CalendarWeeks {
		monday := v.data.First.AddDate(0, 0, 7*week)
		v.table.SetCell(week+1, 0, tview.NewTableCell(monday.Format("Jan 02")).SetTextColor(th.MutedText))
		for i := range 7 {
			day := monday.AddDate(0, 0, i)
			if day.After(last) {
				break
			}
			state, count := metrics.WorstState(v.data.Days[day])
			mark, color := dayMark(state)
			text := fmt.Sprintf("%2d %s", day.Day(), mark)
			if len(v.data.Days[day]) > 1 {
				text += fmt.Sprint(count)
			}
			cell := tview.NewTableCell(fmt.Sprintf("%-*s", calendarCell-1, text)).SetTextColor(color)
			switch {
			case day.Equal(v.cursor):
				cell.SetBackgroundColor(th.TableSelected).SetAttributes(tcell.AttrBold | tcell.AttrUnderline)
			case !day.Before(from) && !day.After(to):
				cell.SetBackgroundColor(th.TableSelected)
			}
			v.table.SetCell(week+1, i+1, cell)
		}
	}
	v.renderDetail(from, to)
}

func (v *CalendarView) renderHeader() {
	if !v.loaded {
		v.header.SetText(" " + tview.Escape(v.page.DagId))
		return
	}
	var b strings.Builder
	fmt.Fprintf(&b, " [::b]%s[::-]  %s - %s  [gray]%s[-]  ", tview.Escape(v.page.DagId),
		v.data.First.Format("2006-01-02"), v.lastDay().Format("2006-01-02"), v.data.Today.In(v.data.Zone).Format("MST"))
	for _, state := range []string{"success", "failed", "running", metrics.StateMissing} {
		mark, color := dayMark(state)
		fmt.Fprintf(&b, " [%s]%s[-] %s", theme.MarkupHex(color), mark, state)
	}
	b.WriteString("\n")
	switch {
	case v.stale != "":
		fmt.Fprintf(&b, " [yellow]out of date: %s[-]", tview.Escape(v.stale))
	case v.data.Truncated:
		b.WriteString(" [yellow]too many runs: only the newest are shown[-]")
	case v.data.NoMissing != "":
		fmt.Fprintf(&b, " [yellow]missing dates unknown: %s[-]", tview.Escape(v.data.NoMissing))
	}
	v.header.SetText(b.String())
}

func (v *CalendarView) renderDetail(from, to time.Time) {
	var b strings.Builder
	fmt.Fprintf(&b, "[::b]%s[::-]", from.Format("Mon 2006-01-02"))
	if !from.Equal(to) {
		fmt.Fprintf(&b, " [::b]to %s[::-]", to.Format("Mon 2006-01-02"))
	}
	slots := v.slots(from, to)
	counts := map[string]int{}
	for _, s := range slots {
		counts[s.State()]++
	}
	b.WriteString("\n")
	for _, state := range []string{"success", "failed", "running", "queued", metrics.StateMissing} {
		if counts[state] > 0 {
			fmt.Fprintf(&b, "%d %s  ", counts[state], state)
		}
	}
	if len(slots) == 0 {
		b.WriteString("[gray]no runs[-]")
	}
	b.WriteString("\n[gray]b backfill  v select a range  Enter open the run[-]\n\n")
	for _, s := range slots {
		state, _ := metrics.WorstState([]metrics.Slot{s})
		mark, color := dayMark(state)
		fmt.Fprintf(&b, "[%s]%s %-8s[-] %s", theme.MarkupHex(color), mark, s.State(), tview.Escape(s.Label))
		if s.Run != nil && s.Run.RunId != s.Label {
			fmt.Fprintf(&b, "  [gray]%s[-]", tview.Escape(s.Run.RunId))
		}
		b.WriteString("\n")
	}
	v.detail.SetText(b.String()).ScrollToBeginning()
}
