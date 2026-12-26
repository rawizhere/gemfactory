package app

import (
	"context"
	"sync"
	"time"
)

type tasks struct {
	ctx    context.Context
	cancel context.CancelFunc

	mu     sync.Mutex
	closed bool
	wg     sync.WaitGroup
}

func newDetachedTasks(values context.Context) *tasks {
	ctx, cancel := context.WithCancel(context.WithoutCancel(values))
	return &tasks{ctx: ctx, cancel: cancel}
}

func (t *tasks) begin() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.closed {
		return false
	}
	t.wg.Add(1)
	return true
}

func (t *tasks) track(ctx context.Context) (tracked context.Context, done func(), ok bool) {
	if !t.begin() {
		return nil, nil, false
	}
	ctx, cancel := context.WithCancel(ctx)
	unlink := context.AfterFunc(t.ctx, cancel)
	return ctx, func() {
		unlink()
		cancel()
		t.wg.Done()
	}, true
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
