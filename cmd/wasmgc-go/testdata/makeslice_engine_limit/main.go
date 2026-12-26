package main

// makeslice_engine_limit verifies that oversized make([]T, n) panics with
// makeslice rather than trapping V8's "requested new array is too large".
// The Wasm lowerer caps non-zero-elem makes at 1<<26 (below V8's ~2^27 limit).
func main() {
	const tooBig = 1<<26 + 1
	func() {
		defer func() {
			if recover() == nil {
				panic("want makeslice panic for len > 1<<26")
			}
		}()
		_ = make([]byte, tooBig)
	}()
	func() {
		defer func() {
			if recover() == nil {
				panic("want makeslice panic for cap > 1<<26")
			}
		}()
		_ = make([]int, 1, tooBig)
	}()
	// Just under the limit must succeed.
	s := make([]byte, 1<<20)
	if len(s) != 1<<20 {
		panic("small make failed")
	}
	println("ok")
}
