package main

import (
	"context"
	"errors"
	"os"
	"time"
)

func fail(msg string) {
	println("FAIL " + msg)
	os.Exit(1)
}

func main() {
	cause := errors.New("boom")

	ctx, cancel := context.WithCancelCause(context.Background())
	cancel(cause)
	if !errors.Is(context.Cause(ctx), cause) {
		fail("WithCancelCause Cause")
	}
	if !errors.Is(ctx.Err(), context.Canceled) {
		fail("WithCancelCause Err")
	}

	parent, stopParent := context.WithCancelCause(context.Background())
	child := context.WithValue(parent, "k", "v")
	child2, stopChild := context.WithCancelCause(child)
	stopParent(cause)
	<-child2.Done()
	if !errors.Is(context.Cause(child2), cause) {
		fail("derived Cause")
	}
	stopChild(errors.New("ignored"))
	if !errors.Is(context.Cause(child2), cause) {
		fail("derived Cause sticky")
	}

	dctx, stopDeadline := context.WithDeadlineCause(context.Background(), time.Now().Add(50*time.Millisecond), cause)
	<-dctx.Done()
	if !errors.Is(dctx.Err(), context.DeadlineExceeded) {
		fail("deadline Err")
	}
	if !errors.Is(context.Cause(dctx), cause) {
		fail("deadline Cause")
	}
	stopDeadline()

	tctx, stopTimeout := context.WithTimeoutCause(context.Background(), 40*time.Millisecond, cause)
	<-tctx.Done()
	if !errors.Is(context.Cause(tctx), cause) {
		fail("timeout Cause")
	}
	stopTimeout()

	// Cancel before deadline: Cause is Canceled, and the timer must stop.
	early, stopEarly := context.WithTimeout(context.Background(), time.Hour)
	stopEarly()
	if !errors.Is(early.Err(), context.Canceled) {
		fail("early cancel Err")
	}
	if !errors.Is(context.Cause(early), context.Canceled) {
		fail("early cancel Cause")
	}

	ran := make(chan struct{}, 1)
	actx, acancel := context.WithCancel(context.Background())
	stopAF := context.AfterFunc(actx, func() { ran <- struct{}{} })
	if !stopAF() {
		fail("AfterFunc stop")
	}
	acancel()
	select {
	case <-ran:
		fail("AfterFunc ran after stop")
	case <-time.After(30 * time.Millisecond):
	}

	bctx, bcancel := context.WithCancel(context.Background())
	stopBF := context.AfterFunc(bctx, func() { ran <- struct{}{} })
	bcancel()
	select {
	case <-ran:
	case <-time.After(time.Second):
		fail("AfterFunc did not run")
	}
	if stopBF() {
		fail("AfterFunc stop after run")
	}

	plain, pcancel := context.WithCancel(context.Background())
	pcancel()
	if !errors.Is(context.Cause(plain), context.Canceled) {
		fail("plain Cause default")
	}

	println("ok")
}
