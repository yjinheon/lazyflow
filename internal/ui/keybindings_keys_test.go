package ui

import (
	"testing"
	"time"

	"github.com/gdamore/tcell/v2"
	"github.com/rivo/tview"
	"github.com/yjinheon/lazyflow/internal/state"
	"github.com/yjinheon/lazyflow/internal/ui/layout"
	"github.com/yjinheon/lazyflow/internal/ui/views"
	"github.com/yjinheon/lazyflow/pkg/airflow/models"
)

func newKB(t *testing.T) (*KeyBindings, *layout.MainLayout, *state.Store) {
	t.Helper()
	app := tview.NewApplication()
	l := layout.NewMainLayout(app)
	s := state.NewStore()
	return NewKeyBindings(app, l, s), l, s
}

func key(k tcell.Key, r rune, mod tcell.ModMask) *tcell.EventKey {
	return tcell.NewEventKey(k, r, mod)
}

// Bare arrows belong to the focused widget; only Shift+arrow cycles tabs.
func TestArrowsPassThroughAndShiftCyclesTabs(t *testing.T) {
	kb, _, s := newKB(t)
	s.SetActiveTab("runs")

	for _, k := range []tcell.Key{tcell.KeyLeft, tcell.KeyRight} {
		if got := kb.handle(key(k, 0, tcell.ModNone)); got == nil {
			t.Errorf("bare %v was swallowed; it must reach the focused widget", k)
		}
	}
	if s.ActiveTab() != "runs" {
		t.Errorf("bare arrows changed the tab to %q", s.ActiveTab())
	}

	if got := kb.handle(key(tcell.KeyRight, 0, tcell.ModShift)); got != nil {
		t.Error("Shift+Right should be consumed for tab cycling")
	}
	if s.ActiveTab() != "tasks" {
		t.Errorf("Shift+Right → %q, want tasks", s.ActiveTab())
	}
	if got := kb.handle(key(tcell.KeyLeft, 0, tcell.ModShift)); got != nil {
		t.Error("Shift+Left should be consumed for tab cycling")
	}
	if s.ActiveTab() != "runs" {
		t.Errorf("Shift+Left → %q, want runs", s.ActiveTab())
	}
}

// '<' / '>' are the terminal-safe fallback for Shift+arrows.
func TestRuneTabCycling(t *testing.T) {
	kb, _, s := newKB(t)
	s.SetActiveTab("runs")

	if got := kb.handle(key(tcell.KeyRune, '>', tcell.ModNone)); got != nil {
		t.Error("'>' should be consumed")
	}
	if s.ActiveTab() != "tasks" {
		t.Errorf("'>' → %q, want tasks", s.ActiveTab())
	}
	if kb.handle(key(tcell.KeyRune, '<', tcell.ModNone)) != nil {
		t.Error("'<' should be consumed")
	}
	if s.ActiveTab() != "runs" {
		t.Errorf("'<' → %q, want runs", s.ActiveTab())
	}
}

// Tab cycling must never land on the help page, which is '?'-only.
func TestCycleTabSkipsHelp(t *testing.T) {
	kb, _, s := newKB(t)
	s.SetActiveTab("runs")
	for i := 0; i < 2*len(tabNames)+1; i++ {
		kb.cycleTab(1)
		if s.ActiveTab() == "help" {
			t.Fatalf("cycleTab landed on help after %d steps", i+1)
		}
	}
	for _, name := range cycleTabNames {
		if name == "help" {
			t.Fatal("cycleTabNames still contains help")
		}
	}
}

// 'g' toggles a view only on lineage; elsewhere it stays tview's jump-to-top.
func TestGIsConditionallyConsumed(t *testing.T) {
	kb, _, s := newKB(t)

	s.SetActiveTab("lineage")
	if got := kb.handle(key(tcell.KeyRune, 'g', tcell.ModNone)); got != nil {
		t.Error("'g' on lineage should be consumed")
	}
	for _, tab := range []string{"runs", "tasks", "logs", "connections", "config"} {
		s.SetActiveTab(tab)
		if got := kb.handle(key(tcell.KeyRune, 'g', tcell.ModNone)); got == nil {
			t.Errorf("'g' on %q was swallowed; jump-to-top is lost", tab)
		}
	}
}

// On tasks and monitor 'g' switches views, but only from inside the tab: the DAG
// list keeps its jump-to-top. Esc leaves the grid before it leaves the tab.
func TestGSwitchesGridAndFleet(t *testing.T) {
	kb, l, s := newKB(t)
	opened := 0
	kb.SetOnGridOpened(func() { opened++ })
	g := func() *tcell.EventKey { return kb.handle(key(tcell.KeyRune, 'g', tcell.ModNone)) }

	kb.switchToTab("tasks")
	if g() != nil || !l.Tasks().IsGridMode() || opened != 1 {
		t.Fatalf("'g' on tasks: grid=%v opened=%d", l.Tasks().IsGridMode(), opened)
	}
	kb.handle(key(tcell.KeyEsc, 0, tcell.ModNone))
	if l.Tasks().IsGridMode() || s.ActiveTab() != "tasks" {
		t.Fatalf("Esc from the grid: grid=%v tab=%q", l.Tasks().IsGridMode(), s.ActiveTab())
	}

	shown := 0
	kb.SetOnMonitorPage(func() { shown++ })
	kb.switchToTab("monitor")
	if l.MonitorPage() != layout.MonitorFleet {
		t.Fatal("the monitor should open on the fleet")
	}
	for _, want := range []layout.MonitorPage{layout.MonitorFailures, layout.MonitorDAG, layout.MonitorFleet} {
		if g() != nil || l.MonitorPage() != want {
			t.Fatalf("'g' on monitor went to %q, want %q", l.MonitorPage(), want)
		}
		if !kb.inTabArea() {
			t.Fatalf("switching to %q lost the focus", want)
		}
	}
	if shown != 3 {
		t.Errorf("page changes reported %d times, want 3", shown)
	}

	kb.app.SetFocus(l.DagList())
	if g() == nil || l.MonitorPage() != layout.MonitorFleet {
		t.Fatal("'g' on the DAG list was swallowed; jump-to-top is lost")
	}
}

// Rerun acts on the cursor, so it must not fire while the user is elsewhere.
func TestRerunAndWhyOnlyInsideTheTab(t *testing.T) {
	kb, l, _ := newKB(t)
	calls := ""
	kb.SetOnRerun(func() { calls += "x" })
	kb.SetOnWhy(func() { calls += "w" })
	press := func() {
		kb.handle(key(tcell.KeyRune, 'x', tcell.ModNone))
		kb.handle(key(tcell.KeyRune, 'w', tcell.ModNone))
	}
	kb.switchToTab("tasks")
	kb.app.SetFocus(l.DagList())
	press()
	if calls != "" {
		t.Fatalf("fired from the DAG list: %q", calls)
	}
	kb.app.SetFocus(l.ActiveTabPrimitive())
	press()
	if calls != "xw" {
		t.Fatalf("calls=%q, want xw", calls)
	}
}

// clicker draws p on a simulated screen and returns a function to click on it.
func clicker(t *testing.T, kb *KeyBindings, p tview.Primitive) func(x, y int) {
	t.Helper()
	scr := tcell.NewSimulationScreen("UTF-8")
	if err := scr.Init(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(scr.Fini)
	scr.SetSize(160, 50)
	p.SetRect(0, 0, 160, 50)
	p.Draw(scr)
	return func(x, y int) {
		for _, action := range []tview.MouseAction{tview.MouseLeftDown, tview.MouseLeftClick} {
			p.MouseHandler()(action, tcell.NewEventMouse(x, y, tcell.Button1, tcell.ModNone),
				func(p tview.Primitive) { kb.app.SetFocus(p) })
		}
	}
}

// A click puts the focus on the table inside a view rather than on the view.
func TestRerunIgnoresAClickedDAGList(t *testing.T) {
	kb, l, _ := newKB(t)
	calls := 0
	kb.SetOnRerun(func() { calls++ })
	kb.switchToTab("runs")
	l.DagList().Update([]models.DAG{{DagId: "a"}, {DagId: "b"}})
	l.Runs().Update([]models.DAGRun{{DagId: "a", RunId: "r1"}})
	click := clicker(t, kb, l.Root())

	x, y, _, _ := l.DagList().GetInnerRect()
	click(x+2, y+2)
	if !l.DagList().HasFocus() {
		t.Fatal("the click missed the DAG list")
	}
	kb.handle(key(tcell.KeyRune, 'x', tcell.ModNone))
	if calls != 0 {
		t.Error("'x' on a clicked DAG list acted on the bottom tab")
	}
	kb.handle(key(tcell.KeyTab, 0, tcell.ModNone))
	if l.DagList().HasFocus() {
		t.Error("Tab did not leave the clicked DAG list")
	}

	x, y, _, _ = l.Runs().GetInnerRect()
	click(x+2, y+1)
	kb.handle(key(tcell.KeyRune, 'x', tcell.ModNone))
	if calls != 1 {
		t.Error("'x' on the clicked runs table did nothing")
	}
}

// The list and its selected backfill stay in the background of the calendar.
func TestCalendarHidesBackfillActions(t *testing.T) {
	kb, l, s := newKB(t)
	calls := ""
	kb.SetOnBackfillCancel(func(int) { calls += "c" })
	kb.SetOnBackfillPause(func(int) { calls += "p" })
	kb.SetOnBackfillUnpause(func(int) { calls += "u" })
	kb.SetOnPause(func(string) { calls += "P" })
	kb.SetOnAssets(func() { calls += "A" })
	s.SelectDAG("etl")
	s.SelectBackfill(3)
	press := func(runes string) {
		for _, r := range runes {
			kb.handle(key(tcell.KeyRune, r, tcell.ModNone))
		}
	}
	kb.switchToTab("backfills")
	press("cpu")
	if calls != "cpu" {
		t.Fatalf("on the list: %q", calls)
	}
	press("gcpu")
	if !l.Backfills().IsCalendarMode() || !kb.inTabArea() || calls != "cpuPA" {
		t.Fatalf("on the calendar: %q", calls)
	}
	kb.handle(key(tcell.KeyEsc, 0, tcell.ModNone))
	if l.Backfills().IsCalendarMode() || !kb.inTabArea() {
		t.Error("Esc should go back to the list")
	}
}

func TestBracketsSwitchLogTries(t *testing.T) {
	kb, _, _ := newKB(t)
	got := 0
	kb.SetOnLogTry(func(delta int) { got += delta })
	kb.switchToTab("logs")
	kb.handle(key(tcell.KeyRune, '[', tcell.ModNone))
	if got != -1 {
		t.Errorf("'[' on logs moved by %d, want -1", got)
	}
	kb.switchToTab("code")
	kb.handle(key(tcell.KeyRune, '[', tcell.ModNone))
	if got != -1 {
		t.Error("'[' on code switched the log")
	}
}

// 'r' refreshes only on the monitor tab; elsewhere it reaches the widget.
func TestRIsConditionallyConsumed(t *testing.T) {
	kb, _, s := newKB(t)
	refreshed := 0
	kb.SetOnMonitorRefresh(func() { refreshed++ })

	s.SetActiveTab("monitor")
	if got := kb.handle(key(tcell.KeyRune, 'r', tcell.ModNone)); got != nil {
		t.Error("'r' on monitor should be consumed")
	}
	if refreshed != 1 {
		t.Errorf("monitor refresh called %d times, want 1", refreshed)
	}

	s.SetActiveTab("runs")
	if got := kb.handle(key(tcell.KeyRune, 'r', tcell.ModNone)); got == nil {
		t.Error("'r' off monitor was swallowed")
	}
	if refreshed != 1 {
		t.Errorf("monitor refresh fired off-tab (%d)", refreshed)
	}
}

// Regression guard for the tview v0.42.0 header-only Table infinite loop: every
// navigation key must terminate on an empty table. The loop only reproduces
// after a Draw (it needs the draw-time selection clamp), so each target is drawn
// on a simulation screen first — without that this test cannot fail.
func TestEmptyTableNavigationDoesNotHang(t *testing.T) {
	kb, l, _ := newKB(t)

	scr := tcell.NewSimulationScreen("UTF-8")
	if err := scr.Init(); err != nil {
		t.Fatalf("init simulation screen: %v", err)
	}
	defer scr.Fini()
	scr.SetSize(120, 40)

	// Drive the empty-data path so the empty-hint rows are covered too.
	l.DagList().Update(nil)
	l.Runs().Update(nil)
	l.Tasks().UpdateDefinitions("etl", nil)
	l.Connections().Update(nil)
	l.Variables().Update(nil)
	l.Config().Update(nil)
	l.Backfills().UpdateList(nil)
	l.Execution().UpdateRun(views.RunData{Run: models.DAGRun{RunId: "r1"}}) // run picked, tasks still loading

	events := []*tcell.EventKey{
		key(tcell.KeyUp, 0, tcell.ModNone),
		key(tcell.KeyDown, 0, tcell.ModNone),
		key(tcell.KeyLeft, 0, tcell.ModNone),
		key(tcell.KeyRight, 0, tcell.ModNone),
		key(tcell.KeyHome, 0, tcell.ModNone),
		key(tcell.KeyEnd, 0, tcell.ModNone),
		key(tcell.KeyPgUp, 0, tcell.ModNone),
		key(tcell.KeyPgDn, 0, tcell.ModNone),
		key(tcell.KeyRune, 'j', tcell.ModNone),
		key(tcell.KeyRune, 'k', tcell.ModNone),
		key(tcell.KeyRune, 'h', tcell.ModNone),
		key(tcell.KeyRune, 'l', tcell.ModNone),
		key(tcell.KeyRune, 'g', tcell.ModNone),
		key(tcell.KeyRune, 'G', tcell.ModNone),
	}

	targets := []tview.Primitive{
		l.DagList(),
		l.Runs().Root(),
		l.Connections().Root(),
		l.Variables().Root(),
		l.Config().Root(),
		l.Execution().TaskList(),
		l.Gantt(),
		l.Backfills().List(),
		l.Backfills().Calendar(),
		l.Fleet(),
		l.Failures(),
		l.Tasks().Grid(),
		l.KpiBar().FocusPrimitive(),
	}

	done := make(chan struct{})
	go func() {
		defer close(done)
		noFocus := func(tview.Primitive) {}
		for _, target := range targets {
			handler := target.InputHandler()
			if handler == nil {
				continue
			}
			target.SetRect(0, 0, 120, 40)
			target.Draw(scr) // arms the draw-time clamp that triggers the loop
			for _, ev := range events {
				// Mirror runtime order: global capture first, widget second.
				if out := kb.handle(ev); out != nil {
					handler(out, noFocus)
				}
			}
		}
	}()

	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("navigation keys hung on an empty table (tview header-only loop)")
	}
}

// Esc unwinds the drill-down chain while focus is in the tab area, and parks on
// the DAG list once the chain is exhausted or focus sits on a top panel.
func TestEscUnwindsDrillDown(t *testing.T) {
	kb, l, s := newKB(t)
	app := kb.app

	s.SetActiveTab("logs")
	l.SwitchTab("logs")
	app.SetFocus(l.ActiveTabPrimitive())

	kb.handle(key(tcell.KeyEsc, 0, tcell.ModNone))
	if s.ActiveTab() != "tasks" {
		t.Fatalf("Esc from logs → %q, want tasks", s.ActiveTab())
	}
	kb.handle(key(tcell.KeyEsc, 0, tcell.ModNone))
	if s.ActiveTab() != "runs" {
		t.Fatalf("Esc from tasks → %q, want runs", s.ActiveTab())
	}
	kb.handle(key(tcell.KeyEsc, 0, tcell.ModNone))
	if s.ActiveTab() != "runs" {
		t.Fatalf("Esc from runs changed the tab to %q", s.ActiveTab())
	}
	if app.GetFocus() != l.DagList() {
		t.Error("Esc at the top of the chain should focus the DAG list")
	}

	// From a top panel Esc must not touch the tab, only the focus.
	s.SetActiveTab("tasks")
	l.SwitchTab("tasks")
	app.SetFocus(l.DagInfo().Meta())
	kb.handle(key(tcell.KeyEsc, 0, tcell.ModNone))
	if s.ActiveTab() != "tasks" {
		t.Errorf("Esc from DAG info changed the tab to %q", s.ActiveTab())
	}
	if app.GetFocus() != l.DagList() {
		t.Error("Esc from DAG info should focus the DAG list")
	}
}

// The gantt opens only through its own key, keeps the main layout's shortcuts
// from firing behind it, and gives focus back where it came from.
func TestGanttOpensOnlyByItsKey(t *testing.T) {
	kb, l, s := newKB(t)
	s.SetActiveTab("tasks")
	l.SwitchTab("tasks")
	kb.app.SetFocus(l.DagInfo().Meta())

	kb.handle(key(tcell.KeyRune, 'g', tcell.ModNone))
	if l.IsGanttVisible() {
		t.Fatal("'g' opened the gantt")
	}
	kb.handle(key(tcell.KeyRune, 'T', tcell.ModNone))
	if !l.IsGanttVisible() {
		t.Fatal("'T' did not open the gantt")
	}
	kb.handle(key(tcell.KeyRune, '6', tcell.ModNone))
	if s.ActiveTab() != "tasks" {
		t.Errorf("a tab key acted behind the gantt: %q", s.ActiveTab())
	}
	kb.handle(key(tcell.KeyEsc, 0, tcell.ModNone))
	if l.IsGanttVisible() || kb.app.GetFocus() != l.DagInfo().Meta() {
		t.Errorf("Esc: visible=%v focus=%T", l.IsGanttVisible(), kb.app.GetFocus())
	}
}

// The DAG list has an address to copy too, so Y works wherever the focus is.
func TestYCopiesTheAddress(t *testing.T) {
	kb, l, _ := newKB(t)
	calls := 0
	kb.SetOnCopyURL(func() { calls++ })
	kb.switchToTab("runs")
	kb.handle(key(tcell.KeyRune, 'Y', tcell.ModShift))
	kb.app.SetFocus(l.DagList())
	kb.handle(key(tcell.KeyRune, 'Y', tcell.ModShift))
	if calls != 2 {
		t.Errorf("%d calls, want 2", calls)
	}
}

// 'e' belongs to the log panels; 'y' works on every tab and says so where it cannot.
func TestLogLevelAndCopyKeys(t *testing.T) {
	kb, l, s := newKB(t)
	levels, copies := 0, 0
	kb.SetOnLogLevel(func() { levels++ })
	kb.SetOnCopyText(func() { copies++ })
	for _, c := range []struct {
		tab    string
		grid   bool
		levels int
	}{{"logs", false, 1}, {"tasks", false, 1}, {"tasks", true, 0}, {"code", false, 0}, {"runs", false, 0}} {
		levels, copies = 0, 0
		s.SetActiveTab(c.tab)
		l.Tasks().SetGridMode(c.grid)
		if passed := kb.handle(key(tcell.KeyRune, 'e', tcell.ModNone)) != nil; levels != c.levels || passed != (c.levels == 0) {
			t.Errorf("e on %+v: %d level changes, passed on: %v", c, levels, passed)
		}
		if kb.handle(key(tcell.KeyRune, 'y', tcell.ModNone)) != nil || copies != 1 {
			t.Errorf("y on %+v: %d copies", c, copies)
		}
	}
	l.ShowSearch()
	levels, copies = 0, 0
	if kb.handle(key(tcell.KeyRune, 'y', tcell.ModNone)) == nil || kb.handle(key(tcell.KeyRune, 'e', tcell.ModNone)) == nil || levels+copies != 0 {
		t.Error("y or e cannot be typed in the search")
	}
}
