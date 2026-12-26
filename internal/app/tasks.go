package app

import (
	"context"
	"sync"
	"time"
)

// tasks tracks everything that must finish before the database closes: update handlers, background work and loops.
type tasks struct {
	ctx    context.Context
	cancel context.CancelFunc

	mu     sync.Mutex
	closed bool
	wg     sync.WaitGroup
}

// newTasks ignores the cancellation of parent, so running work ends only when stop is called.
func newTasks(parent context.Context) *tasks {
	ctx, cancel := context.WithCancel(context.WithoutCancel(parent))
	return &tasks{ctx: ctx, cancel: cancel}
}

// begin registers one piece of work, which must call wg.Done; it reports false after stop.
func (t *tasks) begin() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.closed {
		return false
	}
	t.wg.Add(1)
	return true
}

func (t *tasks) spawn(work func(ctx context.Context)) bool {
	if !t.begin() {
		return false
	}
	go func() {
		defer t.wg.Done()
		work(t.ctx)
	}()
	return true
}

// stop refuses new work, cancels the running work and reports whether it finished within timeout.
func (t *tasks) stop(timeout time.Duration) bool {
	t.mu.Lock()
	t.closed = true
	t.mu.Unlock()
	t.cancel()

	done := make(chan struct{})
	go func() {
		t.wg.Wait()
		close(done)
	}()
	select {
	case <-done:
		return true
	case <-time.After(timeout):
		return false
	}
}
