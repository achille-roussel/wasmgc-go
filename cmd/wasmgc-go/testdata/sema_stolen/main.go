package main

import "runtime"

// Stolen-wakeup: waiter is dequeued (entry unlinked), another acquire steals
// the counter before the waiter runs, waiter re-parks via semRoot, and a later
// release wakes it cleanly.
func main() {
	var s uint32
	done := make(chan struct{})
	started := make(chan struct{})

	go func() {
		close(started)
		runtime.Semacquire(&s)
		close(done)
	}()
	<-started
	runtime.Gosched() // waiter parks; semaHead has one entry
	if c := runtime.SemaActiveCount(); c != 1 {
		println("FAIL expected 1 waiter, got", c)
		return
	}

	runtime.Semrelease(&s) // wakes waiter and unlinks entry
	if c := runtime.SemaActiveCount(); c != 0 {
		println("FAIL expected unlink after release, got", c)
		return
	}

	// Steal the token before the waiter resumes.
	runtime.Semacquire(&s)
	runtime.Gosched() // waiter sees *s==0, requeues via semRoot, parks again
	if c := runtime.SemaActiveCount(); c != 1 {
		println("FAIL expected requeue after steal, got", c)
		return
	}

	runtime.Semrelease(&s) // wake for real
	<-done
	if c := runtime.SemaActiveCount(); c != 0 {
		println("FAIL leak after stolen wakeup, got", c)
		return
	}
	println("ok")
}
