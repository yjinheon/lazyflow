package views

import (
	"fmt"

	"github.com/rivo/tview"
	"github.com/yjinheon/lazyflow/internal/ui/theme"
	"github.com/yjinheon/lazyflow/pkg/airflow/models"
)

type ConnectionsView struct {
	*tview.Table
	conns []models.Connection
}

var connectionHeaders = []string{"Conn ID", "Type", "Host", "Port", "Schema", "Login"}

func NewConnectionsView() *ConnectionsView {
	v := &ConnectionsView{
		Table: tview.NewTable(),
	}
	v.SetBorder(true).SetTitle(" Connections ")
	// See RunsView.setup: start non-selectable to avoid tview Table's
	// infinite-loop on Down arrow when no data rows exist.
	v.SetSelectable(false, false).SetFixed(1, 0)
	v.renderHeaders()
	return v
}

func (v *ConnectionsView) renderHeaders() {
	for i, h := range connectionHeaders {
		cell := tview.NewTableCell(h).
			SetTextColor(theme.ActiveTheme().TableHeaderText).
			SetSelectable(false)
		v.SetCell(0, i, cell)
	}
}

func (v *ConnectionsView) Update(conns []models.Connection) {
	v.conns = conns
	v.Clear()
	v.renderHeaders()
	if len(conns) == 0 {
		v.SetSelectable(false, false)
		setEmptyHint(v.Table, "No connections defined in this Airflow instance.")
		return
	}
	showRows(v.Table)

	for i, c := range conns {
		row := i + 1
		v.SetCell(row, 0, tview.NewTableCell(c.ConnId).SetTextColor(theme.ActiveTheme().PrimaryText).SetExpansion(1))
		v.SetCell(row, 1, tview.NewTableCell(c.ConnType).SetTextColor(theme.ActiveTheme().SectionHeader))
		v.SetCell(row, 2, tview.NewTableCell(c.Host).SetTextColor(theme.ActiveTheme().PrimaryText))
		v.SetCell(row, 3, tview.NewTableCell(fmt.Sprintf("%d", c.Port)).SetTextColor(theme.ActiveTheme().PrimaryText))
		v.SetCell(row, 4, tview.NewTableCell(c.Schema).SetTextColor(theme.ActiveTheme().PrimaryText))
		v.SetCell(row, 5, tview.NewTableCell(c.Login).SetTextColor(theme.ActiveTheme().PrimaryText))
	}
}

// CopyText returns the whole table. Like the screen, it has no passwords.
func (v *ConnectionsView) CopyText() string {
	var rows [][]string
	for _, c := range v.conns {
		rows = append(rows, []string{c.ConnId, c.ConnType, c.Host, fmt.Sprint(c.Port), c.Schema, c.Login})
	}
	return tsv(connectionHeaders, rows)
}

func (v *ConnectionsView) Root() *tview.Table {
	return v.Table
}
