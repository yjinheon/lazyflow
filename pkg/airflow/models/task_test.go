package models

import (
	"slices"
	"testing"
)

func TestLinkUpstream(t *testing.T) {
	tasks := []Task{
		{TaskId: "load"},
		{TaskId: "extract_a", DownstreamTaskIds: []string{"load", "gone"}},
		{TaskId: "extract_b", DownstreamTaskIds: []string{"load"}},
	}
	LinkUpstream(tasks)
	LinkUpstream(tasks) // re-linking must not duplicate edges
	if got := tasks[0].UpstreamTaskIds; !slices.Equal(got, []string{"extract_a", "extract_b"}) {
		t.Errorf("load upstream=%v", got)
	}
	if got := tasks[1].UpstreamTaskIds; len(got) != 0 {
		t.Errorf("extract_a upstream=%v, want none", got)
	}
}

func TestPickInstance(t *testing.T) {
	tis := []TaskInstance{
		{TaskId: "other", MapIndex: -1, State: "failed"},
		{TaskId: "m", MapIndex: 1, State: "success"},
		{TaskId: "m", MapIndex: 0, State: "success"},
		{TaskId: "m", MapIndex: 3, State: "running"},
	}
	if ti, ok := PickInstance(tis, "m"); !ok || ti.MapIndex != 3 {
		t.Errorf("running instance not preferred: %+v", ti)
	}
	tis = append(tis, TaskInstance{TaskId: "m", MapIndex: 2, State: "failed"})
	if ti, _ := PickInstance(tis, "m"); ti.MapIndex != 2 {
		t.Errorf("failed instance not preferred: %+v", ti)
	}
	if ti, _ := PickInstance(tis[:3], "m"); ti.MapIndex != 0 {
		t.Errorf("lowest index not preferred: %+v", ti)
	}
	if _, ok := PickInstance(tis, "none"); ok {
		t.Error("found an instance for a task without one")
	}
}
