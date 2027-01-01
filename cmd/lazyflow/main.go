package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log"
	"net/http"
	"os"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gdamore/tcell/v2"
	"github.com/rivo/tview"
	"github.com/yjinheon/lazyflow/internal/api"
	"github.com/yjinheon/lazyflow/internal/app"
	"github.com/yjinheon/lazyflow/internal/cache"
	"github.com/yjinheon/lazyflow/internal/clipboard"
	"github.com/yjinheon/lazyflow/internal/debugutil"
	"github.com/yjinheon/lazyflow/internal/metrics"
	"github.com/yjinheon/lazyflow/internal/state"
	ui "github.com/yjinheon/lazyflow/internal/ui"
	"github.com/yjinheon/lazyflow/internal/ui/layout"
	"github.com/yjinheon/lazyflow/internal/ui/theme"
	"github.com/yjinheon/lazyflow/internal/ui/views"
	"github.com/yjinheon/lazyflow/pkg/airflow/models"
)

// taskHistoryWindow bounds the runs a task's usual duration is based on.
const taskHistoryWindow = 30 * 24 * time.Hour

func main() {
	opts, err := parseOptions(os.Args[1:])
	if errors.Is(err, flag.ErrHelp) {
		return
	}
	if err != nil {
		log.Fatal(err)
	}
	cfg, err := app.LoadConfig(opts.server)
	if err != nil {
		log.Fatalf("load config: %v", err)
	}
	cfg.Airflow.ReadOnly = cfg.Airflow.ReadOnly || opts.readOnly

	// Debug log to file with microsecond resolution so we can correlate
	// freezes with the last log line emitted before the UI stopped responding.
	logFile, _ := os.Create("lazyflow.log")
	if logFile != nil {
		log.SetOutput(logFile)
		defer logFile.Close()
	}
	log.SetFlags(log.LstdFlags | log.Lmicroseconds)
	debugutil.Setup()
	debugutil.StartRuntimeSampler(2 * time.Second)
	debugutil.Tag("FZ-INIT", "lazyflow starting pid=%d", os.Getpid())

	// Created up-front so the watchdog (started below) can ping it.
	tviewApp := tview.NewApplication()
	debugutil.StartWatchdog("tview-main", 2*time.Second, 3*time.Second, func() <-chan struct{} {
		done := make(chan struct{}, 1)
		// tview.Application.QueueUpdate blocks the caller until the queued
		// func runs on main. Spawn the enqueue in a goroutine so a wedged
		// main loop does not also wedge the watchdog itself.
		go tviewApp.QueueUpdate(func() {
			select {
			case done <- struct{}{}:
			default:
			}
		})
		return done
	})

	dispatcher := app.NewDispatcher(256)
	go dispatcher.Start(context.Background(), tviewApp)

	theme.ApplyTheme(theme.TokyoNightStorm)
	mainLayout := layout.NewMainLayout(tviewApp)
	store := state.NewStore()
	bfCache := newHistoryCache(cfg)
	defer bfCache.Close()

	client := newClient(cfg.Airflow)

	poller := app.NewPoller(context.Background())
	defer poller.Stop()

	// Lookback window for the cluster KPI bar.
	rollupWindow := app.ParseDuration(cfg.UI.RollupWindow, 168*time.Hour)

	runWindow := app.NewRunWindow(client.GetAllDAGRuns, max(rollupWindow, views.GanttSpan))

	// ---------- Fetchers (shared by selection, polling and F5) ----------

	fetchDAGs := func(ctx context.Context) {
		dags, _, err := api.FetchPages(10, func(offset int) ([]models.DAG, int, error) {
			col, err := client.GetDAGs(ctx, &api.ListOptions{Limit: api.PageSize, Offset: offset})
			if err != nil {
				return nil, 0, err
			}
			return col.DAGs, col.TotalEntries, nil
		})
		if err != nil {
			return
		}
		store.SetDAGs(dags)
	}
	// fetchRollup refreshes the latest run state of every DAG in the window.
	fetchRollup := func(ctx context.Context) {
		synced, err := runWindow.Sync(ctx, time.Now())
		if err != nil {
			log.Printf("[ERROR] run window sync: %v", err)
			return
		}
		if synced.Truncated {
			log.Printf("[ERROR] run window truncated to %d runs", len(synced.Runs))
		}
		cacheDAGRunsByDAG(bfCache, synced.Changed)
		// The window also holds what the gantt needs; the KPIs keep to their own.
		since := time.Now().Add(-rollupWindow)
		store.SetDAGStateRollup(metrics.RollupLatestState(slices.DeleteFunc(slices.Clone(synced.Runs),
			func(r models.DAGRun) bool { return r.RunAfter.Before(since) && r.State != "running" })))
		store.SetRecentRuns(synced.Runs, synced.Truncated)
	}
	fetchHealth := func(ctx context.Context) {
		h, err := client.GetHealth(ctx)
		if err != nil {
			return
		}
		store.SetHealth(h)
	}
	// importErrors is what E shows. UI goroutine only.
	var importErrors models.ImportErrorCollection
	fetchImportErrors := func(ctx context.Context) {
		found, err := client.GetImportErrors(ctx)
		if err != nil { // some users may not read them
			log.Printf("[ERROR] GetImportErrors: %v", err)
			return
		}
		dispatcher.Post(func() {
			importErrors = *found
			mainLayout.Header().SetImportErrors(len(found.ImportErrors), found.More)
		})
	}
	fetchPools := func(ctx context.Context) {
		pools, err := client.ListPools(ctx, &api.ListOptions{Limit: 100})
		if err != nil {
			return
		}
		store.SetPools(pools.Pools)
	}
	fetchRuns := func(ctx context.Context, dagId string) {
		runs, err := client.GetDAGRuns(ctx, dagId, &api.ListOptions{Limit: 50, OrderBy: "-start_date"})
		if err != nil {
			log.Printf("[ERROR] GetDAGRuns: %v", err)
			dispatcher.Post(func() {
				if store.SelectedDAG() == dagId && ctx.Err() == nil {
					mainLayout.Runs().SetLoadError(err.Error())
				}
			})
			return
		}
		bfCache.PutDAGRuns(dagId, runs.DAGRuns)
		store.SetDAGRuns(dagId, runs.DAGRuns)
	}
	// listTaskInstances reads up to maxPages; opts carries everything but paging.
	listTaskInstances := func(ctx context.Context, dagId, runId string, maxPages int, opts api.ListOptions) ([]models.TaskInstance, int, error) {
		opts.Limit = api.PageSize
		return api.FetchPages(maxPages, func(offset int) ([]models.TaskInstance, int, error) {
			opts.Offset = offset
			col, err := client.GetTaskInstances(ctx, dagId, runId, &opts)
			if err != nil {
				return nil, 0, err
			}
			return col.TaskInstances, col.TotalEntries, nil
		})
	}
	var instanceTotals sync.Map // {dagId, runId} → int
	fetchTaskInstances := func(ctx context.Context, dagId, runId string) {
		// Five pages: this polls every couple of seconds through a 10 req/s limiter.
		tis, total, err := listTaskInstances(ctx, dagId, runId, 5, api.ListOptions{})
		if err != nil {
			log.Printf("[ERROR] GetTaskInstances: %v", err)
			return
		}
		instanceTotals.Store([2]string{dagId, runId}, total)
		bfCache.PutTaskInstances(dagId, runId, tis)
		store.SetTaskInstances(dagId, runId, tis)
	}

	// loadTaskHistory caches a DAG's recent task instances once per session, so
	// averages do not depend on which runs the user happened to open.
	var historyLoaded sync.Map // dagId → struct{}
	loadTaskHistory := func(ctx context.Context, dagId string) {
		if _, done := historyLoaded.LoadOrStore(dagId, struct{}{}); done {
			return
		}
		tis, _, err := listTaskInstances(ctx, dagId, "~", 3, api.ListOptions{
			OrderBy: "-start_date", StartDateGte: time.Now().Add(-taskHistoryWindow),
		})
		if err != nil {
			log.Printf("[ERROR] task history %s: %v", dagId, err)
			historyLoaded.Delete(dagId) // retry on the next run selection
			return
		}
		byRun := map[string][]models.TaskInstance{}
		for _, t := range tis {
			byRun[t.RunId] = append(byRun[t.RunId], t)
		}
		for runId, tis := range byRun {
			bfCache.PutTaskInstances(dagId, runId, tis)
		}
	}

	// opened is the run opened last, as Airflow described it then. UI goroutine only.
	var opened models.DAGRun

	// renderRun redraws the run dashboard from the store. UI goroutine only.
	renderRun := func() {
		dagId := store.SelectedDAG()
		total := 0
		if n, ok := instanceTotals.Load([2]string{dagId, store.SelectedRun()}); ok {
			total = n.(int)
		}
		run := selectedRun(store)
		if run.State == "" && opened.DagId == dagId && opened.RunId == run.RunId {
			run = opened
		}
		if known, ok := mainLayout.Backfills().Calendar().Run(dagId, run.RunId); ok && run.State == "" {
			run = known // opened from the calendar, older than the lists
		}
		mainLayout.Tasks().UpdateRun(views.RunData{
			Total:     total,
			Run:       run,
			Instances: store.GetTaskInstances(dagId, store.SelectedRun()),
			Defs:      store.GetTasks(dagId),
			Critical:  store.GetCriticalPath(),
			Averages:  store.GetTaskAverages(),
		})
	}

	// Top KPI cards double as DAG-list filter tabs.
	mainLayout.KpiBar().SetOnSelected(func(filter string) {
		mainLayout.DagList().SetFilter(filter)
	})

	// ---------- Event wiring ----------

	// DAGs updated → refresh DAG list + header count
	store.Subscribe(state.EventDAGsUpdated, func(_ any) {
		dispatcher.Post(func() {
			dags := withLastRunState(store.GetDAGs(), store.GetDAGStateRollup())
			mainLayout.DagList().Update(dags)
			mainLayout.Fleet().UpdateDAGs(dags)
			mainLayout.Header().SetInfo(cfg.Airflow.BaseURL, true, len(dags))
			active, inactive := countDAGActivity(dags)
			mainLayout.KpiBar().SetDAGCounts(active, inactive)
		})
	})

	// Health updated → refresh cluster panel + monitor
	store.Subscribe(state.EventHealthUpdated, func(_ any) {
		dispatcher.Post(func() {
			h := store.GetHealth()
			mainLayout.ClusterInfo().Update(h)
		})
	})

	// Cluster DAG-state rollup updated → refresh KPI bar (running/success/failed
	// DAG counts) and re-inject last-run state into the DAG list.
	store.Subscribe(state.EventDAGStateRollupUpdated, func(_ any) {
		dispatcher.Post(func() {
			rollup := store.GetDAGStateRollup()
			running, success, failed := metrics.CountByState(rollup)
			mainLayout.KpiBar().SetDAGStateCounts(running, success, failed)
			mainLayout.DagList().Update(withLastRunState(store.GetDAGs(), rollup))
		})
	})

	// Pools updated → refresh cluster panel pool bars
	store.Subscribe(state.EventPoolsUpdated, func(_ any) {
		dispatcher.Post(func() {
			mainLayout.ClusterInfo().UpdatePools(store.GetPools())
		})
	})

	// ----- Monitor tab (per-DAG dashboard) -----
	// backfilledDAGs guards a one-shot bounded history backfill per DAG per
	// session, so entering a DAG the first time fills the window from the API
	// rather than waiting for runtime accumulation.
	var monitorMu sync.Mutex
	backfilledDAGs := map[string]bool{}

	backfillMonitorHistory := func(dagId string) error {
		monitorMu.Lock()
		done := backfilledDAGs[dagId]
		backfilledDAGs[dagId] = true
		monitorMu.Unlock()
		if done {
			return nil
		}
		ctx := context.Background()
		oldest := time.Now().Add(-30 * 24 * time.Hour)
		total := 0
		for page := 0; page < 5; page++ {
			res, err := client.GetDAGRuns(ctx, dagId, &api.ListOptions{
				Limit: 100, Offset: page * 100, OrderBy: "-run_after",
			})
			if err != nil {
				log.Printf("[ERROR] monitor backfill %s: %v", dagId, err)
				return err
			}
			if len(res.DAGRuns) == 0 {
				return nil
			}
			bfCache.PutDAGRuns(dagId, res.DAGRuns)
			total += len(res.DAGRuns)
			last := res.DAGRuns[len(res.DAGRuns)-1]
			if total >= 500 || (!last.RunAfter.IsZero() && last.RunAfter.Before(oldest)) {
				return nil
			}
			if len(res.DAGRuns) < 100 {
				return nil
			}
		}
		return nil
	}

	logs := &logPane{client: client, store: store, post: dispatcher.Post, layout: mainLayout, poller: poller, every: 5 * time.Second}

	// ----- Failures (monitor tab): failed tasks of every DAG -----
	var explainJob app.KeyedJob

	// explainFailures reads the logs of the failures on screen one by one, so it
	// takes at most every other slot of the request limiter.
	explainFailures := func() {
		pending := mainLayout.Failures().Unexplained()
		if len(pending) == 0 {
			return
		}
		explainJob.Go("failures", func(ctx context.Context) {
			for _, ti := range pending {
				taskLog, err := client.GetTaskLogs(ctx, ti.DagId, ti.RunId, ti.TaskId, ti.MapIndex, ti.TryNumber)
				if ctx.Err() != nil {
					return
				}
				text := taskLog.LastError
				if err != nil {
					text = "log unavailable: " + err.Error()
				}
				dispatcher.Post(func() { mainLayout.Failures().SetError(views.KeyOfTry(ti), text) })
			}
		})
	}
	// syncFailures loads the failures and keeps polling them while they are on
	// screen. UI goroutine only.
	syncFailures := func() {
		if store.ActiveTab() != "monitor" || mainLayout.MonitorPage() != layout.MonitorFailures {
			poller.StopSub("failures")
			explainJob.Stop()
			return
		}
		window := mainLayout.Failures().Window()
		fetch := func(ctx context.Context) {
			col, err := client.ListFailedTaskInstances(ctx, time.Now().Add(-window))
			if ctx.Err() != nil {
				return
			}
			dispatcher.Post(func() {
				if err != nil {
					log.Printf("[ERROR] ListFailedTaskInstances: %v", err)
					mainLayout.Failures().SetLoadError(err.Error())
					return
				}
				mainLayout.Failures().Update(window, col.TaskInstances, col.TotalEntries)
				if mainLayout.MonitorPage() == layout.MonitorFailures && store.ActiveTab() == "monitor" {
					explainFailures()
				}
			})
		}
		go fetch(context.Background())
		poller.Restart("failures", 10*time.Second, fetch)
	}
	store.Subscribe(state.EventTabChanged, func(_ any) { dispatcher.Post(syncFailures) })

	// ----- Grid (tasks tab): task states over the DAG's recent runs -----
	runHistory := app.NewRunHistory(client.ListRunTaskInstances)
	var gridJob app.KeyedJob

	refreshGrid := func() {
		dispatcher.Post(func() {
			dagId := store.SelectedDAG()
			if !mainLayout.Tasks().IsGridMode() || store.ActiveTab() != "tasks" || dagId == "" {
				return
			}
			// The DAG's own list holds 50 runs, which a large backfill can fill with
			// runs that have not started. The recent runs still have the history.
			recent, _ := store.GetRecentRuns()
			runs := views.LatestRuns(dagId, store.GetDAGRuns(dagId), recent)
			if len(runs) == 0 {
				return // not loaded yet, or the DAG never ran: see the subscriber below
			}
			gridJob.Go(dagId, func(ctx context.Context) {
				loaded, err := runHistory.Load(ctx, dagId, runs, time.Now())
				if ctx.Err() != nil {
					return // another DAG took over
				}
				for _, runId := range loaded.Fetched {
					bfCache.PutTaskInstances(dagId, runId, loaded.Instances[runId])
				}
				dispatcher.Post(func() {
					if store.SelectedDAG() != dagId {
						return // the user moved on
					}
					if err != nil {
						log.Printf("[ERROR] grid %s: %v", dagId, err)
						mainLayout.StatusBar().SetError("grid: " + err.Error())
						return
					}
					mainLayout.Tasks().Grid().Update(views.GridData{
						DagId: dagId, Runs: runs, Instances: loaded.Instances,
						Defs: store.GetTasks(dagId), Partial: loaded.Partial,
					})
				})
			})
		})
	}
	store.Subscribe(state.EventDAGRunsUpdated, func(dagId any) {
		refreshGrid()
		dispatcher.Post(func() {
			if id := store.SelectedDAG(); id == dagId && len(store.GetDAGRuns(id)) == 0 {
				mainLayout.Tasks().Grid().SetMessage(id + " has not run yet")
			}
		})
	})
	store.Subscribe(state.EventTabChanged, func(_ any) { refreshGrid() })

	refreshMonitor := func() {
		if store.ActiveTab() != "monitor" {
			return // lazy: only compute when the monitor tab is visible
		}
		dagId := store.SelectedDAG()
		window := mainLayout.Monitor().Window()
		if dagId == "" {
			dispatcher.Post(func() { mainLayout.Monitor().Update("", nil, nil) })
			return
		}
		dispatcher.Post(func() {
			if store.SelectedDAG() == dagId && store.ActiveTab() == "monitor" {
				mainLayout.Monitor().SetLoading(dagId)
			}
		})
		go func() {
			backfillErr := backfillMonitorHistory(dagId)
			since := time.Now().Add(-window)
			runs, _ := bfCache.GetDAGRunsHistory(dagId, since, 1000)
			tasks, _ := bfCache.GetTaskInstancesHistory(dagId, since, 5000)
			dispatcher.Post(func() {
				// drop-if-changed: skip stale results if selection/tab moved on.
				if store.SelectedDAG() != dagId || store.ActiveTab() != "monitor" {
					return
				}
				mainLayout.Monitor().Update(dagId, runs, tasks)
				if backfillErr != nil {
					mainLayout.Monitor().SetError(dagId, backfillErr.Error())
				}
			})
		}()
	}

	store.Subscribe(state.EventDAGSelected, func(_ any) { refreshMonitor() })
	store.Subscribe(state.EventDAGRunsUpdated, func(_ any) { refreshMonitor() })
	store.Subscribe(state.EventTabChanged, func(_ any) {
		if store.ActiveTab() == "monitor" {
			refreshMonitor()
		}
	})

	// Key hints follow the active tab and whether a DAG is selected.
	updateHints := func() {
		dispatcher.Post(func() {
			tab := store.ActiveTab()
			if tab == "backfills" && mainLayout.Backfills().IsCalendarMode() {
				tab = "calendar"
			}
			mainLayout.StatusBar().SetContext(tab, store.SelectedDAG() != "")
		})
	}
	store.Subscribe(state.EventTabChanged, func(_ any) { updateHints() })
	store.Subscribe(state.EventDAGSelected, func(_ any) { updateHints() })

	// Selection → update status bar
	// NOTE: These subscribers are called synchronously from tview's main goroutine
	// (via SetSelectedFunc → store.Select*). dispatcher.Post is non-blocking so it
	// is safe to call directly from the tview main goroutine — no deadlock risk.
	store.Subscribe(state.EventDAGSelected, func(_ any) {
		dispatcher.Post(func() {
			mainLayout.StatusBar().SetInfo(store.SelectedDAG(), "", "")
		})
	})
	store.Subscribe(state.EventRunSelected, func(_ any) {
		dispatcher.Post(func() {
			mainLayout.StatusBar().SetInfo(store.SelectedDAG(), store.SelectedRun(), "")
		})
	})
	store.Subscribe(state.EventTaskSelected, func(_ any) {
		dispatcher.Post(func() {
			mainLayout.StatusBar().SetInfo(store.SelectedDAG(), store.SelectedRun(), store.SelectedTask())
		})
	})

	// Runs the user opened or started → tell when they end, wherever the user is.
	watch := &runWatch{}
	var ring atomic.Bool
	tviewApp.SetAfterDrawFunc(func(screen tcell.Screen) {
		if ring.Swap(false) {
			_ = screen.Beep()
		}
	})
	reportFinished := func(runs []models.DAGRun) {
		if ended := watch.Finished(runs); len(ended) > 0 {
			ring.Store(cfg.UI.Bell)
			mainLayout.StatusBar().SetStatus(describeEnded(ended))
		}
	}
	store.Subscribe(state.EventRecentRunsUpdated, func(_ any) {
		dispatcher.Post(func() {
			recent, _ := store.GetRecentRuns()
			reportFinished(recent)
		})
	})

	// DAG runs updated → refresh runs view
	store.Subscribe(state.EventDAGRunsUpdated, func(updated any) {
		dispatcher.Post(func() {
			dagId := store.SelectedDAG()
			if updated != dagId {
				return // a late answer for the DAG selected before
			}
			runs := store.GetDAGRuns(dagId)
			mainLayout.Runs().Update(runs)
			reportFinished(runs)
			spark := views.RunSparkline(runs, 10)
			mainLayout.DagInfo().UpdateRecentRuns(spark)
		})
	})

	// Task instances updated → refresh the run dashboard, then recompute what is
	// derived from them off the UI goroutine.
	store.Subscribe(state.EventTaskInstancesUpdated, func(_ any) {
		dispatcher.Post(func() {
			renderRun()
			if mainLayout.Lineage().IsGraphMode() {
				tis := store.GetTaskInstances(store.SelectedDAG(), store.SelectedRun())
				mainLayout.Lineage().UpdateGraph(views.StateByTask(tis))
			}
		})
		go func() {
			dagId, runId := store.SelectedDAG(), store.SelectedRun()
			tis := store.GetTaskInstances(dagId, runId)
			critical := views.ComputeCriticalPath(store.GetTasks(dagId), tis, time.Now())
			history, _ := bfCache.GetTaskInstancesHistory(dagId, time.Now().Add(-taskHistoryWindow), 1000)
			averages := metrics.TaskAverages(history, runId)
			if store.SelectedDAG() != dagId || store.SelectedRun() != runId {
				return // the user moved on
			}
			store.SetCriticalPath(critical) // both notify only if changed
			store.SetTaskAverages(averages)
		}()
	})
	store.Subscribe(state.EventCriticalPathChanged, func(_ any) { dispatcher.Post(renderRun) })
	store.Subscribe(state.EventTaskAveragesChanged, func(_ any) { dispatcher.Post(renderRun) })

	// Recent runs updated → feed the full-screen gantt and the fleet list
	store.Subscribe(state.EventRecentRunsUpdated, func(_ any) {
		dispatcher.Post(func() {
			runs, truncated := store.GetRecentRuns()
			mainLayout.Gantt().Update(runs, truncated)
			mainLayout.Fleet().UpdateRuns(runs, truncated)
		})
	})
	mainLayout.Fleet().SetOnSelected(func(dagId string) {
		mainLayout.DagList().Choose(dagId) // also turns the monitor to that DAG
		tviewApp.SetFocus(mainLayout.ActiveTabPrimitive())
	})
	// openDAG selects a DAG on behalf of another screen.
	openDAG := func(dagId string) bool {
		// Runs outlive their DAG: a removed DAG has history but nothing to open.
		if !slices.ContainsFunc(store.GetDAGs(), func(d models.DAG) bool { return d.DagId == dagId }) {
			mainLayout.StatusBar().SetError(dagId + " is no longer in the DAG list")
			return false
		}
		mainLayout.DagList().Choose(dagId)
		return true
	}
	mainLayout.Gantt().SetOnSelected(func(dagId string) {
		mainLayout.HideGantt()
		if !openDAG(dagId) {
			return
		}
		mainLayout.SwitchTab("runs")
		store.SetActiveTab("runs")
		tviewApp.SetFocus(mainLayout.ActiveTabPrimitive())
	})

	// Lineage updated → refresh lineage view
	store.Subscribe(state.EventLineageUpdated, func(_ any) {
		dispatcher.Post(func() {
			tasks := store.GetTasks(store.SelectedDAG())
			mainLayout.Lineage().SetTasks(store.SelectedDAG(), tasks)
			if mainLayout.Lineage().IsGraphMode() {
				mainLayout.Lineage().UpdateGraph(views.StateByTask(store.GetTaskInstances(store.SelectedDAG(), store.SelectedRun())))
			}
			if store.SelectedRun() == "" {
				mainLayout.Tasks().UpdateDefinitions(store.SelectedDAG(), tasks)
			}
		})
	})

	// Backfills list updated → refresh list view
	store.Subscribe(state.EventBackfillsUpdated, func(_ any) {
		dispatcher.Post(func() {
			bfs := store.GetBackfills(store.SelectedDAG())
			mainLayout.Backfills().UpdateList(bfs)
		})
	})

	// Backfill selected → refresh detail pane
	store.Subscribe(state.EventBackfillSelected, func(_ any) {
		dispatcher.Post(func() {
			id := store.SelectedBackfill()
			bfs := store.GetBackfills(store.SelectedDAG())
			var bf *models.Backfill
			for i := range bfs {
				if bfs[i].ID == id {
					bf = &bfs[i]
					break
				}
			}
			mainLayout.Backfills().UpdateDetail(bf)
		})
	})

	// DAG selected → info panel, fetch runs + lineage + code
	mainLayout.DagList().SetOnSelected(func(dagId string) {
		debugutil.Tag("FZ-evt", "DagList.OnSelected START dagId=%s", dagId)
		defer debugutil.Tag("FZ-evt", "DagList.OnSelected END dagId=%s", dagId)
		store.SelectDAG(dagId)
		poller.StopSub("tasks")
		store.SetCriticalPath(nil)
		store.SetTaskAverages(nil)
		mainLayout.Runs().SetLoading()
		mainLayout.Backfills().Calendar().SetDAG(dagId)
		if runs := store.GetDAGRuns(dagId); len(runs) > 0 {
			mainLayout.Runs().Update(runs) // from an earlier visit
		}
		mainLayout.Tasks().UpdateDefinitions(dagId, nil)
		mainLayout.Tasks().Grid().SetMessage("Loading recent runs...")
		mainLayout.ShowMonitor(layout.MonitorDAG)
		syncFailures()
		logs.Close("Select a DAG run and task to view logs")
		mainLayout.Code().SetMessage("Loading DAG source...")

		for _, d := range store.GetDAGs() {
			if d.DagId == dagId {
				mainLayout.DagInfo().Update(d)
				break
			}
		}

		go fetchRuns(context.Background(), dagId)

		// Fetch lineage
		go func() {
			ctx := context.Background()
			tasks, err := client.GetTasks(ctx, dagId)
			if err != nil {
				return
			}
			store.SetTasks(dagId, tasks.Tasks)
		}()

		// Fetch DAG source code
		go func() {
			ctx := context.Background()
			code, err := client.GetDAGSource(ctx, dagId)
			if err != nil {
				dispatcher.Post(func() { mainLayout.Code().SetError(err.Error()) })
				return
			}
			// Highlight here, not in the posted closure: it is CPU-bound and
			// would block the tview goroutine.
			markup := views.HighlightPython(code)
			dispatcher.Post(func() { mainLayout.Code().SetHighlighted(code, markup) })
		}()
	})

	// loadRun asks for the run itself, because the lists may be out of date or lack it.
	loadRun := func(dagId, runId string) {
		run, err := client.GetDAGRun(context.Background(), dagId, runId)
		if err != nil {
			log.Printf("[ERROR] GetDAGRun: %v", err)
		}
		dispatcher.Post(func() {
			if err == nil {
				watch.Opened(*run)
			}
			if store.SelectedDAG() != dagId || store.SelectedRun() != runId {
				return
			}
			if err == nil {
				opened = *run
			}
			if status := (*api.StatusError)(nil); errors.As(err, &status) && status.Code == http.StatusNotFound {
				poller.StopSub("tasks")
				mainLayout.StatusBar().SetError("this run no longer exists in Airflow")
			}
			renderRun()
		})
	}

	// Run selected -> drill down to the tasks tab (run dashboard) and fetch task instances.
	// onLoaded, if any, runs on the UI goroutine once the instances have arrived.
	openRun := func(runId string, onLoaded func()) {
		debugutil.Tag("FZ-evt", "Runs.OnSelected START runId=%s", runId)
		defer debugutil.Tag("FZ-evt", "Runs.OnSelected END runId=%s", runId)
		store.SelectRun(runId)
		dagId := store.SelectedDAG()

		mainLayout.Tasks().SetGridMode(false)
		logs.Close("Select a task to view logs")
		renderRun()

		// SwitchTab/SetFocus run synchronously on the tview main goroutine because SetSelectedFunc fires from there — do NOT wrap in dispatcher.Post.
		mainLayout.SwitchTab("tasks")
		store.SetActiveTab("tasks")
		tviewApp.SetFocus(mainLayout.ActiveTabPrimitive())

		go loadRun(dagId, runId)
		go func() {
			fetchTaskInstances(context.Background(), dagId, runId)
			if onLoaded != nil {
				dispatcher.Post(onLoaded)
			}
		}()
		go loadTaskHistory(context.Background(), dagId)
		if len(store.GetTasks(dagId)) == 0 {
			go func() {
				ctx := context.Background()
				tasks, err := client.GetTasks(ctx, dagId)
				if err != nil {
					log.Printf("[ERROR] Execution GetTasks: %v", err)
					return
				}
				store.SetTasks(dagId, tasks.Tasks)
			}()
		}
	}
	mainLayout.Runs().SetOnSelected(func(runId string) { openRun(runId, nil) })

	// Task selected (definitions table or run dashboard) → load logs into both
	// the dashboard preview pane and the logs tab, and tail while it runs.
	openTask := func(taskId string) {
		debugutil.Tag("FZ-evt", "Tasks.OnSelected START taskId=%s", taskId)
		defer debugutil.Tag("FZ-evt", "Tasks.OnSelected END taskId=%s", taskId)
		store.SelectTask(taskId)
		dagId := store.SelectedDAG()
		runId := store.SelectedRun()
		if runId == "" {
			mainLayout.StatusBar().SetStatus(fmt.Sprintf("[yellow]Task %s selected. Select a DAG run to view logs.[-]", taskId))
			mainLayout.Logs().SetMessage("Task logs require a selected DAG run")
			return
		}

		ti, ok := models.PickInstance(store.GetTaskInstances(dagId, runId), taskId)
		if !ok {
			ti = models.TaskInstance{DagId: dagId, RunId: runId, TaskId: taskId, MapIndex: -1}
		}
		logs.Open(ti)
	}
	mainLayout.Tasks().SetOnSelected(openTask)
	mainLayout.Tasks().Grid().SetOnSelected(func(runId, taskId string) {
		dagId := store.SelectedDAG()
		tis := mainLayout.Tasks().Grid().InstancesOf(runId)
		if len(tis) > 0 {
			store.SetTaskInstances(dagId, runId, tis) // shown until the fresh ones arrive
		}
		_, ran := models.PickInstance(tis, taskId)
		openRun(runId, func() {
			// The log depends on the latest try, which the grid may not know yet.
			// By now the user may have picked something else.
			if ran && store.SelectedDAG() == dagId && store.SelectedRun() == runId && store.SelectedTask() == "" {
				openTask(taskId)
			}
		})
		if ran {
			mainLayout.Execution().FocusTask(taskId)
			mainLayout.Execution().SetLogMessage("Loading logs...")
		}
	})

	mainLayout.Failures().SetOnSelected(func(ti models.TaskInstance) {
		if !openDAG(ti.DagId) {
			return
		}
		mainLayout.ShowMonitor(layout.MonitorFailures) // the way back to the next failure
		openRun(ti.RunId, func() {
			if store.SelectedDAG() == ti.DagId && store.SelectedRun() == ti.RunId && store.SelectedTask() == "" {
				mainLayout.Execution().FocusTask(ti.TaskId)
				store.SelectTask(ti.TaskId)
				logs.Open(ti) // this very instance, not the task's first failed one
			}
		})
		mainLayout.Execution().SetLogMessage("Loading logs...")
	})
	actions := &taskActions{
		client: client, store: store, post: dispatcher.Post, layout: mainLayout, logs: logs, watch: watch,
		webBase: cfg.Airflow.BaseURL, copy: clipboard.Copy,
		open: func(dagId, runId string) {
			if openDAG(dagId) {
				openRun(runId, nil)
			}
		},
		refresh: func(dagId, runId string) {
			ctx := context.Background()
			go fetchRuns(ctx, dagId)
			go loadRun(dagId, runId)
			fetchTaskInstances(ctx, dagId, runId)
			dispatcher.Post(func() {
				logs.Rerun(dagId, runId)
				syncFailures()
			})
		},
	}

	progress := app.NewBackfillProgress(client)
	refreshBackfills := func(dagId string) {
		bfs, err := progress.Load(context.Background(), dagId, time.Now())
		if err != nil {
			log.Printf("[ERROR] ListBackfills: %v", err)
			return
		}
		store.SetBackfills(dagId, bfs)
	}
	backfills := &backfillActions{
		client: client, store: store, post: dispatcher.Post, layout: mainLayout, poller: poller,
		calendar: app.NewRunCalendar(client), pollEvery: 10 * time.Second,
	}
	backfills.refresh = func(dagId string) {
		refreshBackfills(dagId)
		fetchRuns(context.Background(), dagId)
		dispatcher.Post(func() { backfills.SyncCalendar(false) })
	}
	mainLayout.Backfills().Calendar().SetOnOpen(func(run models.DAGRun) { openRun(run.RunId, nil) })
	store.Subscribe(state.EventTabChanged, func(_ any) {
		dispatcher.Post(func() { backfills.SyncCalendar(false) })
	})
	store.Subscribe(state.EventDAGSelected, func(_ any) {
		dispatcher.Post(func() { backfills.SyncCalendar(false) })
	})

	// Backfills view selection callback
	mainLayout.Backfills().SetOnSelected(func(id int) {
		store.SelectBackfill(id)
	})

	// ---------- Keybindings ----------

	kb := ui.NewKeyBindings(tviewApp, mainLayout, store)

	// mayWrite reports whether actions are allowed, and tells the user if not. The
	// client refuses them anyway; this saves filling in a form for nothing.
	mayWrite := func() bool {
		if client.ReadOnly() {
			mainLayout.StatusBar().SetStatus("[yellow]Read-only mode: nothing was changed.[-]")
		}
		return !client.ReadOnly()
	}

	kb.SetOnTrigger(func(dagId string) {
		if !mayWrite() {
			return
		}
		mainLayout.ShowTriggerModal(dagId, func(params layout.TriggerParams) {
			go func() {
				ctx := context.Background()
				body := map[string]any{
					"logical_date": params.LogicalDate,
				}
				if params.Conf != "" && params.Conf != "{}" {
					var conf map[string]any
					if err := json.Unmarshal([]byte(params.Conf), &conf); err == nil {
						body["conf"] = conf
					}
				}
				run, err := client.TriggerDAGRun(ctx, dagId, body)
				dispatcher.Post(func() {
					if err != nil {
						mainLayout.StatusBar().SetError(fmt.Sprintf("Trigger failed: %v", err))
					} else {
						watch.Triggered(*run)
						mainLayout.StatusBar().SetStatus(fmt.Sprintf("[green]DAG %s triggered[-]", dagId))
					}
				})
			}()
		})
	})

	kb.SetOnPause(func(dagId string) {
		if !mayWrite() {
			return
		}
		var dag models.DAG
		for _, d := range store.GetDAGs() {
			if d.DagId == dagId {
				dag = d
				break
			}
		}
		action := "Pause"
		if dag.IsPaused {
			action = "Unpause"
		}
		mainLayout.ShowConfirmModal(
			fmt.Sprintf(" %s DAG ", action),
			fmt.Sprintf("%s DAG [yellow]%s[-]?", action, dagId),
			func() {
				go func() {
					ctx := context.Background()
					var err error
					if dag.IsPaused {
						err = client.UnpauseDAG(ctx, dagId)
					} else {
						err = client.PauseDAG(ctx, dagId)
					}
					dispatcher.Post(func() {
						if err != nil {
							mainLayout.StatusBar().SetError(fmt.Sprintf("%s failed: %v", action, err))
						} else {
							mainLayout.StatusBar().SetStatus(fmt.Sprintf("[green]DAG %s %sd[-]", dagId, strings.ToLower(action)))
						}
					})
				}()
			},
		)
	})

	kb.SetOnBackfill(backfills.Open)
	kb.SetOnCalendar(func() {
		updateHints()
		backfills.SyncCalendar(false)
	})
	kb.SetOnCalendarTurn(backfills.Turn)
	kb.SetOnCalendarRefresh(func() { backfills.SyncCalendar(true) })

	kb.SetOnBackfillCancel(func(id int) {
		if !mayWrite() {
			return
		}
		mainLayout.ShowBackfillCancelModal(id, func() {
			go func() {
				if err := client.CancelBackfill(context.Background(), id); err != nil {
					dispatcher.Post(func() {
						mainLayout.StatusBar().SetError("cancel: " + err.Error())
					})
					return
				}
				// Optimistic refresh.
				refreshBackfills(store.SelectedDAG())
			}()
		})
	})

	kb.SetOnBackfillPause(func(id int) {
		if !mayWrite() {
			return
		}
		go func() {
			if err := client.PauseBackfill(context.Background(), id); err != nil {
				dispatcher.Post(func() {
					mainLayout.StatusBar().SetError("pause: " + err.Error())
				})
			}
		}()
	})

	kb.SetOnBackfillUnpause(func(id int) {
		if !mayWrite() {
			return
		}
		go func() {
			if err := client.UnpauseBackfill(context.Background(), id); err != nil {
				dispatcher.Post(func() {
					mainLayout.StatusBar().SetError("unpause: " + err.Error())
				})
			}
		}()
	})

	kb.SetOnMonitorWindow(func(delta int) {
		switch mainLayout.MonitorPage() {
		case layout.MonitorFleet:
			mainLayout.Fleet().CycleWindow(delta)
			return
		case layout.MonitorFailures:
			mainLayout.Failures().CycleWindow(delta)
			syncFailures()
			return
		}
		mainLayout.Monitor().CycleWindow(delta)
		refreshMonitor()
	})
	kb.SetOnMonitorRefresh(func() {
		switch mainLayout.MonitorPage() {
		case layout.MonitorFleet:
			runWindow.Reset()
			go fetchRollup(context.Background())
			return
		case layout.MonitorFailures:
			mainLayout.Failures().ForgetErrors()
			syncFailures()
			return
		}
		refreshMonitor()
	})
	kb.SetOnGridOpened(refreshGrid)
	kb.SetOnMonitorPage(syncFailures)
	kb.SetOnLogTry(logs.SwitchTry)
	kb.SetOnRerun(actions.Rerun)
	kb.SetOnWhy(actions.Why)
	kb.SetOnAssets(actions.Assets)
	kb.SetOnCopyURL(actions.CopyURL)
	kb.SetOnCopyText(actions.CopyText)
	kb.SetOnLogLevel(logs.NextLevel)
	kb.SetOnImportErrors(func() {
		mainLayout.ShowLongText(" Import errors ", views.DescribeImportErrors(importErrors))
	})

	kb.SetOnRefresh(func() {
		runWindow.Reset()
		runHistory.Reset()
		ctx := context.Background()
		for _, fetch := range []func(context.Context){fetchDAGs, fetchRollup, fetchHealth, fetchPools, fetchImportErrors} {
			go fetch(ctx)
		}
		dagId, runId := store.SelectedDAG(), store.SelectedRun()
		if dagId != "" {
			go fetchRuns(ctx, dagId) // its update event also refreshes the monitor tab
		}
		if runId != "" {
			go fetchTaskInstances(ctx, dagId, runId)
		}
		mainLayout.StatusBar().SetStatus("Refresh requested " + time.Now().Format("15:04:05"))
	})

	kb.Install()

	// ---------- Polling ----------

	dagInterval := app.ParseDuration(cfg.UI.RefreshIntervals.DAGs, 5*time.Second)
	healthInterval := app.ParseDuration(cfg.UI.RefreshIntervals.Health, 10*time.Second)
	poolsInterval := app.ParseDuration(cfg.UI.RefreshIntervals.Pools, 10*time.Second)
	runsInterval := app.ParseDuration(cfg.UI.RefreshIntervals.Runs, 3*time.Second)
	tasksInterval := app.ParseDuration(cfg.UI.RefreshIntervals.Tasks, 2*time.Second)

	poller.Fixed(dagInterval, true, fetchDAGs)
	poller.Fixed(dagInterval, true, fetchRollup)
	poller.Fixed(healthInterval, true, fetchHealth)
	poller.Fixed(poolsInterval, true, fetchPools)
	poller.Fixed(30*time.Second, true, fetchImportErrors)

	// Dynamic: Runs (restart on DAG selection)
	store.Subscribe(state.EventDAGSelected, func(_ any) {
		dagId := store.SelectedDAG()
		poller.Restart("runs", runsInterval, func(ctx context.Context) { fetchRuns(ctx, dagId) })
	})

	// Dynamic: TaskInstances (restart on Run selection)
	store.Subscribe(state.EventRunSelected, func(_ any) {
		runId := store.SelectedRun()
		dagId := store.SelectedDAG()
		poller.Restart("tasks", tasksInterval, func(ctx context.Context) { fetchTaskInstances(ctx, dagId, runId) })
	})

	// Backfills poller — runs only when the backfills tab is active AND a DAG is selected.
	backfillsInterval := 5 * time.Second
	startBackfillsPoll := func() {
		dagId := store.SelectedDAG()
		if dagId == "" {
			return
		}
		// 1) Stale-while-revalidate: show cached data instantly if available.
		if cached, ok := bfCache.GetBackfills(dagId); ok {
			store.SetBackfills(dagId, cached)
		}

		// 2) One-shot fresh fetch so first-entry isn't blank for 5s.
		fetch := func(ctx context.Context) {
			bfs, err := progress.Load(ctx, dagId, time.Now())
			if err != nil {
				log.Printf("[ERROR] ListBackfills: %v", err)
				return
			}
			bfCache.PutBackfills(dagId, bfs)
			store.SetBackfills(dagId, bfs)
		}
		go fetch(context.Background())

		// 3) Periodic refresh.
		poller.Restart("backfills", backfillsInterval, fetch)
	}
	store.Subscribe(state.EventTabChanged, func(_ any) {
		if store.ActiveTab() == "backfills" {
			startBackfillsPoll()
		} else {
			go poller.StopSub("backfills")
		}
	})
	store.Subscribe(state.EventDAGSelected, func(_ any) {
		go poller.StopSub("tasks")
		if store.ActiveTab() == "backfills" {
			startBackfillsPoll()
		}
	})

	// One-shot fetches for Connections, Variables, Config (loaded once at startup)
	go func() {
		ctx := context.Background()

		conns, err := client.GetConnections(ctx, &api.ListOptions{Limit: 100})
		if err == nil {
			dispatcher.Post(func() { mainLayout.Connections().Update(conns.Connections) })
		}

		vars, err := client.GetVariables(ctx, &api.ListOptions{Limit: 100})
		if err == nil {
			dispatcher.Post(func() { mainLayout.Variables().Update(vars.Variables) })
		}

		afCfg, err := client.GetConfig(ctx)
		if err == nil {
			dispatcher.Post(func() { mainLayout.Config().Update(afCfg) })
		}
	}()

	// Show connection status in header
	mainLayout.Header().SetServer(cfg.Server, cfg.Airflow.ReadOnly)
	mainLayout.Header().SetConnection(cfg.Airflow.BaseURL, true)

	if err := tviewApp.SetRoot(mainLayout.Root(), true).EnableMouse(true).Run(); err != nil {
		log.Fatalf("error running application: %v", err)
	}
}

func countDAGActivity(dags []models.DAG) (active, inactive int) {
	for _, d := range dags {
		if d.IsPaused {
			inactive++
		} else {
			active++
		}
	}
	return active, inactive
}

// withLastRunState left-joins the cluster rollup onto a DAG slice, populating
// each DAG's LastRunState (used by the DAG list's failed-row highlight). dags is
// a fresh copy from GetDAGs, so in-place mutation is safe.
func withLastRunState(dags []models.DAG, rollup map[string]string) []models.DAG {
	for i := range dags {
		dags[i].LastRunState = rollup[dags[i].DagId]
	}
	return dags
}

// windowLabel renders a lookback duration compactly: whole-day windows as "Nd",
// otherwise the raw Go duration string.
func windowLabel(d time.Duration) string {
	hours := int(d.Hours())
	if hours > 0 && hours%24 == 0 {
		return fmt.Sprintf("%dd", hours/24)
	}
	return d.String()
}

func selectedRun(store *state.Store) models.DAGRun {
	return knownRun(store, store.SelectedDAG(), store.SelectedRun())
}

// knownRun returns what is known about a run, which may be no more than its name.
func knownRun(store *state.Store, dagId, runId string) models.DAGRun {
	// A run opened from another screen may be older than the DAG's own list.
	recent, _ := store.GetRecentRuns()
	for _, r := range slices.Concat(store.GetDAGRuns(dagId), recent) {
		if r.DagId == dagId && r.RunId == runId {
			return r
		}
	}
	return models.DAGRun{DagId: dagId, RunId: runId}
}

func newHistoryCache(cfg app.Config) cache.Cache {
	if !cfg.Cache.Enabled {
		return cache.NewMemory(30 * time.Second)
	}
	retention := app.ParseDuration(cfg.Cache.Retention, 30*24*time.Hour)
	c, err := cache.NewSQLite(cfg.Cache.Path, cache.Options{
		Retention:   retention,
		WriteBuffer: cfg.Cache.WriteBuffer,
	})
	if err == nil {
		return c
	}
	if !cfg.Cache.FallbackToMemory {
		log.Fatalf("sqlite cache: %v", err)
	}
	log.Printf("[ERROR] sqlite cache disabled, falling back to memory: %v", err)
	return cache.NewMemory(30 * time.Second)
}

func cacheDAGRunsByDAG(c cache.Cache, runs []models.DAGRun) {
	byDAG := make(map[string][]models.DAGRun)
	for _, run := range runs {
		if run.DagId == "" {
			continue
		}
		byDAG[run.DagId] = append(byDAG[run.DagId], run)
	}
	for dagId, dagRuns := range byDAG {
		c.PutDAGRuns(dagId, dagRuns)
	}
}
