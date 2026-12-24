package api

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestRenderTaskLog(t *testing.T) {
	var entries []logEntry
	if err := json.Unmarshal([]byte(`[
		{"event":"starting","timestamp":"t0","level":"info","logger":"task"},
		{"event":"about to fail","level":"error"},
		{"event":"Task failed with exception","timestamp":"t1","level":"error","logger":"task","error_detail":[
			{"exc_type":"ConnectionError","exc_value":"cannot reach\n  g14","is_cause":false,"frames":[{"filename":"/dags/a.py","lineno":16,"name":"load"}]},
			{"exc_type":"gaierror","exc_value":"unknown host","is_cause":true,"frames":[{"filename":"/lib/socket.py","lineno":9,"name":"getaddrinfo"}]}
		]},
		{"event":"cleaning up","level":"info"}
	]`), &entries); err != nil {
		t.Fatal(err)
	}
	got := renderTaskLog(entries)

	if got.LastError != "ConnectionError: cannot reach g14" {
		t.Errorf("LastError=%q", got.LastError)
	}
	want := `[t1] {task} ERROR - Task failed with exception
Traceback (most recent call last):
  File "/lib/socket.py", line 9, in getaddrinfo
gaierror: unknown host

The above exception was the direct cause of the following exception:

Traceback (most recent call last):
  File "/dags/a.py", line 16, in load
ConnectionError: cannot reach
  g14
INFO - cleaning up
`
	if !strings.HasSuffix(got.Text, want) {
		t.Errorf("text:\n%s", got.Text)
	}

	killed := append(entries, logEntry{Level: "critical", Event: "Process terminated by signal"})
	if got := renderTaskLog(killed); got.LastError != "Process terminated by signal" {
		t.Errorf("an exception the task survived hides what ended it: %q", got.LastError)
	}
	warning := logEntry{Level: "error", Logger: "task.stderr", Event: "ResourceWarning: unclosed socket"}
	if got := renderTaskLog(append(entries[:len(entries):len(entries)], warning)); got.LastError != "ConnectionError: cannot reach g14" {
		t.Errorf("stderr output hides the exception: %q", got.LastError)
	}
	if got := renderTaskLog([]logEntry{warning}); got.LastError != warning.Event {
		t.Errorf("with nothing but stderr LastError=%q", got.LastError)
	}
	if got := renderTaskLog(entries[:2]); got.LastError != "about to fail" {
		t.Errorf("without an exception LastError=%q", got.LastError)
	}
	if got := renderTaskLog(entries[:1]); got.LastError != "" {
		t.Errorf("without an error LastError=%q", got.LastError)
	}
}
