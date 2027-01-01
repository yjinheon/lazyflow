package views

import (
	"fmt"

	"github.com/rivo/tview"
	"github.com/yjinheon/lazyflow/internal/ui/theme"
	"github.com/yjinheon/lazyflow/pkg/airflow/models"
)

type ConfigView struct {
	*tview.Table
	config *models.AirflowConfigResponse
}

var configHeaders = []string{"Section", "Key", "Value"}

func NewConfigView() *ConfigView {
	v := &ConfigView{
		Table: tview.NewTable(),
	}
	v.SetBorder(true).SetTitle(" Airflow Config ")
	// See RunsView.setup: start non-selectable to avoid tview Table's
	// infinite-loop on Down arrow when no data rows exist.
	v.SetSelectable(false, false).SetFixed(1, 0)
	v.renderHeaders()
	return v
}

func (v *ConfigView) renderHeaders() {
	for i, h := range configHeaders {
		cell := tview.NewTableCell(h).
			SetTextColor(theme.ActiveTheme().TableHeaderText).
			SetSelectable(false)
		v.SetCell(0, i, cell)
	}
}

func (v *ConfigView) Update(cfg *models.AirflowConfigResponse) {
	v.config = cfg
	v.Clear()
	v.renderHeaders()
	v.SetSelectable(false, false)

	if cfg == nil {
		setEmptyHint(v.Table, "Airflow config not loaded — the API may hide it (expose_config).")
		return
	}

	row := 1
	for _, section := range cfg.Sections {
		for _, opt := range section.Options {
			v.SetCell(row, 0, tview.NewTableCell(section.Section).SetTextColor(theme.ActiveTheme().SectionHeader))
			v.SetCell(row, 1, tview.NewTableCell(opt.Key).SetTextColor(theme.ActiveTheme().PrimaryText))
			v.SetCell(row, 2, tview.NewTableCell(fmt.Sprintf("%.80s", opt.Value)).SetTextColor(theme.ActiveTheme().PrimaryText))
			row++
		}
	}
	if row > 1 {
		showRows(v.Table)
	}
}

// CopyText returns the whole table, with the values the screen cuts off.
func (v *ConfigView) CopyText() string {
	if v.config == nil {
		return ""
	}
	var rows [][]string
	for _, section := range v.config.Sections {
		for _, opt := range section.Options {
			rows = append(rows, []string{section.Section, opt.Key, fmt.Sprint(opt.Value)})
		}
	}
	return tsv(configHeaders, rows)
}

func (v *ConfigView) Root() *tview.Table {
	return v.Table
}
