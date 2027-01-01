# Lazyflow

Lazyflow is a terminal UI designed to simplify and accelerate interactions with **Apache Airflow 3** clusters.

![Lazyflow demo: search a DAG, inspect run health, drill into task logs, and view lineage](lazyflow-demo.gif)

## Features

- **Cluster overview** — a KPI bar at the top shows cluster-wide DAG counts
  (Active / Paused / Running / Success / Failed) over a configurable rollup window.
- **DAG list** with live filtering (active / all / failed) and search.
- **Drill-down navigation** — DAG → run → task → logs. Picking a run turns the
  Tasks tab into a live run dashboard: tasks in dependency order with a duration
  bar and a comparison to their usual time, plus detail, DAG graph and log.
  `Esc` walks back up.
- **Ten tabs**: Runs, Tasks, Logs, Code, Lineage, Monitor, Backfills,
  Connections, Variables, Config — plus a Help keymap page.
- **Syntax highlighting** for DAG source, and colour-coded task logs
  (level, timestamp, logger, plus Rich markup printed by your DAGs).
- **DAG run gantt** — press `T` for a full-screen timeline of every DAG's runs over
  6h, 24h or 7d.
- **Run grid** — press `g` on Tasks for tasks × the last 20 runs. A task that keeps
  failing shows as a line; `Enter` on a cell opens that task's log.
- **Fleet** — the Monitor tab lists every unpaused DAG by success rate, worst first,
  and flags runs that take at least twice their usual time.
- **Failures** — press `g` on Monitor for the failed tasks of all DAGs, newest
  first, each with its error. `Enter` opens the log.
- **Rerun** — `x` reruns a run or a task. It first lists exactly which tasks will
  run again, and nothing happens until you press `Enter`.
- **Why is it waiting** — `w` on a task shows what keeps it from running: upstream
  tasks, a full pool, a paused DAG and so on.
- **What triggered this run** — `u` shows the runs that led to this one through an
  asset, and those it triggered in turn. `Enter` jumps to them.
- **Import errors** — the header counts DAG files Airflow could not load; `E` shows
  their tracebacks.
- **Log levels** — `e` narrows a log to INFO, WARN or ERROR and above. A traceback stays
  with its error.
- **Copy** — `y` copies the log as filtered, the DAG's code, or the table on the
  Connections, Variables and Config tabs. `Y` copies the link to the task, run or DAG in
  Airflow's own UI. Both work over SSH. The terminal must allow OSC 52; inside tmux, set
  `set -g allow-passthrough on`. At most the last 64 KB are copied. Config values are
  copied in full, also where the screen cuts them off.
- **Bell** when a run you opened or started ends, even while you look at another DAG.
- **Logs of every try**, with the Python traceback. `[` and `]` switch tries.
- **Lineage graph** toggle for the Lineage tab.
- **DAG actions** — trigger, pause/unpause, and backfill straight from the UI.
- **Backfill preview** — `b` lists the runs Airflow would create before it creates
  any; `y` creates them. Choose missing dates only, failed ones too, or all of them.
- **Run calendar** — `g` on Backfills shows for each date whether the DAG ran,
  failed or never ran, by partition where the DAG has partitions. Pick a date, or a
  range with `v`, and press `b` to backfill it. Partitions are by UTC date, as in
  Airflow; other DAGs use your local time zone. Missing dates are shown for cron
  schedules of at most 24 runs a day.
- **Backfill management** — pause, unpause, and cancel running backfills.
- **Cluster / pool panel** with a compact-vs-table view toggle.
- **Auto-refresh** with per-resource intervals; manual refresh on demand.

## Installation

### Prerequisites

- Go 1.25 or higher
- (Optional) [`just`](https://github.com/casey/just) as the task runner

### Build from Source

1. Clone the repository:
   ```bash
   git clone https://github.com/yjinheon/lazyflow.git
   cd lazyflow
   ```

2. Build the binary:
   ```bash
   just build         # or: go build -o lazyflow ./cmd/lazyflow/
   ```

3. Run the application:
   ```bash
   just run           # or: ./lazyflow
   
   ```

Common `just` tasks: `build`, `run`, `dev` (build + run), `test`, `lint`, `tidy`, `clean`.

## Configuration

Lazyflow talks to Airflow's REST API v2 and manages JWT auth internally, so it
only needs a base URL and credentials.

Config is loaded in this precedence order (later sources win):

1. `configs/default.yaml` (project-local), if present
2. `~/.config/lazyflow/config.yaml`
3. Environment overrides (always win):
   `AIRFLOW_BASE_URL`, `AIRFLOW_USERNAME`, `AIRFLOW_PASSWORD`,
   `AIRFLOW_TOKEN` (setting a token forces auth type to `token`)

A later file only changes the settings it contains, with two exceptions that keep
credentials with their server:

- `auth` is taken whole from one file, never mixed. A file that sets another `base_url`
  needs its own `auth`, and `auth` needs a `base_url` next to it if an earlier file
  already set one.
- An entry under `servers` is taken whole from the last file that has it, `read_only`
  included.

Example `configs/default.yaml`:

```yaml
airflow:
  base_url: 'http://localhost:28080'
  timeout: '30s'
  auth:
    type: basic            # "basic" or "token"
    username: 'airflow'
    password: 'airflow'

ui:
  theme: dark
  refresh_intervals:
    dags: '5s'
    runs: '3s'
    tasks: '2s'
    logs: '1s'
    health: '10s'
  # Lookback window for the cluster KPI bar + per-DAG run counts.
  # Go duration (max unit 'h'); 7 days = 168h, 14 days = 336h.
  rollup_window: '168h'
  # Ring the terminal when a run you opened or started ends.
  bell: true
```

### Several servers

Add a `servers` section with the same settings and pick one at start with
`lazyflow -server prod`:

```yaml
servers:
  prod:
    base_url: 'https://airflow.example.com'
    read_only: true        # lazyflow never changes anything there
    auth:
      username: 'viewer'
      password: '...'
```

A server chosen by name is used as written; the `AIRFLOW_*` variables only apply
without `-server`. Each has its own cache file.

`read_only: true`, also allowed under `airflow`, or the `-read-only` option turns off
trigger, pause, rerun and backfill. Their previews still work. The header then says
`READ-ONLY`. A server in `servers` does not take the setting over from `airflow`.

A runtime debug log is written to `lazyflow.log` in the working directory
(recreated on each launch).

## Keybindings

### Global

| Key | Action |
| --- | --- |
| Ctrl+C | Quit |
| F5 | Refresh |
| Esc | Back up one level (logs → tasks → runs); elsewhere, focus the DAG list |
| Tab / Shift+Tab | Cycle panels: DAG list → filters → DAG info → cluster → active tab |
| / | Search DAGs |
| ? | Show help keymap |

### Tabs

Number keys work anywhere, including inside a run drill-down.

| Key | View |
| --- | --- |
| 1 | Runs |
| 2 | Tasks (run dashboard when a run is selected) |
| 3 | Logs |
| 4 | Code |
| 5 | Lineage |
| 6 | Monitor |
| 7 | Backfills |
| 8 | Connections |
| 9 | Variables |
| 0 | Config |
| B | Backfills (alias) |
| g | With focus in the tab: Tasks: grid of the last 20 runs. Monitor: all DAGs (fleet), failures, the selected DAG. Backfills: calendar. Lineage: graph |
| T | DAG run gantt, full screen (`[` / `]` window, Enter opens the DAG's runs, Esc closes) |
| Shift+← / Shift+→ | Previous / next tab |
| < / > | Previous / next tab (for terminals that swallow Shift+arrows) |

### Navigation

Bare arrow keys belong to the focused widget, so only Shift+arrow cycles tabs.

| Key | Action |
| --- | --- |
| j / k · ↑ / ↓ | Move up / down |
| h / l · ← / → | Scroll columns left / right |
| g / G | Jump to top / bottom (`g` switches views inside the Tasks, Monitor and Lineage tabs) |
| PgUp / PgDn | Page up / down |
| Enter | Select / drill down |

### DAG Actions

| Key | Action |
| --- | --- |
| t | Trigger selected DAG run |
| p | Pause / unpause selected DAG |
| b | Backfill selected DAG |

### Task Actions

These act on the row or cell under the cursor, with focus in the tab.

| Key | Action |
| --- | --- |
| x | Rerun the run (Runs) or task (Tasks, Logs, Monitor failures) after a preview. In the preview, `f` limits it to failed tasks and `d` includes everything downstream |
| w | Show why the task is not running (Tasks) |
| u | Show the runs linked to this one by assets, before and after it; Enter jumps there (Runs, Tasks, Logs, Monitor failures) |
| Y | Copy the address of the task, run or DAG in Airflow's own UI |
| y | Copy what the tab shows: the log at its level (Tasks, Logs), code, connections, variables or config |
| E | Show the DAG files Airflow could not load |
| [ / ] | Log of an older / newer try (Tasks, Logs) |
| e | Show only log lines from INFO, WARN or ERROR up, or all again (Tasks, Logs) |

### Backfill Actions (Backfills tab)

| Key | Action |
| --- | --- |
| p / u | Pause / unpause selected backfill |
| c | Cancel selected backfill |

With the calendar open (`g`):

| Key | Action |
| --- | --- |
| h j k l · arrows | Move by day / week |
| v | Start or drop a range |
| b | Backfill the selected date or range |
| Enter | Open the date's run |
| [ / ] | 12 weeks back / forward |
| r | Look up missing dates again |

### Monitor Tab

| Key | Action |
| --- | --- |
| [ / ] | Previous / next time window |
| r | Refresh dashboard |

### DAG Filters

| Key | Action |
| --- | --- |
| a | Active DAGs only |
| A | All DAGs |
| f | Failed DAGs only |
| ← / → on the KPI bar | All / active / paused / run-state filters |

### Focus

| Key | Action |
| --- | --- |
| d | Focus DAG list |
| i | Focus DAG info panel (scrollable) |
| o | Focus cluster panel (press again to toggle pool compact/table) |

### Modal Actions

| Key | Action |
| --- | --- |
| Esc | Close without running |
| Enter | Submit when focused outside a JSON text area |
| Ctrl+J / Ctrl+M | Submit from anywhere in the form |
| y / e | In a backfill preview: create the listed runs / back to the form |

## Acknowledgements

This project is inspired by kdash,k9s, and lazygit.

- https://github.com/kdash-rs/kdash
- https://github.com/derailed/k9s
- https://github.com/jesseduffield/lazygit
