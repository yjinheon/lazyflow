package app

import (
	"context"
	"sync"
)

// KeyedJob runs at most one background job. Asking again for the key already
// running does nothing, so a slow job is not queued up by a fast poll; asking
// for another key cancels it.
type KeyedJob struct {
	mu      sync.Mutex
	current *keyedRun
}

type keyedRun struct {
	key    string
	cancel context.CancelFunc
}

// Go starts fn unless a job for key is running. fn must drop its result once
// its context is done. Go never blocks.
func (j *KeyedJob) Go(key string, fn func(ctx context.Context)) {
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.current != nil {
		if j.current.key == key {
			return
		}
		j.current.cancel()
	}
	ctx, cancel := context.WithCancel(context.Background())
	run := &keyedRun{key: key, cancel: cancel}
	j.current = run
	go func() {
		defer func() {
			cancel()
			j.mu.Lock()
			defer j.mu.Unlock()
			if j.current == run {
				j.current = nil
			}
		}()
		fn(ctx)
	}()
}

// Stop cancels the running job, if any.
func (j *KeyedJob) Stop() {
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.current != nil {
		j.current.cancel()
		j.current = nil
	}
}
