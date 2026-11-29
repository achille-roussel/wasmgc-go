// Package synctest is a wasmgc rewrite: Test runs f without a time bubble.
// Concurrent Marshal tests (encoding/json TestSynctestMarshal) only need
// the function to execute; fake-clock isolation is out of v1.
package synctest

import "testing"

// Test runs f. Upstream isolates f in a bubble with a fake clock; wasmgc
// runs f on the real scheduler so WaitGroup.Go + Marshal still exercise
// concurrent cache access.
func Test(t *testing.T, f func(*testing.T)) {
	f(t)
}

// Wait is a no-op outside a bubble.
func Wait() {}
