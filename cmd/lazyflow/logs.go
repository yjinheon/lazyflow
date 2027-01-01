package main

import (
	"context"
	"fmt"
	"log"
	"strings"
	"time"

	"github.com/yjinheon/lazyflow/internal/api"
	"github.com/yjinheon/lazyflow/internal/app"
	"github.com/yjinheon/lazyflow/internal/state"
	"github.com/yjinheon/lazyflow/internal/ui/layout"
	"github.com/yjinheon/lazyflow/internal/ui/views"
	"github.com/yjinheon/lazyflow/pkg/airflow/models"
)

const logPoll = "exec-logs"

// logPane drives the two log panels: the preview on the run dashboard and the
// Logs tab. It shows the latest try and follows it until it ends, unless the
// user picks an older one. All fields belong to the UI goroutine, and so do the
// methods.
type logPane struct {
	client *api.Client
	store  *state.Store
	post   func(func())
	layout *layout.MainLayout
	poller *app.Poller
	every  time.Duration // how often to read the log of an unfinished try

	open   bool
	ti     models.TaskInstance // as it was when opened; see latest
	pinned int                 // an older try the user picked; 0 follows the latest
	tries  []models.TaskInstance
	seq    int // drops results that arrive after the user moved on

	text  string      // the log as read; empty while there is none
	level views.Level // the lines to show; it stays when another log is opened
	shown string      // the markup on screen; empty for a message
}

// latest returns the freshest copy of ti. It is safe on any goroutine.
func (p *logPane) latest(ti models.TaskInstance) models.TaskInstance {
	for _, t := range p.store.GetTaskInstances(ti.DagId, ti.RunId) {
		if t.TaskId == ti.TaskId && t.MapIndex == ti.MapIndex {
			return t
		}
	}
	return ti
}

// Close forgets the task, e.g. because another run was selected.
func (p *logPane) Close(message string) {
	p.open = false
	p.seq++
	p.text = ""
	p.poller.StopSub(logPoll)
	p.title("")
	p.message(message)
}

// Open shows the log of a task instance.
func (p *logPane) Open(ti models.TaskInstance) {
	p.open, p.ti, p.pinned, p.tries = true, ti, 0, nil
	p.show()
}

// SwitchTry moves to an older (-1) or newer (+1) try, stopping at either end.
func (p *logPane) SwitchTry(delta int) {
	if !p.open {
		return
	}
	newest := p.latest(p.ti).TryNumber
	current := p.pinned
	if current == 0 {
		current = newest
	}
	next := min(max(current+delta, 1), newest)
	if next == current || newest == 0 {
		return
	}
	p.pinned = next
	if next == newest {
		p.pinned = 0
	}
	p.show()
}

// Rerun picks up the next try after tasks of a run were reset. The caller must
// have stored the run's new task instances.
func (p *logPane) Rerun(dagId, runId string) {
	if p.open && p.pinned == 0 && p.ti.DagId == dagId && p.ti.RunId == runId {
		p.tries = nil
		p.show()
	}
}

func (p *logPane) show() {
	p.seq++
	p.text = ""
	seq, opened, pinned := p.seq, p.ti, p.pinned
	ti := p.latest(opened)
	p.message("Loading logs...")
	if ti.TryNumber == 0 {
		p.message("This task has not started yet. Press w on it to see why.")
	}
	if ti.TryNumber > 1 && len(p.tries) < ti.TryNumber {
		p.tries = nil // the last one it knows was still running
		go func() {
			tries, err := p.client.GetTaskTries(context.Background(), ti)
			if err != nil {
				log.Printf("[ERROR] GetTaskTries: %v", err)
				return
			}
			p.post(func() {
				if p.open && p.ti == opened {
					p.tries = tries
					p.renderTitle()
				}
			})
		}()
	}

	p.renderTitle()

	fetch := func(ctx context.Context) {
		ti := p.latest(opened)
		try := pinned
		if try == 0 {
			try = ti.TryNumber
		}
		if try == 0 {
			return // nothing to read until it starts
		}
		taskLog, err := p.client.GetTaskLogs(ctx, ti.DagId, ti.RunId, ti.TaskId, ti.MapIndex, try)
		if ctx.Err() != nil {
			return
		}
		if err != nil {
			log.Printf("[ERROR] GetTaskLogs: %v", err)
		}
		p.post(func() {
			if p.seq != seq {
				return
			}
			p.renderTitle()
			switch {
			case err != nil:
				p.text, p.shown = "", ""
				p.layout.Logs().SetError(err.Error())
				p.layout.Execution().SetLogError(err.Error())
			case taskLog.Text == "":
				p.text = ""
				p.message("The log is empty.")
			case taskLog.Text != p.text:
				p.text = taskLog.Text
				p.render()
			}
			if pinned == 0 && !unfinished(ti.State) {
				p.poller.StopSub(logPoll) // this read came after the end
			}
		})
	}
	go fetch(context.Background())
	if pinned == 0 && unfinished(ti.State) {
		p.poller.Restart(logPoll, p.every, fetch)
	} else {
		p.poller.StopSub(logPoll)
	}
}

// render shows the lines of the log at the chosen level. It prepares them off the UI
// goroutine, as highlighting is CPU-bound.
func (p *logPane) render() {
	seq, text, level := p.seq, p.text, p.level
	go func() {
		lines := views.FilterLogs(text, level)
		markup := views.HighlightLogs(lines)
		p.post(func() {
			if p.seq != seq || p.text != text || p.level != level {
				return
			}
			if strings.TrimSpace(lines) == "" {
				p.message("This log has no " + level.Label() + " lines. Press e for another level.")
				return
			}
			if markup == p.shown {
				return // it must not scroll the reader away
			}
			p.shown = markup
			p.layout.Logs().SetHighlighted(markup)
			p.layout.Execution().SetHighlightedLogs(markup)
		})
	}()
}

// NextLevel narrows the log to more severe lines, and after errors shows all again.
func (p *logPane) NextLevel() {
	if !p.open {
		return
	}
	p.level = p.level.Next()
	p.renderTitle()
	if p.text != "" {
		p.render()
	}
}

// CopyText returns the lines of the log at the chosen level.
func (p *logPane) CopyText() string {
	return views.FilterLogs(p.text, p.level)
}

func unfinished(state string) bool {
	switch state {
	case "success", "failed", "upstream_failed", "skipped", "removed":
		return false
	}
	return true
}

func (p *logPane) message(text string) {
	p.shown = ""
	p.layout.Logs().SetMessage(text)
	p.layout.Execution().SetLogMessage(text)
}

func (p *logPane) title(text string) {
	p.layout.Logs().SetLogTitle(text)
	p.layout.Execution().SetLogTitle(text)
}

func (p *logPane) renderTitle() {
	ti := p.latest(p.ti)
	try, newest := p.pinned, ti.TryNumber
	if try == 0 {
		try = newest
	}
	text := views.InstanceLabel(ti)
	if newest > 1 {
		text += fmt.Sprintf(" - try %d of %d", try, newest)
		if try != newest { // the newest one's state is on screen already
			for _, t := range p.tries {
				if t.TryNumber == try {
					text += " " + t.State
				}
			}
		}
		text += " - [ older, ] newer"
	}
	if label := p.level.Label(); label != "" {
		text = label + " - " + text
	}
	p.title(text)
}
