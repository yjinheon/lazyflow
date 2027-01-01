package views

import (
	"strings"
	"testing"
)

const sampleLog = `::group::Log message source details
[t0] {task} INFO - starting
[t1] {task} WARNING - slow
  by 3 seconds
[t2] {task} ERROR - failed
Traceback (most recent call last):
  File "/dags/etl.py", line 3, in load
    info = fetch()
  File "/dags/etl.py", line 9, in fetch
    debug(error)
ValueError: no rows
[t3] {task} DEBUG - cleaning up
  all of it
[t4] {task} a record without a level
ERROR - a record without a time
`

func TestFilterLogs(t *testing.T) {
	timed := strings.NewReplacer("[t", "[2027-01-01T00:00:0")
	log := timed.Replace(sampleLog)
	lines := strings.Split(log, "\n")
	pick := func(from, to int) string { return strings.Join(lines[from:to], "\n") }
	failure, last := pick(4, 11), pick(14, 16)
	for _, c := range []struct {
		min  Level
		want string
	}{
		{LevelAll, log},
		{LevelInfo, pick(1, 11) + "\n" + pick(13, 16)},
		{LevelWarn, pick(2, 4) + "\n" + failure + "\n" + last},
		{LevelError, failure + "\n" + last},
	} {
		if got := FilterLogs(log, c.min); got != c.want {
			t.Errorf("%q keeps\n%s\nwant\n%s", c.min.Label(), got, c.want)
		}
	}
	if got := FilterLogs("", LevelError); got != "" {
		t.Errorf("an empty log became %q", got)
	}
}

// Lines of a message can look like the start of a record.
func TestFilterLogsKeepsWholeMessages(t *testing.T) {
	for _, line := range []string{
		"[42000] Syntax error near x",
		"[0] first row",
		"[1 rows x 1 columns]",
		`{"code": 7} info about the query`,
		"  error = None",
	} {
		log := "[2027-01-01T00:00:00Z] {task} ERROR - query failed:\n" + line + "\nline 3\n"
		if got := FilterLogs(log+"[2027-01-01, 00:00:01 UTC] {task} INFO - bye\n", LevelError); got != log {
			t.Errorf("%q cuts the error to %q", line, got)
		}
	}
}

func TestLevelCycle(t *testing.T) {
	var labels []string
	level := LevelAll
	for range 4 {
		level = level.Next()
		labels = append(labels, level.Label())
	}
	if got := strings.Join(labels, " "); got != "INFO+ WARN+ ERROR+ " || level != LevelAll {
		t.Errorf("the levels go %q", got)
	}
}
