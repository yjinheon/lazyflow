package views

import (
	"fmt"
	"slices"
	"strings"

	"github.com/gdamore/tcell/v2"
	"github.com/rivo/tview"
	"github.com/yjinheon/lazyflow/internal/ui/theme"
	"github.com/yjinheon/lazyflow/pkg/airflow/models"
)

// RerunTarget is what the user asked to run again.
type RerunTarget struct {
	DagId     string
	RunId     string
	Tasks     []models.TaskRef // empty means the whole run
	State     string           // current state of the target
	DAGPaused bool
	ReadOnly  bool // show the preview only
}

// RerunOptions widen or narrow a rerun.
type RerunOptions struct {
	OnlyFailed bool
	Downstream bool
}

// RerunView asks for confirmation before tasks run again. It always shows the
// exact task instances first, and accepts Enter only while that list belongs to
// the options on screen.
type RerunView struct {
	*tview.TextView
	target    RerunTarget
	options   RerunOptions
	preview   []models.TaskInstance
	ready     bool
	failure   string
	onPreview func(RerunOptions)
	onConfirm func(RerunOptions, []models.TaskInstance)
}

// NewRerunView shows target. onPreview must look up what options would rerun and
// answer through SetPreview; it is first called by Start.
func NewRerunView(target RerunTarget, onPreview func(RerunOptions), onConfirm func(RerunOptions, []models.TaskInstance)) *RerunView {
	v := &RerunView{
		TextView: tview.NewTextView().SetDynamicColors(true).SetWrap(false),
		target:   target, onPreview: onPreview, onConfirm: onConfirm,
	}
	// A failed task takes the tasks it blocked along. Rerunning anything else
	// stays with that task until the user asks for more.
	failed := target.State == "failed" || target.State == "upstream_failed"
	v.options = RerunOptions{OnlyFailed: failed, Downstream: failed && len(target.Tasks) > 0}
	v.SetBorder(true).SetTitle(" Rerun ").SetBorderColor(theme.ActiveTheme().StatusPaused)
	v.SetInputCapture(v.handle)
	v.render()
	return v
}

// Start asks for the first preview.
func (v *RerunView) Start() { v.change(v.options) }

func (v *RerunView) change(options RerunOptions) {
	v.options, v.preview, v.ready, v.failure = options, nil, false, ""
	v.render()
	v.ScrollToBeginning()
	v.onPreview(options)
}

// SetPreview answers onPreview. An answer for options that are no longer on
// screen is ignored.
func (v *RerunView) SetPreview(options RerunOptions, tis []models.TaskInstance, err error) {
	if options != v.options {
		return
	}
	v.preview, v.ready, v.failure = tis, err == nil, ""
	if err != nil {
		v.preview, v.failure = nil, err.Error()
	}
	v.render()
}

// blocked says why Enter does nothing, or "" when the rerun may go ahead.
func (v *RerunView) blocked() string {
	running := 0
	for _, ti := range v.preview {
		if ti.State == "running" || ti.State == "restarting" {
			running++
		}
	}
	switch {
	case v.failure != "":
		return "Airflow refused the preview: " + v.failure
	case !v.ready:
		return "Asking Airflow what would run again..."
	case len(v.preview) == 0 && v.options.OnlyFailed:
		return "Nothing here has failed. Press f to include other tasks."
	case len(v.preview) == 0:
		return "Nothing to run again."
	case v.target.ReadOnly:
		return "Read-only mode: these would run again, but it cannot be started here."
	case running > 0:
		return fmt.Sprintf("%d of these are running now. Wait until they finish.", running)
	}
	return ""
}

func (v *RerunView) handle(event *tcell.EventKey) *tcell.EventKey {
	switch {
	case event.Key() == tcell.KeyEnter:
		if v.blocked() == "" {
			v.onConfirm(v.options, slices.Clone(v.preview))
		}
		return nil
	case event.Key() == tcell.KeyRune && event.Rune() == 'f':
		v.change(RerunOptions{OnlyFailed: !v.options.OnlyFailed, Downstream: v.options.Downstream})
		return nil
	case event.Key() == tcell.KeyRune && event.Rune() == 'd' && len(v.target.Tasks) > 0:
		v.change(RerunOptions{OnlyFailed: v.options.OnlyFailed, Downstream: !v.options.Downstream})
		return nil
	}
	return event // scrolling
}

func (v *RerunView) render() {
	box := func(on bool) string {
		if on {
			return tview.Escape("[x]")
		}
		return "[ ]"
	}
	var b strings.Builder
	fmt.Fprintf(&b, " [yellow]DAG:[-]  %s\n [yellow]Run:[-]  %s\n [yellow]Task:[-] %s\n\n",
		tview.Escape(v.target.DagId), tview.Escape(v.target.RunId), tview.Escape(v.target.label()))
	fmt.Fprintf(&b, " [blue]f[-] %s only failed tasks\n", box(v.options.OnlyFailed))
	if len(v.target.Tasks) > 0 {
		fmt.Fprintf(&b, " [blue]d[-] %s include everything downstream\n", box(v.options.Downstream))
	}
	b.WriteString("\n")

	if reason := v.blocked(); reason != "" {
		fmt.Fprintf(&b, " [yellow]%s[-]\n [gray]Esc cancel[-]\n", tview.Escape(reason))
	} else {
		fmt.Fprintf(&b, " [::b]Enter[::-] reruns %s, [::b]Esc[::-] cancels\n", CountTasks(len(v.preview)))
	}
	if v.target.DAGPaused {
		b.WriteString(" [yellow]The DAG is paused: they wait until it is unpaused.[-]\n")
	}
	b.WriteString("\n")
	th := theme.ActiveTheme()
	for _, ti := range v.preview {
		sym, color := th.StatusStyle(ti.State)
		fmt.Fprintf(&b, "  [%s]%s %-15s[-] %s\n", theme.MarkupHex(color), sym, stateLabel(ti.State), tview.Escape(InstanceLabel(ti)))
	}
	v.SetText(b.String())
}

func (t RerunTarget) label() string {
	if len(t.Tasks) == 0 {
		return "all tasks of the run"
	}
	names := make([]string, len(t.Tasks))
	for i, ref := range t.Tasks {
		names[i] = InstanceLabel(models.TaskInstance{TaskId: ref.TaskId, MapIndex: ref.MapIndex})
	}
	if len(names) > 3 {
		return fmt.Sprintf("%s and %d more", strings.Join(names[:3], ", "), len(names)-3)
	}
	return strings.Join(names, ", ")
}

// CountTasks writes a number of tasks in words.
func CountTasks(n int) string {
	if n == 1 {
		return "1 task"
	}
	return fmt.Sprintf("%d tasks", n)
}
