package app

import (
	"context"
	"testing"
	"time"
)

func TestKeyedJob(t *testing.T) {
	var j KeyedJob
	started, canceled, release := make(chan string, 10), make(chan string, 10), make(chan struct{})
	job := func(name string) func(context.Context) {
		return func(ctx context.Context) {
			started <- name
			select {
			case <-ctx.Done():
				canceled <- name
			case <-release:
			}
		}
	}
	next := func(ch chan string) string {
		t.Helper()
		select {
		case s := <-ch:
			return s
		case <-time.After(5 * time.Second):
			t.Fatal("timed out")
			return ""
		}
	}

	j.Go("a", job("a1"))
	if got := next(started); got != "a1" {
		t.Fatal(got)
	}
	for range 5 {
		j.Go("a", job("a2")) // still running: ignored
	}
	j.Go("b", job("b1"))
	if got := next(canceled); got != "a1" {
		t.Fatalf("canceled %q, want a1", got)
	}
	if got := next(started); got != "b1" {
		t.Fatalf("started %q, want b1: a repeated key was queued", got)
	}

	close(release)
	deadline := time.Now().Add(5 * time.Second)
	for len(started) == 0 { // once b1 is done the same key may run again
		if time.Now().After(deadline) {
			t.Fatal("the key stayed blocked after its job finished")
		}
		j.Go("b", job("b2"))
		time.Sleep(time.Millisecond)
	}
}
