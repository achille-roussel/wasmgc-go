package main

import (
	"runtime"
	"sync"
)

// Thousands of distinct uncontended Mutex lock/unlock cycles must not grow
// semaHead (active-waiters-only). Before the fix, each Unlock leaked an entry.
func main() {
	const n = 4000
	mus := make([]sync.Mutex, n)
	for i := 0; i < n; i++ {
		for round := 0; round < 3; round++ {
			mus[i].Lock()
			mus[i].Unlock()
		}
	}
	if c := runtime.SemaActiveCount(); c != 0 {
		println("FAIL SemaActiveCount", c)
		return
	}
	println("ok")
}
