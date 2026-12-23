package main

import (
	"os"
	"sync"
	"time"
)

func fail(msg string) {
	println("FAIL " + msg)
	os.Exit(1)
}

func main() {
	var rw sync.RWMutex

	// Two readers can hold RLock at once.
	entered := make(chan struct{}, 2)
	release := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(2)
	for i := 0; i < 2; i++ {
		go func() {
			defer wg.Done()
			rw.RLock()
			entered <- struct{}{}
			<-release
			rw.RUnlock()
		}()
	}
	<-entered
	<-entered
	close(release)
	wg.Wait()

	// Writer excludes readers.
	rw.Lock()
	blocked := make(chan struct{}, 1)
	go func() {
		rw.RLock()
		blocked <- struct{}{}
		rw.RUnlock()
	}()
	select {
	case <-blocked:
		fail("reader entered while writer held Lock")
	case <-time.After(20 * time.Millisecond):
	}
	rw.Unlock()
	select {
	case <-blocked:
	case <-time.After(time.Second):
		fail("reader blocked forever")
	}

	// Writer waiting blocks new readers (writer priority).
	rw.RLock()
	writerStarted := make(chan struct{}, 1)
	writerGot := make(chan struct{}, 1)
	go func() {
		writerStarted <- struct{}{}
		rw.Lock()
		writerGot <- struct{}{}
		rw.Unlock()
	}()
	<-writerStarted
	time.Sleep(10 * time.Millisecond) // let writer block on Lock
	readerTried := make(chan struct{}, 1)
	go func() {
		rw.RLock()
		readerTried <- struct{}{}
		rw.RUnlock()
	}()
	select {
	case <-readerTried:
		fail("new reader ahead of waiting writer")
	case <-time.After(20 * time.Millisecond):
	}
	rw.RUnlock()
	select {
	case <-writerGot:
	case <-time.After(time.Second):
		fail("writer never acquired")
	}
	select {
	case <-readerTried:
	case <-time.After(time.Second):
		fail("reader after writer never acquired")
	}

	// TryLock / TryRLock
	if !rw.TryLock() {
		fail("TryLock free")
	}
	if rw.TryLock() {
		fail("TryLock twice")
	}
	if rw.TryRLock() {
		fail("TryRLock under writer")
	}
	rw.Unlock()
	if !rw.TryRLock() {
		fail("TryRLock free")
	}
	if !rw.TryRLock() {
		fail("TryRLock second reader")
	}
	if rw.TryLock() {
		fail("TryLock under readers")
	}
	rw.RUnlock()
	rw.RUnlock()

	// RLocker
	l := rw.RLocker()
	l.Lock()
	if rw.TryLock() {
		fail("TryLock under RLocker")
	}
	l.Unlock()

	// Unlock / RUnlock of an unlocked mutex panics. Use fresh locks:
	// a recovered Unlock leaves readerCount elevated the same way
	// upstream's fatal path never returns.
	func() {
		var u sync.RWMutex
		defer func() {
			if recover() == nil {
				fail("Unlock unlocked")
			}
		}()
		u.Unlock()
	}()
	func() {
		var u sync.RWMutex
		defer func() {
			if recover() == nil {
				fail("RUnlock unlocked")
			}
		}()
		u.RUnlock()
	}()

	println("ok")
}
