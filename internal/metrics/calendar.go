package metrics

import (
	"slices"
	"strings"
	"time"

	"github.com/yjinheon/lazyflow/pkg/airflow/models"
)

// Slot is one date or partition a DAG has, or should have, a run for.
type Slot struct {
	Label string
	At    time.Time
	Run   *models.DAGRun // latest run; nil when there has been none
}

// CalendarPage names what a calendar shows: a DAG and how many times
// CalendarWeeks weeks to go back.
type CalendarPage struct {
	DagId string
	Back  int
}

// CalendarData is one page of a DAG's calendar.
type CalendarData struct {
	CalendarPage
	First     time.Time // the Monday it starts on, as midnight UTC of that date
	Today     time.Time // likewise
	Zone      *time.Location
	Days      Calendar
	Truncated bool   // the page has more runs than were read
	NoMissing string // why dates without a run are not known; empty if they are
}

// CalendarWeeks is the length of a page.
const CalendarWeeks = 12

// StateMissing is the state of a slot without a run.
const StateMissing = "missing"

func (s Slot) State() string {
	if s.Run == nil {
		return StateMissing
	}
	return s.Run.State
}

// Calendar maps a day, as midnight UTC of its date, to its slots in time order.
type Calendar map[time.Time][]Slot

// BuildCalendar sorts runs into calendar days. due is what Airflow would backfill
// with ReprocessFailed: dates that have no run or a failed one. The ones without a
// run become missing slots, except outside the DAG's start and end date.
func BuildCalendar(dag models.DAGDetails, runs []models.DAGRun, due []models.DryRunBackfill) Calendar {
	loc := dag.Location()
	slots := map[string]Slot{}
	for _, r := range runs {
		key, slot := "run "+r.RunId, Slot{Label: r.RunId, At: r.RunAfter, Run: &r}
		if r.PartitionKey != "" {
			key, slot.Label = "partition "+r.PartitionKey, r.PartitionKey
		} else if !r.LogicalDate.IsZero() {
			key, slot.At = dateKey(r.LogicalDate), r.LogicalDate
			slot.Label = r.LogicalDate.In(loc).Format("2006-01-02 15:04 MST")
		}
		// Of several runs for one partition Airflow goes by the last one started.
		if old, ok := slots[key]; !ok || r.StartDate.After(old.Run.StartDate) {
			slots[key] = slot
		}
	}
	for _, d := range due {
		key, slot := "partition "+d.PartitionKey, Slot{Label: d.PartitionKey}
		switch {
		case d.PartitionKey != "" && d.PartitionDate != nil:
			slot.At = *d.PartitionDate
		case d.LogicalDate != nil:
			key, slot.At = dateKey(*d.LogicalDate), *d.LogicalDate
			slot.Label = d.Label(loc)
		default:
			continue
		}
		if _, ok := slots[key]; ok ||
			dag.StartDate != nil && slot.At.Before(*dag.StartDate) ||
			dag.EndDate != nil && slot.At.After(*dag.EndDate) {
			continue
		}
		slots[key] = slot
	}

	cal := Calendar{}
	for key, slot := range slots {
		day := Day(slot.At, loc)
		if partition, ok := strings.CutPrefix(key, "partition "); ok {
			// It names the date the data is for; the run may be due on another.
			if d, err := time.Parse(time.DateOnly, partition[:min(len(partition), len(time.DateOnly))]); err == nil {
				day = d
			}
		}
		cal[day] = append(cal[day], slot)
	}
	for _, day := range cal {
		slices.SortFunc(day, func(a, b Slot) int {
			if c := a.At.Compare(b.At); c != 0 {
				return c
			}
			return strings.Compare(a.Label, b.Label)
		})
	}
	return cal
}

func dateKey(t time.Time) string { return "at " + t.UTC().Format(time.RFC3339Nano) }

// Day returns the date t falls on in loc, as midnight UTC.
func Day(t time.Time, loc *time.Location) time.Time {
	y, m, d := t.In(loc).Date()
	return time.Date(y, m, d, 0, 0, 0, 0, time.UTC)
}

// WorstState returns the state of a day that most needs attention and how many
// slots are in it: failed, then in progress, missing, and success.
func WorstState(slots []Slot) (state string, count int) {
	rank := func(s string) int {
		switch s {
		case "failed":
			return 4
		case "running", "queued":
			return 3
		case StateMissing:
			return 2
		}
		return 1
	}
	for _, s := range slots {
		st := s.State()
		if st == "queued" {
			st = "running"
		}
		switch {
		case state == "" || rank(st) > rank(state):
			state, count = st, 1
		case st == state:
			count++
		}
	}
	return state, count
}
