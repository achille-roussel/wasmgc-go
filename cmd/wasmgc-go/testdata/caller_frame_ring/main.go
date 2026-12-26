package main

import "runtime"

func tick() {
	defer func() {}()
}

func here() (string, int, bool) {
	_, file, line, ok := runtime.Caller(1)
	return file, line, ok
}

func main() {
	// go/types references runtime.Caller, so a compiler built for Wasm traces
	// that package. Each traced call used to append to frameTab and panic
	// once the table passed the Wasm append cap (1<<26).
	const n = 1<<26 + 64
	for i := 0; i < n; i++ {
		tick()
	}
	_, line, ok := here()
	if !ok || line == 0 {
		println("caller failed")
		return
	}
	pcs := make([]uintptr, 8)
	k := runtime.Callers(0, pcs)
	if k == 0 {
		println("callers failed")
		return
	}
	frames := runtime.CallersFrames(pcs[:k])
	fr, _ := frames.Next()
	if fr.Function == "" {
		println("frames failed")
		return
	}
	println("ok")
}
