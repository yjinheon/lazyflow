package views

import (
	"github.com/rivo/tview"
	"github.com/yjinheon/lazyflow/internal/ui/theme"
	"github.com/yjinheon/lazyflow/pkg/airflow/models"
)

type VariablesView struct {
	*tview.Table
	vars []models.Variable
}

var variableHeaders = []string{"Key", "Value", "Description"}

func NewVariablesView() *VariablesView {
	v := &VariablesView{
		Table: tview.NewTable(),
	}
	v.SetBorder(true).SetTitle(" Variables ")
	// See RunsView.setup: start non-selectable to avoid tview Table's
	// infinite-loop on Down arrow when no data rows exist.
	v.SetSelectable(false, false).SetFixed(1, 0)
	v.renderHeaders()
	return v
}

func (v *VariablesView) renderHeaders() {
	for i, h := range variableHeaders {
		cell := tview.NewTableCell(h).
			SetTextColor(theme.ActiveTheme().TableHeaderText).
			SetSelectable(false)
		v.SetCell(0, i, cell)
	}
}

func (v *VariablesView) Update(vars []models.Variable) {
	v.vars = vars
	v.Clear()
	v.renderHeaders()
	if len(vars) == 0 {
		v.SetSelectable(false, false)
		setEmptyHint(v.Table, "No variables defined in this Airflow instance.")
		return
	}
	showRows(v.Table)

	for i, vr := range vars {
		row := i + 1
		v.SetCell(row, 0, tview.NewTableCell(vr.Key).SetTextColor(theme.ActiveTheme().PrimaryText).SetExpansion(1))
		v.SetCell(row, 1, tview.NewTableCell(vr.Value).SetTextColor(theme.ActiveTheme().PrimaryText).SetExpansion(2))
		v.SetCell(row, 2, tview.NewTableCell(vr.Description).SetTextColor(theme.ActiveTheme().MutedText))
	}
}

// CopyText returns the whole table.
func (v *VariablesView) CopyText() string {
	var rows [][]string
	for _, vr := range v.vars {
		rows = append(rows, []string{vr.Key, vr.Value, vr.Description})
	}
	return tsv(variableHeaders, rows)
}

func (v *VariablesView) Root() *tview.Table {
	return v.Table
}
