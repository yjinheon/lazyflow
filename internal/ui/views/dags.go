package views

import (
	"fmt"
	"slices"
	"sort"
	"strings"

	"github.com/gdamore/tcell/v2"
	"github.com/rivo/tview"
	"github.com/yjinheon/lazyflow/internal/ui/theme"
	"github.com/yjinheon/lazyflow/pkg/airflow/models"
)

type DagListView struct {
	*tview.Table
	allDags     []models.DAG // unfiltered
	dags        []models.DAG // currently displayed (filtered)
	filterMode  string       // "all", "active", "paused", or latest-run state
	searchQuery string
	activeDagId string // committed via Enter; distinct from the cursor row
	lastCursor  string // see cursorDag
	onSelected  func(dagId string)
}

func NewDagListView() *DagListView {
	v := &DagListView{
		Table:      tview.NewTable(),
		filterMode: "all",
	}
	v.setup()
	return v
}

func (v *DagListView) setup() {
	v.SetBorder(true).SetTitle(v.titleText()).SetBorderColor(theme.ActiveTheme().BorderColor)
	// Selectable is toggled in render() based on whether any data rows
	// remain after filtering. With a header-only table, tview's draw-time
	// clamp pushes selectedRow out of bounds, then the next Down arrow
	// enters an infinite loop in Table.InputHandler down→backwards
	// (table.go:1428).
	v.SetSelectable(false, false)
	v.SetFixed(1, 0)
	v.SetSelectedStyle(tcell.StyleDefault.
		Background(theme.ActiveTheme().TableSelected).
		Foreground(theme.ActiveTheme().PrimaryText).
		Attributes(tcell.AttrBold))
	v.SetFocusFunc(func() { v.SetBorderColor(theme.ActiveTheme().BorderFocused) })
	v.SetBlurFunc(func() { v.SetBorderColor(theme.ActiveTheme().BorderColor) })

	v.renderHeaders()

	v.SetSelectedFunc(func(row, column int) {
		if row > 0 && row <= len(v.dags) {
			v.setActiveDag(v.dags[row-1].DagId)
			if v.onSelected != nil {
				v.onSelected(v.dags[row-1].DagId)
			}
		}
	})
}

func (v *DagListView) renderHeaders() {
	headers := []string{"DAG ID", "State", "Schedule", "Owners"}
	for i, h := range headers {
		cell := tview.NewTableCell(h).
			SetTextColor(theme.ActiveTheme().TableHeaderText).
			SetSelectable(false).
			SetAlign(tview.AlignLeft)
		v.SetCell(0, i, cell)
	}
}

func (v *DagListView) emptyHint() string {
	if v.searchQuery != "" {
		return "No DAGs match this search — press Esc then / to search again."
	}
	if v.filterMode != "all" {
		return "No DAGs in this filter — select All above or press A."
	}
	return "No DAGs loaded yet — press F5 to refresh."
}

func (v *DagListView) titleText() string {
	title := fmt.Sprintf(" DAGs <%s>", v.filterMode)
	if v.searchQuery != "" {
		title += fmt.Sprintf(" [yellow]/%s[-]", v.searchQuery)
	}
	title += " "
	return title
}

// Selected returns the DAG under the cursor, or "".
func (v *DagListView) Selected() string {
	if row, _ := v.GetSelection(); row > 0 && row <= len(v.dags) {
		return v.dags[row-1].DagId
	}
	return ""
}

func (v *DagListView) SetOnSelected(handler func(dagId string)) {
	v.onSelected = handler
}

// Choose selects dagId as if the user had pressed Enter on its row. The cursor
// follows when the row is visible under the current filter.
func (v *DagListView) Choose(dagId string) {
	if row := v.rowOf(dagId); row > 0 {
		v.Select(row, 0)
	}
	v.setActiveDag(dagId)
	if v.onSelected != nil {
		v.onSelected(dagId)
	}
}

// SetFilter changes the active filter and re-renders.
func (v *DagListView) SetFilter(mode string) {
	v.filterMode = mode
	v.narrow()
}

// Search filters the DAG list by a query string.
func (v *DagListView) Search(query string) {
	v.searchQuery = query
	v.narrow()
}

// cursorDag returns the DAG to keep the cursor on: the one under it or, while the list
// is empty, the last one that was.
func (v *DagListView) cursorDag() string {
	if dagId := v.Selected(); dagId != "" {
		v.lastCursor = dagId
	}
	return v.lastCursor
}

// narrow lists what the user asked for. The cursor stays on its DAG, or goes to the
// first one where that DAG is not listed.
func (v *DagListView) narrow() {
	want := v.cursorDag()
	v.SetTitle(v.titleText())
	v.applyFilter()
	v.Select(max(v.rowOf(want), 1), 0) // scrolls to the row, even to the same one
	v.render()
}

// Update stores new data and re-renders with current filter. The cursor stays on its
// DAG, or on its row where that DAG has left the list.
func (v *DagListView) Update(dags []models.DAG) {
	want := v.cursorDag()
	v.allDags = dags
	v.applyFilter()
	before, _ := v.GetSelection()
	row := v.rowOf(want)
	if row == 0 {
		row = max(min(before, len(v.dags)), 1)
	}
	if row != before { // Select also scrolls to the row, away from what is being read
		v.Select(row, 0)
	}
	v.render()
}

// rowOf returns the row dagId is listed on, or 0.
func (v *DagListView) rowOf(dagId string) int {
	return 1 + slices.IndexFunc(v.dags, func(d models.DAG) bool { return d.DagId == dagId })
}

func (v *DagListView) applyFilter() {
	var filtered []models.DAG
	switch v.filterMode {
	case "active":
		for _, d := range v.allDags {
			if !d.IsPaused {
				filtered = append(filtered, d)
			}
		}
	case "paused":
		for _, d := range v.allDags {
			if d.IsPaused {
				filtered = append(filtered, d)
			}
		}
	case "running", "success", "failed":
		for _, d := range v.allDags {
			if d.LastRunState == v.filterMode {
				filtered = append(filtered, d)
			}
		}
	default:
		filtered = append([]models.DAG(nil), v.allDags...)
	}

	if v.searchQuery != "" {
		q := strings.ToLower(v.searchQuery)
		var matched []models.DAG
		for _, d := range filtered {
			if strings.Contains(strings.ToLower(d.DagId), q) ||
				strings.Contains(strings.ToLower(d.DisplayName()), q) {
				matched = append(matched, d)
			}
		}
		filtered = matched
	}

	// Keep every view deterministic. In All, unpaused DAGs form the first
	// group; within each group DAG IDs are ordered case-insensitively.
	sort.SliceStable(filtered, func(i, j int) bool {
		if v.filterMode == "all" && filtered[i].IsPaused != filtered[j].IsPaused {
			return !filtered[i].IsPaused
		}
		return filtered[i].DagId < filtered[j].DagId
	})

	v.dags = filtered
}

// setActiveDag re-marks the committed row in place. It avoids Clear/SetSelectable
// because it runs inside the table's own input handler.
func (v *DagListView) setActiveDag(dagId string) {
	if v.activeDagId == dagId {
		return
	}
	v.activeDagId = dagId
	for i, d := range v.dags {
		cell := v.GetCell(i+1, 0)
		if cell == nil {
			continue
		}
		active := d.DagId == dagId
		cell.SetText(rowLabel(d.DagId, active)).SetTextColor(rowLabelColor(active))
	}
}

func (v *DagListView) render() {
	v.Clear()
	v.renderHeaders()
	if len(v.dags) == 0 {
		v.SetSelectable(false, false)
		setEmptyHint(v.Table, v.emptyHint())
		return
	}
	showRows(v.Table)

	t := theme.ActiveTheme()
	for i, dag := range v.dags {
		row := i + 1
		bg := t.PrimaryBg
		if row%2 == 0 {
			bg = t.TableRowAlt
		}

		active := dag.DagId == v.activeDagId
		v.SetCell(row, 0, tview.NewTableCell(rowLabel(dag.DagId, active)).
			SetTextColor(rowLabelColor(active)).SetExpansion(1).SetBackgroundColor(bg))

		stateStr := "Active"
		stateColor := t.StatusSuccess
		if dag.IsPaused {
			stateStr = "Paused"
			stateColor = t.MutedText
		}
		v.SetCell(row, 1, tview.NewTableCell(stateStr).SetTextColor(stateColor).SetBackgroundColor(bg))

		v.SetCell(row, 2, tview.NewTableCell(dag.Schedule()).SetTextColor(t.PrimaryText).SetBackgroundColor(bg))

		ownerStr := ""
		if len(dag.Owners) > 0 {
			ownerStr = dag.Owners[0]
		}
		v.SetCell(row, 3, tview.NewTableCell(ownerStr).SetTextColor(t.Accent).SetBackgroundColor(bg))
	}
}

func (v *DagListView) Root() *tview.Table {
	return v.Table
}
