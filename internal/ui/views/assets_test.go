package views

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/gdamore/tcell/v2"
	"github.com/yjinheon/lazyflow/pkg/airflow/models"
)

func (v *AssetTraceView) text() string {
	var b strings.Builder
	for row := range v.GetRowCount() {
		b.WriteString(v.GetCell(row, 0).Text + "\n")
	}
	return b.String()
}

func TestAssetTraceView(t *testing.T) {
	var opened []string
	v := NewAssetTraceView("mart", "r1", func(dagId, runId string) { opened = append(opened, dagId+"/"+runId) })
	press := func(k tcell.Key) { v.InputHandler()(tcell.NewEventKey(k, 0, tcell.ModNone), nil) }

	at := time.Date(2026, 12, 24, 3, 0, 0, 0, time.UTC)
	v.Update(AssetTrace{
		TriggeredBy: []models.AssetEvent{
			{Name: "raw", Timestamp: at}, // from outside: nothing to open
			{Name: "raw", SourceDagId: "ingest", SourceRunId: "i1", SourceTaskId: "load", Timestamp: at},
		},
		Produced: []models.AssetEvent{
			{URI: "s3://mart", Timestamp: at, Runs: []models.RunOfAsset{{DagId: "report", RunId: "p1", State: "failed"}, {DagId: "mail", RunId: "m1", State: "running"}}},
			{Name: "unused", Timestamp: at},
		},
		More: 4,
	})
	long := NewAssetTraceView("mart", "r1", nil)
	long.Update(AssetTrace{TriggeredBy: []models.AssetEvent{{
		Name: "raw", SourceDagId: "ingest", SourceRunId: "scheduled__2026-09-05T16:00:00+00:00__2026-09-05T16:00:00__Tuf3gGOr", SourceTaskId: "load",
	}}})
	if text := long.text(); !strings.Contains(text, "scheduled__2026-09-05T16:00") || strings.Contains(text, "Tuf3gGOr") {
		t.Errorf("the run id is not shortened after its time:\n%s", text)
	}
	for range 5 { // more often than there are runs
		press(tcell.KeyEnter)
		press(tcell.KeyDown)
	}
	if got := strings.Join(opened[:3], " "); got != "ingest/i1 report/p1 mail/m1" {
		t.Errorf("opened %q", opened)
	}
	width, height := v.Size()
	v.SetRect(0, 0, width, height)
	screen := tcell.NewSimulationScreen("")
	if err := screen.Init(); err != nil {
		t.Fatal(err)
	}
	screen.SetSize(width, height)
	v.Draw(screen)
	screen.Show()
	cells, _, _ := screen.GetContents()
	var shown strings.Builder
	for _, c := range cells {
		shown.WriteString(string(c.Runes))
	}
	for _, want := range []string{"p1", "m1", "i1", "and 4 more updates"} {
		if !strings.Contains(shown.String(), want) {
			t.Errorf("%q does not fit into %dx%d", want, width, height)
		}
	}
	text := v.text()
	for _, want := range []string{"reported from outside", "has not triggered a run", "s3://mart", "and 4 more"} {
		if !strings.Contains(text, want) {
			t.Errorf("%q is not in\n%s", want, text)
		}
	}
}

// Without any run to select, a key must neither hang nor open something.
func TestAssetTraceViewWithoutRuns(t *testing.T) {
	v := NewAssetTraceView("mart", "r1", func(string, string) { t.Error("opened") })
	for _, trace := range []AssetTrace{
		{}, {ByErr: errors.New("nope"), ProducedErr: errors.New("neither")},
		{TriggeredBy: []models.AssetEvent{{Name: "raw"}}},
	} {
		v.Update(trace)
		screen := tcell.NewSimulationScreen("")
		if err := screen.Init(); err != nil {
			t.Fatal(err)
		}
		v.SetRect(0, 0, 80, 20)
		done := make(chan struct{})
		go func() {
			defer close(done)
			v.Draw(screen) // the hang needs one
			for _, k := range []tcell.Key{tcell.KeyDown, tcell.KeyUp, tcell.KeyEnd, tcell.KeyEnter} {
				v.InputHandler()(tcell.NewEventKey(k, 0, tcell.ModNone), nil)
				v.Draw(screen)
			}
		}()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Fatal("a key press hangs")
		}
	}
	v.Update(AssetTrace{ByErr: errors.New("nope")})
	if text := v.text(); !strings.Contains(text, "nope") || strings.Contains(text, "No asset triggered") {
		t.Errorf("an error reads as an answer:\n%s", text)
	}
}

func TestDescribeImportErrors(t *testing.T) {
	text := DescribeImportErrors(models.ImportErrorCollection{
		ImportErrors: []models.ImportError{{Filename: "a.py", StackTrace: "Traceback\nKeyError: [red]"}}, More: true,
	})
	for _, want := range []string{"a.py", "KeyError: [red]", "and more"} {
		if !strings.Contains(text, want) {
			t.Errorf("%q is not in\n%s", want, text)
		}
	}
}
