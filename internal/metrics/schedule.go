package metrics

import (
	"strconv"
	"strings"
)

// CronRunsPerDay returns the most runs a day a timetable summary allows for. ok is
// false unless it is made of cron expressions. Only those have the same dates
// whatever range is asked about: Airflow counts an interval, and "@once", from the
// start of the range.
func CronRunsPerDay(summary string) (runs int, ok bool) {
	for _, cron := range strings.Split(summary, ", ") {
		fields := strings.Fields(cron)
		if len(fields) != 5 {
			return 0, false
		}
		minutes, ok1 := cronCount(fields[0], 60)
		hours, ok2 := cronCount(fields[1], 24)
		if !ok1 || !ok2 {
			return 0, false
		}
		runs += minutes * hours
	}
	return runs, true
}

// cronCount counts the values of a cron field that ranges from 0 to size-1.
func cronCount(field string, size int) (count int, ok bool) {
	for _, part := range strings.Split(field, ",") {
		span, every, stepped := strings.Cut(part, "/")
		step := 1
		if stepped {
			var err error
			if step, err = strconv.Atoi(every); err != nil || step < 1 {
				return 0, false
			}
		}
		first, last := 0, size-1
		if span != "*" {
			from, to, ranged := strings.Cut(span, "-")
			var err error
			if first, err = strconv.Atoi(from); err != nil {
				return 0, false
			}
			if ranged {
				if last, err = strconv.Atoi(to); err != nil {
					return 0, false
				}
			} else if !stepped {
				last = first
			}
		}
		if last < first { // over midnight
			last += size
		}
		count += (last-first)/step + 1
	}
	return min(count, size), true
}
