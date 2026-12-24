package views

import (
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/yjinheon/lazyflow/internal/ui/theme"
	"github.com/yjinheon/lazyflow/pkg/airflow/models"
)

// Cell is one rendered character.
type Cell struct {
	Char  rune
	Color string // theme color token; empty = no markup
}

// runPaintOrder decides which run shows when several share one cell: later wins,
// so a short failure never disappears under its neighbours.
func runPaintOrder(state string) int {
	switch state {
	case "failed":
		return 3
	case "running":
		return 2
	case "success":
		return 1
	default:
		return 0
	}
}

// renderRunCells draws one row of runs over [from, to). Every run that touches
// the window gets at least one cell, and a run that starts right after another
// opens with a half block so the two stay distinguishable. Runs that have not
// started are left out.
func renderRunCells(runs []models.DAGRun, from, to time.Time, width int) []Cell {
	if width <= 0 || !to.After(from) {
		return nil
	}
	ordered := append([]models.DAGRun(nil), runs...)
	sort.SliceStable(ordered, func(i, j int) bool {
		a, b := runPaintOrder(ordered[i].State), runPaintOrder(ordered[j].State)
		if a != b {
			return a < b
		}
		return ordered[i].StartDate.Before(ordered[j].StartDate)
	})

	const nobody = -1
	owner := make([]int, width)
	for i := range owner {
		owner[i] = nobody
	}
	column := func(t time.Time) float64 {
		return float64(t.Sub(from)) / float64(to.Sub(from)) * float64(width)
	}
	for i, r := range ordered {
		start, end, ok := runSpan(r, to)
		if !ok || end.Before(from) || start.After(to) {
			continue
		}
		first := min(max(int(column(start)), 0), width-1)
		last := column(end)
		for c := first; c < width && (c == first || float64(c) < last); c++ {
			owner[c] = i
		}
	}

	cells := make([]Cell, width)
	for c, i := range owner {
		if i == nobody {
			cells[c] = Cell{Char: ' '}
			continue
		}
		char := '█'
		if c > 0 && owner[c-1] != nobody && owner[c-1] != i {
			char = '▐'
		}
		cells[c] = Cell{Char: char, Color: stateColor(ordered[i].State)}
	}
	return cells
}

// runSpan returns when a run was executing; an unfinished one extends to now.
func runSpan(r models.DAGRun, now time.Time) (start, end time.Time, ok bool) {
	if r.StartDate.IsZero() {
		return start, end, false
	}
	if r.EndDate.IsZero() {
		return r.StartDate, now, true
	}
	return r.StartDate, r.EndDate, true
}

// timeAxisSteps are tick distances in hours that divide a day evenly.
var timeAxisSteps = []int{1, 2, 3, 6, 12, 24, 48}

// renderTimeAxis labels round local times: clock times, and the date at midnight.
func renderTimeAxis(from, to time.Time, width int) string {
	const minGap = 8 // label plus breathing room
	if width <= 0 || !to.After(from) {
		return ""
	}
	perHour := float64(width) / to.Sub(from).Hours()
	step := timeAxisSteps[len(timeAxisSteps)-1]
	for _, s := range timeAxisSteps {
		if float64(s)*perHour >= minGap {
			step = s
			break
		}
	}

	line := []rune(strings.Repeat(" ", width))
	y, m, d := from.Date()
	for hour := 0; ; hour += step {
		t := time.Date(y, m, d, hour, 0, 0, 0, from.Location())
		if !t.Before(to) {
			break
		}
		if t.Before(from) {
			continue
		}
		label := t.Format("15:04")
		if t.Hour() == 0 {
			label = t.Format("01-02")
		}
		if at := int(t.Sub(from).Hours() * perHour); at+len(label) <= width {
			copy(line[at:], []rune(label))
		}
	}
	return string(line)
}

// stateColor maps Airflow state → theme color token (consumed by EmitRLE).
func stateColor(state string) string {
	switch state {
	case "success":
		return "success"
	case "failed":
		return "failed"
	case "running":
		return "running"
	case "upstream_failed":
		return "upstream"
	case "skipped", "removed":
		return "skipped"
	default:
		return "queued"
	}
}

// EmitRLE collapses adjacent same-color cells into one markup span.
func EmitRLE(cells []Cell) string {
	var b strings.Builder
	for i := 0; i < len(cells); {
		j := i
		for j < len(cells) && cells[j].Color == cells[i].Color {
			j++
		}
		if cells[i].Color != "" {
			fmt.Fprintf(&b, "[%s]", theme.GanttMarkupColor(cells[i].Color))
		}
		for _, c := range cells[i:j] {
			b.WriteRune(c.Char)
		}
		if cells[i].Color != "" {
			b.WriteString("[-]")
		}
		i = j
	}
	return b.String()
}
