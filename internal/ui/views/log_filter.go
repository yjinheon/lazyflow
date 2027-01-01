package views

import "strings"

// Level is a minimum severity used to filter task logs. Levels are ordered, so
// a filter keeps everything at or above it.
type Level int

const (
	LevelAll   Level = iota // no filtering; also "this line declares no level"
	LevelDebug              // never selectable as a filter, only as a line's own level
	LevelInfo
	LevelWarn
	LevelError
)

// Label renders the level for a view title. LevelAll has no label because a
// title should only advertise a filter that is actually narrowing something.
func (l Level) Label() string {
	switch l {
	case LevelInfo:
		return "INFO+"
	case LevelWarn:
		return "WARN+"
	case LevelError:
		return "ERROR+"
	default:
		return ""
	}
}

// Next cycles ALL → INFO+ → WARN+ → ERROR+ → ALL.
func (l Level) Next() Level {
	switch {
	case l >= LevelError:
		return LevelAll
	case l < LevelInfo:
		return LevelInfo
	}
	return l + 1
}

// splitLogPrefix peels the leading "[timestamp] {file.py:12} LEVEL" fields off
// an Airflow log line. Each return is the text exactly as it appeared (so the
// pieces still concatenate back to line), and any field the line lacks comes
// back empty.
//
// Both the highlighter and the filter parse lines through here so the two can
// never disagree about where a level starts.
func splitLogPrefix(line string) (timestamp, source, level, rest string) {
	rest = line
	if m := logTimestampRe.FindString(rest); m != "" {
		timestamp = m
		rest = rest[len(m):]
	}
	if m := logSourceRe.FindString(rest); m != "" {
		source = m
		rest = rest[len(m):]
	}
	if m := logLevelRe.FindString(rest); m != "" {
		level = m
		rest = rest[len(m):]
	}
	return timestamp, source, level, rest
}

// lineLevel reports the severity a line declares, or LevelAll if it declares
// none. Traceback lines carry no level token of their own but always belong to
// an error, so they are reported as such.
func lineLevel(line string) Level {
	if logTracebackRe.MatchString(line) {
		return LevelError
	}
	timestamp, source, level, rest := splitLogPrefix(line)
	if timestamp == "" && source == "" && !strings.HasPrefix(rest, " - ") {
		return LevelAll // the "info = fetch()" of a traceback is not a record
	}
	if level == "" {
		if timestamp == "" {
			return LevelAll
		}
		return LevelInfo // a new record, so it does not belong to the one above
	}
	switch strings.ToUpper(strings.TrimSpace(level)) {
	case "ERROR", "CRITICAL", "FATAL":
		return LevelError
	case "WARNING", "WARN":
		return LevelWarn
	case "DEBUG":
		// Below the coarsest filter we offer, so it drops out of INFO+ too.
		return LevelDebug
	default:
		return LevelInfo
	}
}

// FilterLogs keeps the lines at or above min.
//
// Filtering is block-wise, not line-wise. A Python traceback, a wrapped
// message, or a printed dataframe spans many lines and only the first carries
// the level, so an unlabelled line inherits the level of the line above it.
// Filtering line-by-line instead would strip the body out of every stack trace
// and leave the ERROR filter — the whole point of the feature — useless.
func FilterLogs(text string, min Level) string {
	if min == LevelAll || text == "" {
		return text
	}

	// The empty text after the last newline is no line, whose level would be that of
	// a record that may be filtered out.
	text, ended := strings.CutSuffix(text, "\n")
	lines := strings.Split(text, "\n")
	kept := make([]string, 0, len(lines))
	current := LevelAll // leading preamble belongs to no block yet
	for _, line := range lines {
		if lvl := lineLevel(line); lvl != LevelAll {
			current = lvl
		}
		if current >= min {
			kept = append(kept, line)
		}
	}
	if ended && len(kept) > 0 {
		kept = append(kept, "")
	}
	return strings.Join(kept, "\n")
}
