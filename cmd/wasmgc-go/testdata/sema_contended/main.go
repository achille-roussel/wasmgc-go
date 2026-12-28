package main

import (
	"runtime"
	"sync"
)

func fail(msg string) {
	println("FAIL " + msg)
}

func main() {
	// Contended Mutex: park, wake, then drain and contend again (unlink+reinsert).
	for round := 0; round < 3; round++ {
		var mu sync.Mutex
		started := make(chan struct{})
		done := make(chan struct{})
		mu.Lock()
		go func() {
			close(started)
			mu.Lock()
			close(done)
			mu.Unlock()
		}()
		<-started
		runtime.Gosched() // child parks on Lock
		if c := runtime.SemaActiveCount(); c < 1 {
			fail("mutex waiters missing")
			return
		}
		mu.Unlock()
		<-done
		if c := runtime.SemaActiveCount(); c != 0 {
			fail("mutex leak after drain")
			return
		}
	}

	// Contended RWMutex writer waiting behind a reader.
	for round := 0; round < 2; round++ {
		var rw sync.RWMutex
		readerHeld := make(chan struct{})
		writerGot := make(chan struct{})
		rw.RLock()
		go func() {
			close(readerHeld)
			rw.Lock()
			close(writerGot)
			rw.Unlock()
		}()
		<-readerHeld
		runtime.Gosched()
		rw.RUnlock()
		<-writerGot
		if c := runtime.SemaActiveCount(); c != 0 {
			fail("rwmutex leak after drain")
			return
		}
	}

	// WaitGroup: waiter parks until Done.
	for round := 0; round < 2; round++ {
		var wg sync.WaitGroup
		started := make(chan struct{})
		finished := make(chan struct{})
		wg.Add(1)
		go func() {
			close(started)
			wg.Wait()
			close(finished)
		}()
		<-started
		runtime.Gosched()
		if c := runtime.SemaActiveCount(); c < 1 {
			fail("waitgroup waiters missing")
			return
		}
		wg.Done()
		<-finished
		if c := runtime.SemaActiveCount(); c != 0 {
			fail("waitgroup leak after drain")
			return
		}
	}

	println("ok")
}
