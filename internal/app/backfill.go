package app

import (
	"errors"
	"fmt"
	"strings"
	"time"
)

// BackfillRange reads the ends of a backfill. Each is a date, which covers the
// whole day in loc, or an exact RFC 3339 time. The end is never later than now:
// Airflow would create runs of a partitioned DAG for the future. Both are in UTC,
// because Airflow writes a partition key in the zone of the request when the start
// is exactly a scheduled time.
func BackfillRange(from, to string, loc *time.Location, now time.Time) (start, end time.Time, err error) {
	start, _, err = parseMoment(from, loc)
	if err != nil {
		return start, end, fmt.Errorf("from: %w", err)
	}
	end, isDate, err := parseMoment(to, loc)
	if err != nil {
		return start, end, fmt.Errorf("to: %w", err)
	}
	if isDate {
		end = end.AddDate(0, 0, 1).Add(-time.Second)
	}
	switch {
	case start.After(end):
		return start, end, errors.New("the range ends before it starts")
	case start.After(now):
		return start, end, errors.New("the range is in the future")
	case end.After(now):
		end = now.Truncate(time.Second)
	}
	return start.UTC(), end.UTC(), nil
}

func parseMoment(s string, loc *time.Location) (t time.Time, isDate bool, err error) {
	s = strings.TrimSpace(s)
	if t, err = time.ParseInLocation(time.DateOnly, s, loc); err == nil {
		return t, true, nil
	}
	if t, err = time.Parse(time.RFC3339, s); err == nil {
		return t, false, nil
	}
	return t, false, fmt.Errorf("%q is neither a date (2006-01-02) nor a time (2006-01-02T15:04:05Z)", s)
}
