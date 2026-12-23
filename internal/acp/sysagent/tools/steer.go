package tools

import (
	"context"
	"sync"
)

type steerWatchKey struct{}

// SteerWatch lets a waiting tool yield when the user adds a mid-turn message.
// The turn loop resets it after the steer has been folded into the conversation.
type SteerWatch struct {
	mu sync.Mutex
	ch chan struct{}
}

// NewSteerWatch returns an idle watch.
func NewSteerWatch() *SteerWatch {
	return &SteerWatch{ch: make(chan struct{})}
}

// Notify wakes waiters. Extra calls before Reset are ignored.
func (w *SteerWatch) Notify() {
	if w == nil {
		return
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	select {
	case <-w.ch:
	default:
		close(w.ch)
	}
}

// Reset arms the watch for the next steer after the current one was consumed.
func (w *SteerWatch) Reset() {
	if w == nil {
		return
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	select {
	case <-w.ch:
		w.ch = make(chan struct{})
	default:
	}
}

// C returns a channel that is closed when a steer is waiting.
func (w *SteerWatch) C() <-chan struct{} {
	if w == nil {
		return nil
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.ch
}

// Pending reports whether a steer has arrived and has not been reset.
func (w *SteerWatch) Pending() bool {
	ch := w.C()
	if ch == nil {
		return false
	}
	select {
	case <-ch:
		return true
	default:
		return false
	}
}

// WithSteerWatch attaches the session watch to a tool-call context.
func WithSteerWatch(ctx context.Context, w *SteerWatch) context.Context {
	if w == nil {
		return ctx
	}
	return context.WithValue(ctx, steerWatchKey{}, w)
}

// SteerWatchFrom returns the watch attached to ctx, or nil.
func SteerWatchFrom(ctx context.Context) *SteerWatch {
	w, _ := ctx.Value(steerWatchKey{}).(*SteerWatch)
	return w
}
