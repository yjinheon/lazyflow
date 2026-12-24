package views

import (
	"errors"
	"strings"
	"testing"

	"github.com/gdamore/tcell/v2"
	"github.com/yjinheon/lazyflow/pkg/airflow/models"
)

func TestRerunViewConfirmsOnlyWhatItShows(t *testing.T) {
	var asked []RerunOptions
	var confirmed []models.TaskInstance
	v := NewRerunView(RerunTarget{DagId: "etl", RunId: "r", State: "failed", Tasks: []models.TaskRef{{TaskId: "load", MapIndex: -1}}},
		func(o RerunOptions) { asked = append(asked, o) },
		func(_ RerunOptions, tis []models.TaskInstance) { confirmed = tis })
	press := func(k tcell.Key, r rune) { v.InputHandler()(tcell.NewEventKey(k, r, tcell.ModNone), nil) }
	enter := func() []models.TaskInstance {
		confirmed = nil
		press(tcell.KeyEnter, 0)
		return confirmed
	}
	v.Start()
	first := RerunOptions{OnlyFailed: true, Downstream: true}
	if len(asked) != 1 || asked[0] != first {
		t.Fatalf("a failed task asked for %+v, want its blocked downstream too", asked)
	}
	if enter() != nil {
		t.Fatal("Enter reran before the preview arrived")
	}

	press(tcell.KeyRune, 'f')
	load := []models.TaskInstance{{TaskId: "load", MapIndex: -1, State: "failed"}}
	v.SetPreview(first, load, nil) // the answer to the old options comes in late
	if enter() != nil {
		t.Fatal("Enter reran the list of other options")
	}
	v.SetPreview(asked[1], load, nil)
	if got := enter(); len(got) != 1 || !strings.Contains(v.GetText(true), "load") {
		t.Fatalf("confirmed %v", got)
	}

	for name, answer := range map[string]struct {
		tis []models.TaskInstance
		err error
	}{
		"empty":   {},
		"error":   {err: errors.New("403")},
		"running": {tis: []models.TaskInstance{{TaskId: "load", State: "running"}}},
	} {
		v.SetPreview(asked[1], answer.tis, answer.err)
		if enter() != nil {
			t.Errorf("Enter reran on a preview that is %s", name)
		}
	}
}

func TestRerunDefaultsStayNarrow(t *testing.T) {
	task := []models.TaskRef{{TaskId: "a", MapIndex: -1}}
	for _, c := range []struct {
		target RerunTarget
		want   RerunOptions
	}{
		{RerunTarget{State: "success", Tasks: task}, RerunOptions{}},
		{RerunTarget{State: "failed", Tasks: task}, RerunOptions{OnlyFailed: true, Downstream: true}},
		{RerunTarget{State: "failed"}, RerunOptions{OnlyFailed: true}},
	} {
		if v := NewRerunView(c.target, nil, nil); v.options != c.want {
			t.Errorf("%+v starts with %+v, want %+v", c.target, v.options, c.want)
		}
	}
}

func TestRerunViewWarnsThatThePausedDAGHoldsTasksBack(t *testing.T) {
	for _, paused := range []bool{true, false} {
		v := NewRerunView(RerunTarget{DAGPaused: paused}, nil, nil)
		if got := strings.Contains(v.GetText(true), "paused"); got != paused {
			t.Errorf("paused=%v: warning shown=%v", paused, got)
		}
	}
}

func TestRerunReadOnly(t *testing.T) {
	confirmed := false
	v := NewRerunView(RerunTarget{DagId: "etl", RunId: "r", ReadOnly: true}, func(RerunOptions) {},
		func(RerunOptions, []models.TaskInstance) { confirmed = true })
	v.SetPreview(v.options, []models.TaskInstance{{TaskId: "load", MapIndex: -1, State: "success"}}, nil)
	v.InputHandler()(tcell.NewEventKey(tcell.KeyEnter, 0, tcell.ModNone), nil)
	if text := v.GetText(true); confirmed || !strings.Contains(text, "load") || !strings.Contains(text, "Read-only") {
		t.Errorf("confirmed=%v\n%s", confirmed, text)
	}
}
