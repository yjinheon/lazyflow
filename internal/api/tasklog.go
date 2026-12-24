package api

import (
	"fmt"
	"strings"

	"github.com/yjinheon/lazyflow/pkg/airflow/models"
)

type logEntry struct {
	Event       string         `json:"event"`
	Timestamp   string         `json:"timestamp"`
	Level       string         `json:"level"`
	Logger      string         `json:"logger"`
	ErrorDetail []logException `json:"error_detail"`
}

// logException is one link of an exception chain. The chain starts with the
// exception that was finally raised and goes back to what led to it.
type logException struct {
	Type    string `json:"exc_type"`
	Value   string `json:"exc_value"`
	IsCause bool   `json:"is_cause"` // the previous link was raised "from" this one
	Frames  []struct {
		Filename string `json:"filename"`
		Line     int    `json:"lineno"`
		Name     string `json:"name"`
	} `json:"frames"`
}

func (e logException) String() string {
	if e.Value == "" {
		return e.Type
	}
	return e.Type + ": " + e.Value
}

func renderTaskLog(entries []logEntry) models.TaskLog {
	var text strings.Builder
	last, stderr := "", ""
	for _, e := range entries {
		text.WriteString(formatLogLine(e.Timestamp, e.Logger, e.Level, e.Event))
		text.WriteString(formatTraceback(e.ErrorDetail))
		if level := strings.ToLower(e.Level); level != "error" && level != "critical" {
			continue
		}
		// Airflow labels all of a task's stderr as errors, even a warning printed
		// on the way out.
		if e.Logger == "task.stderr" {
			stderr = e.Event
			continue
		}
		// The final error counts, not an exception the task went on from. When it
		// has an exception, that says more than "Task failed with exception".
		last = e.Event
		if len(e.ErrorDetail) > 0 {
			last = e.ErrorDetail[0].String()
		}
	}
	if last == "" {
		last = stderr
	}
	return models.TaskLog{Text: text.String(), LastError: strings.Join(strings.Fields(last), " ")}
}

// formatTraceback prints an exception chain the way Python does, so the
// exception that ended the task is the last line.
func formatTraceback(chain []logException) string {
	var b strings.Builder
	for i := len(chain) - 1; i >= 0; i-- {
		b.WriteString("Traceback (most recent call last):\n")
		for _, f := range chain[i].Frames {
			fmt.Fprintf(&b, "  File \"%s\", line %d, in %s\n", f.Filename, f.Line, f.Name)
		}
		b.WriteString(chain[i].String() + "\n")
		if i > 0 {
			between := "During handling of the above exception, another exception occurred:"
			if chain[i].IsCause {
				between = "The above exception was the direct cause of the following exception:"
			}
			b.WriteString("\n" + between + "\n\n")
		}
	}
	return b.String()
}
