// internal/ui/layout/layout.go
package layout

import (
	"github.com/gdamore/tcell/v2"
	"github.com/rivo/tview"
	"github.com/yjinheon/lazyflow/internal/ui/theme"
	"github.com/yjinheon/lazyflow/internal/ui/views"
)

// Layout constants define the fixed proportions of the UI
const (
	HeaderHeight       = 3
	KpiBarHeight       = 4
	TopSectionRatio    = 40
	BottomSectionRatio = 60

	DagListRatio     = 30
	DagInfoRatio     = 40
	ClusterInfoRatio = 30
)

// MainLayout manages the global grid structure
type MainLayout struct {
	app  *tview.Application
	root *tview.Flex

	header      *Header
	kpiBar      *KpiBar
	dagList     *views.DagListView
	dagInfo     *views.DagInfoView
	clusterInfo *views.ClusterInfoView
	tabBar      *TabBar
	statusBar   *StatusBar

	// Tab views
	runsView        *views.RunsView
	tasksView       *views.TasksView
	logsView        *views.LogsView
	codeView        *views.CodeView
	configView      *views.ConfigView
	connectionsView *views.ConnectionsView
	variablesView   *views.VariablesView
	monitorView     *views.MonitorView
	fleetView       *views.FleetView
	failuresView    *views.FailuresView
	monitorPages    *tview.Pages // one per MonitorPage
	lineageView     *views.LineageView
	backfillsView   *views.BackfillsView
	helpView        *views.HelpView
	modalOpen       bool
	overlay         *tview.Pages    // the open dialog over the main layout
	modalContent    tview.Primitive // what the open dialog shows
	modalReturn     tview.Primitive // focus to restore when the modal closes
	searchOpen      bool

	ganttView   *views.RunGanttView
	ganttOpen   bool
	ganttReturn tview.Primitive // focus to restore when the gantt closes

	tabContent *tview.Pages
}

func NewMainLayout(app *tview.Application) *MainLayout {
	m := &MainLayout{
		app:         app,
		header:      NewHeader(),
		kpiBar:      NewKpiBar(),
		dagList:     views.NewDagListView(),
		dagInfo:     views.NewDagInfoView(),
		clusterInfo: views.NewClusterInfoView(),
		tabBar:      NewTabBar(),
		statusBar:   NewStatusBar(),

		runsView:        views.NewRunsView(),
		tasksView:       views.NewTasksView(),
		logsView:        views.NewLogsView(),
		codeView:        views.NewCodeView(),
		configView:      views.NewConfigView(),
		connectionsView: views.NewConnectionsView(),
		variablesView:   views.NewVariablesView(),
		monitorView:     views.NewMonitorView(),
		fleetView:       views.NewFleetView(),
		failuresView:    views.NewFailuresView(),
		monitorPages:    tview.NewPages(),
		lineageView:     views.NewLineageView(),
		backfillsView:   views.NewBackfillsView(),
		helpView:        views.NewHelpView(),
		ganttView:       views.NewRunGanttView(),

		tabContent: tview.NewPages(),
	}
	m.build()
	return m
}

func (m *MainLayout) build() {
	topSection := tview.NewFlex().SetDirection(tview.FlexColumn).
		AddItem(m.dagList.Root(), 0, DagListRatio, true).
		AddItem(m.dagInfo.Root(), 0, DagInfoRatio, false).
		AddItem(m.clusterInfo.Root(), 0, ClusterInfoRatio, false)

	m.registerTabs()

	m.root = tview.NewFlex().SetDirection(tview.FlexRow).
		AddItem(m.header.Root(), HeaderHeight, 0, false).
		AddItem(m.kpiBar.Root(), KpiBarHeight, 0, false).
		AddItem(topSection, 0, TopSectionRatio, true).
		AddItem(m.tabBar.Root(), 1, 0, false).
		AddItem(m.tabContent, 0, BottomSectionRatio, false).
		AddItem(m.statusBar.Root(), 1, 0, false)
}

func (m *MainLayout) registerTabs() {
	m.tabContent.AddPage("runs", m.runsView.Root(), true, true)
	m.tabContent.AddPage("tasks", m.tasksView.Root(), true, false)
	m.tabContent.AddPage("logs", m.logsView.Root(), true, false)
	m.tabContent.AddPage("code", m.codeView.Root(), true, false)
	m.tabContent.AddPage("lineage", m.lineageView.Root(), true, false)
	m.monitorPages.AddPage(string(MonitorFleet), m.fleetView, true, true)
	m.monitorPages.AddPage(string(MonitorFailures), m.failuresView, true, false)
	m.monitorPages.AddPage(string(MonitorDAG), m.monitorView.Root(), true, false)
	m.tabContent.AddPage("monitor", m.monitorPages, true, false)
	m.tabContent.AddPage("backfills", m.backfillsView.Root(), true, false)
	m.tabContent.AddPage("connections", m.connectionsView.Root(), true, false)
	m.tabContent.AddPage("variables", m.variablesView.Root(), true, false)
	m.tabContent.AddPage("config", m.configView.Root(), true, false)
	m.tabContent.AddPage("help", m.helpView.Root(), true, false)
}

func (m *MainLayout) SwitchTab(name string) {
	m.tabContent.SwitchToPage(name)
	m.tabBar.SetActive(name)
}

// MonitorPage is one of the screens that share the monitor tab.
type MonitorPage string

const (
	MonitorFleet    MonitorPage = "fleet"    // all DAGs
	MonitorFailures MonitorPage = "failures" // failed tasks of all DAGs
	MonitorDAG      MonitorPage = "dag"      // the selected DAG
)

// ShowMonitor picks the screen of the monitor tab.
func (m *MainLayout) ShowMonitor(page MonitorPage) { m.monitorPages.SwitchToPage(string(page)) }

// MonitorPage returns the screen the monitor tab shows.
func (m *MainLayout) MonitorPage() MonitorPage {
	name, _ := m.monitorPages.GetFrontPage()
	return MonitorPage(name)
}

// CycleMonitor moves the monitor tab to its next screen.
func (m *MainLayout) CycleMonitor() {
	next := map[MonitorPage]MonitorPage{
		MonitorFleet: MonitorFailures, MonitorFailures: MonitorDAG, MonitorDAG: MonitorFleet,
	}
	m.ShowMonitor(next[m.MonitorPage()])
}

// ShowHelp displays a help modal with keybinding reference.
func (m *MainLayout) ShowHelp() {
	m.SwitchTab("help")
	m.app.SetRoot(m.root, true)
	m.app.SetFocus(m.helpView)
}

// ShowSearch displays a search input overlay for filtering DAGs.
func (m *MainLayout) ShowSearch() {
	input := tview.NewInputField().
		SetLabel(" / ").
		SetFieldWidth(30).
		SetLabelColor(theme.ActiveTheme().TableHeaderText)
	input.SetBorder(true).SetTitle(" Search DAGs ").SetBorderColor(theme.ActiveTheme().BorderFocused)

	input.SetChangedFunc(func(text string) {
		m.dagList.Search(text)
	})

	input.SetDoneFunc(func(key tcell.Key) {
		// Esc is intercepted by the global key capture (see HideSearch); this
		// fires for Enter/Tab, which confirm the current filter and close.
		m.HideSearch()
	})

	overlay := tview.NewPages().
		AddPage("main", backdrop{m.root}, true, true).
		AddPage("search", centerPrimitive(input, 40, 3), true, true)
	m.searchOpen = true
	m.app.SetRoot(overlay, true)
	m.app.SetFocus(input)
}

// HideSearch tears the search overlay down and restores the main layout.
func (m *MainLayout) HideSearch() {
	if !m.searchOpen {
		return
	}
	m.searchOpen = false
	m.app.SetRoot(m.root, true)
	m.app.SetFocus(m.dagList)
}

// IsSearchVisible reports whether the search overlay is currently open.
func (m *MainLayout) IsSearchVisible() bool { return m.searchOpen }

// ShowGantt opens the full-screen DAG run gantt.
func (m *MainLayout) ShowGantt() {
	m.ganttReturn = m.app.GetFocus()
	m.ganttOpen = true
	m.app.SetRoot(m.ganttView, true)
	m.app.SetFocus(m.ganttView)
}

// HideGantt returns to the main layout and the panel the gantt was opened from.
func (m *MainLayout) HideGantt() {
	if !m.ganttOpen {
		return
	}
	m.ganttOpen = false
	m.app.SetRoot(m.root, true)
	if m.ganttReturn != nil {
		m.app.SetFocus(m.ganttReturn)
	}
}

// IsGanttVisible reports whether the full-screen gantt is open.
func (m *MainLayout) IsGanttVisible() bool { return m.ganttOpen }

func centerPrimitive(p tview.Primitive, width, height int) tview.Primitive {
	return tview.NewFlex().
		AddItem(nil, 0, 1, false).
		AddItem(tview.NewFlex().SetDirection(tview.FlexRow).
			AddItem(nil, 0, 1, false).
			AddItem(p, height, 0, true).
			AddItem(nil, 0, 1, false),
			width, 0, true).
		AddItem(nil, 0, 1, false)
}

// TabHasFocus reports whether the focus is anywhere inside the bottom tab area.
func (m *MainLayout) TabHasFocus() bool { return m.tabContent.HasFocus() }

// ActiveTabPrimitive returns the currently visible bottom panel widget.
func (m *MainLayout) ActiveTabPrimitive() tview.Primitive {
	name, _ := m.tabContent.GetFrontPage()
	switch name {
	case "runs":
		return m.runsView
	case "tasks":
		return m.tasksView
	case "logs":
		return m.logsView
	case "code":
		return m.codeView
	case "config":
		return m.configView
	case "help":
		return m.helpView
	case "connections":
		return m.connectionsView
	case "variables":
		return m.variablesView
	case "monitor":
		return m.monitorPages
	case "lineage":
		return m.lineageView
	case "backfills":
		return m.backfillsView
	default:
		return m.runsView
	}
}

func (m *MainLayout) Root() *tview.Flex                   { return m.root }
func (m *MainLayout) DagList() *views.DagListView         { return m.dagList }
func (m *MainLayout) DagInfo() *views.DagInfoView         { return m.dagInfo }
func (m *MainLayout) ClusterInfo() *views.ClusterInfoView { return m.clusterInfo }
func (m *MainLayout) Runs() *views.RunsView               { return m.runsView }
func (m *MainLayout) Tasks() *views.TasksView             { return m.tasksView }
func (m *MainLayout) Logs() *views.LogsView               { return m.logsView }
func (m *MainLayout) Code() *views.CodeView               { return m.codeView }
func (m *MainLayout) Config() *views.ConfigView           { return m.configView }
func (m *MainLayout) Connections() *views.ConnectionsView { return m.connectionsView }
func (m *MainLayout) Variables() *views.VariablesView     { return m.variablesView }
func (m *MainLayout) Monitor() *views.MonitorView         { return m.monitorView }
func (m *MainLayout) Fleet() *views.FleetView             { return m.fleetView }
func (m *MainLayout) Failures() *views.FailuresView       { return m.failuresView }
func (m *MainLayout) Lineage() *views.LineageView         { return m.lineageView }
func (m *MainLayout) Backfills() *views.BackfillsView     { return m.backfillsView }
func (m *MainLayout) Help() *views.HelpView               { return m.helpView }
func (m *MainLayout) Gantt() *views.RunGanttView          { return m.ganttView }
func (m *MainLayout) Execution() *views.ExecutionView     { return m.tasksView.Run() }
func (m *MainLayout) StatusBar() *StatusBar               { return m.statusBar }
func (m *MainLayout) Header() *Header                     { return m.header }
func (m *MainLayout) KpiBar() *KpiBar                     { return m.kpiBar }
