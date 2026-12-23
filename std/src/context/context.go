// Package context is a wasmgc rewrite with cancellation causes, deadlines,
// and AfterFunc cleanup that stops waiting goroutines and host timers.
package context

import (
	"errors"
	"sync"
	"time"
)

// Context carries deadlines, cancellation signals, and request-scoped values.
type Context interface {
	Deadline() (deadline time.Time, ok bool)
	Done() <-chan struct{}
	Err() error
	Value(key any) any
}

// Canceled is the error returned by Context.Err when the context is canceled.
var Canceled = errors.New("context canceled")

// DeadlineExceeded is the error returned by Context.Err when the deadline passes.
var DeadlineExceeded error = deadlineExceededError{}

type deadlineExceededError struct{}

func (deadlineExceededError) Error() string   { return "context deadline exceeded" }
func (deadlineExceededError) Timeout() bool   { return true }
func (deadlineExceededError) Temporary() bool { return true }

type emptyCtx struct{}

func (emptyCtx) Deadline() (time.Time, bool) { return time.Time{}, false }
func (emptyCtx) Done() <-chan struct{}       { return nil }
func (emptyCtx) Err() error                  { return nil }
func (emptyCtx) Value(key any) any           { return nil }

var (
	background = emptyCtx{}
	todo       = emptyCtx{}
)

// Background returns a non-nil, empty Context. Never canceled, no values.
func Background() Context { return background }

// TODO returns a non-nil, empty Context. Use when it is unclear which Context to use.
func TODO() Context { return todo }

// CancelFunc tells an operation to abandon its work.
type CancelFunc func()

// CancelCauseFunc is like CancelFunc but also sets a cancellation cause.
type CancelCauseFunc func(cause error)

type cancelCtx struct {
	Context
	mu       sync.Mutex
	done     chan struct{}
	err      error
	cause    error
	onCancel func() // runs once after first cancel (e.g. stop deadline timer)
}

func (c *cancelCtx) Done() <-chan struct{} { return c.done }

func (c *cancelCtx) Err() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.err
}

func (c *cancelCtx) cancel(err, cause error) {
	if err == nil {
		err = Canceled
	}
	if cause == nil {
		cause = err
	}
	c.mu.Lock()
	if c.err != nil {
		c.mu.Unlock()
		return
	}
	c.err = err
	c.cause = cause
	fn := c.onCancel
	c.onCancel = nil
	close(c.done)
	c.mu.Unlock()
	if fn != nil {
		fn()
	}
}

func newCancelCtx(parent Context) *cancelCtx {
	c := &cancelCtx{Context: parent, done: make(chan struct{})}
	if done := parent.Done(); done != nil {
		go func() {
			select {
			case <-done:
				c.cancel(parent.Err(), Cause(parent))
			case <-c.done:
			}
		}()
	}
	return c
}

// WithCancel returns a copy of parent with a new Done channel.
func WithCancel(parent Context) (ctx Context, cancel CancelFunc) {
	if parent == nil {
		panic("cannot create context from nil parent")
	}
	c := newCancelCtx(parent)
	return c, func() { c.cancel(Canceled, Canceled) }
}

// WithCancelCause is like WithCancel but sets a cause on cancel.
func WithCancelCause(parent Context) (ctx Context, cancel CancelCauseFunc) {
	if parent == nil {
		panic("cannot create context from nil parent")
	}
	c := newCancelCtx(parent)
	return c, func(cause error) {
		if cause == nil {
			cause = Canceled
		}
		c.cancel(Canceled, cause)
	}
}

type valueCtx struct {
	Context
	key, val any
}

func (c *valueCtx) Value(key any) any {
	if c.key == key {
		return c.val
	}
	return c.Context.Value(key)
}

// WithValue returns a copy of parent with key mapped to val.
func WithValue(parent Context, key, val any) Context {
	if parent == nil {
		panic("cannot create context from nil parent")
	}
	if key == nil {
		panic("nil key")
	}
	return &valueCtx{Context: parent, key: key, val: val}
}

type deadlineCtx struct {
	*cancelCtx
	deadline time.Time
	timer    *time.Timer
}

func (c *deadlineCtx) Deadline() (time.Time, bool) { return c.deadline, true }

func (c *deadlineCtx) stopTimer() {
	c.mu.Lock()
	t := c.timer
	c.timer = nil
	c.mu.Unlock()
	if t != nil {
		t.Stop()
	}
}

// WithDeadline returns a context that cancels when the deadline is reached
// or cancel is called. Cancel stops the host timer.
func WithDeadline(parent Context, d time.Time) (Context, CancelFunc) {
	return WithDeadlineCause(parent, d, nil)
}

// WithDeadlineCause is like WithDeadline but records cause when the deadline fires.
func WithDeadlineCause(parent Context, d time.Time, cause error) (Context, CancelFunc) {
	if parent == nil {
		panic("cannot create context from nil parent")
	}
	if cause == nil {
		cause = DeadlineExceeded
	}
	c := newCancelCtx(parent)
	dc := &deadlineCtx{cancelCtx: c, deadline: d}
	// Parent cancel and the returned CancelFunc both go through c.cancel;
	// onCancel stops the host timer so WaitSleep goroutines exit promptly.
	c.onCancel = func() { dc.stopTimer() }
	cancel := func() {
		c.cancel(Canceled, Canceled)
	}
	dur := time.Until(d)
	if dur <= 0 {
		c.cancel(DeadlineExceeded, cause)
		return dc, cancel
	}
	c.mu.Lock()
	if c.err != nil {
		c.mu.Unlock()
		return dc, cancel
	}
	dc.timer = time.AfterFunc(dur, func() {
		c.cancel(DeadlineExceeded, cause)
	})
	c.mu.Unlock()
	return dc, cancel
}

// WithTimeout is like WithDeadline with Now()+timeout.
func WithTimeout(parent Context, timeout time.Duration) (Context, CancelFunc) {
	return WithDeadline(parent, time.Now().Add(timeout))
}

// WithTimeoutCause is like WithTimeout but records a cause when the timeout fires.
func WithTimeoutCause(parent Context, timeout time.Duration, cause error) (Context, CancelFunc) {
	return WithDeadlineCause(parent, time.Now().Add(timeout), cause)
}

// Cause returns the underlying cause of ctx's cancellation, if known.
// Walks value/deadline wrappers by type rather than Value(&cancelCtxKey).
func Cause(ctx Context) error {
	if ctx == nil {
		return nil
	}
	err := ctx.Err()
	if err == nil {
		return nil
	}
	for ctx != nil {
		switch c := ctx.(type) {
		case *cancelCtx:
			c.mu.Lock()
			cause := c.cause
			c.mu.Unlock()
			if cause != nil {
				return cause
			}
			return err
		case *deadlineCtx:
			ctx = c.cancelCtx
		case *valueCtx:
			ctx = c.Context
		case withoutCancelCtx:
			return err
		case *withoutCancelCtx:
			return err
		default:
			return err
		}
	}
	return err
}

// AfterFunc runs f in a new goroutine when ctx is done. Stopping releases
// the waiter without leaving it blocked on Done. For a never-canceled
// context (Done is nil), the first stop returns true (f will not run) and
// later stops return false — matching upstream Go.
func AfterFunc(ctx Context, f func()) (stop func() bool) {
	done := ctx.Done()
	if done == nil {
		var mu sync.Mutex
		stopped := false
		return func() bool {
			mu.Lock()
			defer mu.Unlock()
			if stopped {
				return false
			}
			stopped = true
			return true
		}
	}
	stopCh := make(chan struct{})
	var mu sync.Mutex
	stopped := false
	started := false
	go func() {
		select {
		case <-done:
			mu.Lock()
			if stopped {
				mu.Unlock()
				return
			}
			started = true
			mu.Unlock()
			f()
		case <-stopCh:
		}
	}()
	return func() bool {
		mu.Lock()
		defer mu.Unlock()
		if stopped || started {
			return false
		}
		stopped = true
		close(stopCh)
		return true
	}
}

// WithoutCancel returns a context that is never canceled, keeping parent's values.
func WithoutCancel(parent Context) Context {
	if parent == nil {
		panic("cannot create context from nil parent")
	}
	return &withoutCancelCtx{parent}
}

type withoutCancelCtx struct{ Context }

func (withoutCancelCtx) Deadline() (time.Time, bool) { return time.Time{}, false }
func (withoutCancelCtx) Done() <-chan struct{}       { return nil }
func (withoutCancelCtx) Err() error                  { return nil }
