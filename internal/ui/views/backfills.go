package views

import (
	"fmt"
	"strings"
	"time"

	"github.com/rivo/tview"
	"github.com/yjinheon/lazyflow/internal/ui/theme"
	"github.com/yjinheon/lazyflow/pkg/airflow/models"
)

// BackfillsView is the "backfills" tab: either a list of backfills (Table) with
// the selected one's detail (TextView), or a calendar of the DAG's runs.
type BackfillsView struct {
	*tview.Pages
	calendar   *CalendarView
	list       *tview.Table
	detail     *tview.TextView
	backfills  []models.Backfill
	onSelected func(id int)
}

func NewBackfillsView() *BackfillsView {
	v := &BackfillsView{
		Pages:    tview.NewPages(),
		calendar: NewCalendarView(),
		list:     tview.NewTable(),
		detail:   tview.NewTextView(),
	}
	v.list.SetBorders(false).SetSelectable(true, false).SetFixed(1, 0)
	v.list.SetBorder(true).SetTitle(" Backfills ")
	v.detail.SetBorder(true).SetTitle(" Detail ")
	v.detail.SetDynamicColors(true).SetScrollable(true)
	v.AddPage(backfillPageList, tview.NewFlex().AddItem(v.list, 0, 1, true).AddItem(v.detail, 0, 1, false), true, true)
	v.AddPage(backfillPageCalendar, v.calendar, true, false)
	v.list.SetSelectionChangedFunc(func(row, _ int) {
		idx := row - 1 // header offset
		if idx < 0 || idx >= len(v.backfills) {
			return
		}
		if v.onSelected != nil {
			v.onSelected(v.backfills[idx].ID)
		}
	})
	return v
}

const (
	backfillPageList     = "list"
	backfillPageCalendar = "calendar"
)

// SetCalendarMode switches between the calendar and the list.
func (v *BackfillsView) SetCalendarMode(on bool) {
	if on {
		v.SwitchToPage(backfillPageCalendar)
		return
	}
	v.SwitchToPage(backfillPageList)
}

func (v *BackfillsView) IsCalendarMode() bool {
	name, _ := v.GetFrontPage()
	return name == backfillPageCalendar
}

func (v *BackfillsView) Calendar() *CalendarView { return v.calendar }

// noBackfill is reported when the list has nothing to select.
const noBackfill = -1

// SetOnSelected registers a callback that receives the id under the cursor, or
// noBackfill when the list is empty.
func (v *BackfillsView) SetOnSelected(fn func(id int)) { v.onSelected = fn }

// UpdateList re-renders the list table.
func (v *BackfillsView) UpdateList(bfs []models.Backfill) {
	selected := noBackfill
	if row, _ := v.list.GetSelection(); row > 0 && row <= len(v.backfills) {
		selected = v.backfills[row-1].ID
	}
	v.backfills = bfs
	v.list.Clear()
	headers := []string{"ID", "DAG", "State", "Range", "Progress", "Created"}
	for c, h := range headers {
		v.list.SetCell(0, c, tview.NewTableCell("[::b]"+h).SetSelectable(false))
	}
	for i, bf := range bfs {
		row := i + 1
		stateColorHex := theme.GanttMarkupColor(stateTokenForBackfill(bf.State()))
		cells := []string{
			fmt.Sprintf("%d", bf.ID),
			truncate(bf.DagId, 12),
			fmt.Sprintf("[%s]%s[-]", stateColorHex, bf.State()),
			fmt.Sprintf("%s -> %s", bf.FromDate.Format("2006-01-02"), bf.ToDate.Format("2006-01-02")),
			fmt.Sprintf("%d/%d", bf.CompletedRuns, bf.TotalRuns),
			ago(bf.CreatedAt),
		}
		for c, s := range cells {
			v.list.SetCell(row, c, tview.NewTableCell(s))
		}
	}

	if len(bfs) == 0 {
		v.list.SetSelectable(false, false) // see DagListView.setup: header-only loop
		setEmptyHint(v.list, "No backfills for this DAG. Press b to create one, or g for a calendar.")
		if v.onSelected != nil {
			v.onSelected(noBackfill)
		}
		return
	}
	// Select reports the row even when the cursor has not moved, so the first
	// backfill can be acted on without pressing an arrow key.
	v.list.SetSelectable(true, false)
	cursor := 1
	for i, bf := range bfs {
		if bf.ID == selected {
			cursor = i + 1
		}
	}
	v.list.Select(cursor, 0)
}

// UpdateDetail re-renders the right-hand pane for the currently selected
// backfill. Pass nil to clear.
func (v *BackfillsView) UpdateDetail(bf *models.Backfill) {
	if bf == nil {
		v.detail.SetText("[gray]No backfill selected.")
		return
	}
	pct := 0
	if bf.TotalRuns > 0 {
		pct = bf.CompletedRuns * 100 / bf.TotalRuns
	}
	bar := renderProgressBar(bf, 20)

	var b strings.Builder
	fmt.Fprintf(&b, "[::b]Backfill #%d[::-]  [gray]%s[-]\n", bf.ID, bf.DagId)
	fmt.Fprintf(&b, "Range:           %s -> %s\n", bf.FromDate.Format("2006-01-02"), bf.ToDate.Format("2006-01-02"))
	fmt.Fprintf(&b, "MaxActiveRuns:   %d\n", bf.MaxActiveRuns)
	fmt.Fprintf(&b, "ReprocessBeh.:   %s\n", bf.ReprocessBehavior)
	fmt.Fprintf(&b, "State:           [%s]%s[-]\n", theme.GanttMarkupColor(stateTokenForBackfill(bf.State())), bf.State())
	fmt.Fprintf(&b, "\nProgress: %s %d%% (%d/%d)\n", bar, pct, bf.CompletedRuns, bf.TotalRuns)
	fmt.Fprintf(&b, "\n[gray]Actions: [c]ancel  [p]ause  [u]npause[-]\n")
	v.detail.SetText(b.String())
}

// List returns the inner table (so keybindings can focus it).
func (v *BackfillsView) List() *tview.Table { return v.list }

// Root for layout registration.
func (v *BackfillsView) Root() tview.Primitive { return v.Pages }

// ---------- helpers ----------

func stateTokenForBackfill(state string) string {
	switch state {
	case "running":
		return "running"
	case "paused":
		return "queued" // amber-ish from theme; visually distinct from green
	case "completed":
		return "success"
	default:
		return "skipped"
	}
}

func ago(t time.Time) string {
	if t.IsZero() {
		return "-"
	}
	d := time.Since(t)
	switch {
	case d < time.Minute:
		return fmt.Sprintf("%ds ago", int(d.Seconds()))
	case d < time.Hour:
		return fmt.Sprintf("%dm ago", int(d.Minutes()))
	case d < 24*time.Hour:
		return fmt.Sprintf("%dh ago", int(d.Hours()))
	default:
		return fmt.Sprintf("%dd ago", int(d.Hours()/24))
	}
}

func renderProgressBar(bf *models.Backfill, width int) string {
	if bf.TotalRuns == 0 {
		return strings.Repeat(string([]rune{0x2591}), width)
	}
	filled := min(bf.CompletedRuns*width/bf.TotalRuns, width)
	var b strings.Builder
	b.WriteString("[")
	b.WriteString(theme.GanttMarkupColor("success"))
	b.WriteString("]")
	b.WriteString(strings.Repeat(string([]rune{0x2588}), filled))
	b.WriteString("[-]")
	b.WriteString(strings.Repeat(string([]rune{0x2591}), width-filled))
	return b.String()
}
