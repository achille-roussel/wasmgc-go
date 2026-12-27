package main

import "runtime"

// Line numbers below are part of the contract — do not reformat this file
// without updating the expected lines / e2e assertions.

func callerLine() int {
	_, _, line, ok := runtime.Caller(1)
	if !ok {
		return -1
	}
	return line
}

func pureLeaf(a, b int) int {
	return a + b
}

func sameLineSites() {
	x := 1; y := x + 2; z := y * 3; got := callerLine()
	if got != 21 {
		println("same-line want 21 got", got)
		return
	}
	_ = z
	println("same-line ok")
}

func multiStmtCaller() {
	a := 1
	b := a + 1
	c := b + 1
	got := callerLine()
	if got != 34 {
		println("multi want 34 got", got)
		return
	}
	_ = c
	println("multi ok")
}

func loopHeaderLine() {
	n := 2
	var last int
	for i := 0; i < n; i++ {
		last = callerLine()
	}
	if last != 47 {
		println("loop want 47 got", last)
		return
	}
	println("loop ok")
}

func boundsPanicLine() {
	defer func() {
		recover()
		_, _, line, ok := runtime.Caller(1)
		if !ok || line != 67 {
			println("bounds want 67 got", line, ok)
			return
		}
		println("bounds ok")
	}()
	s := []int{1}
	_ = s[2]
}

func nilPanicLine() {
	defer func() {
		recover()
		_, _, line, ok := runtime.Caller(1)
		if !ok || line != 81 {
			println("nil want 81 got", line, ok)
			return
		}
		println("nil ok")
	}()
	var p *int
	_ = *p
}

func main() {
	_ = pureLeaf(1, 2)
	sameLineSites()
	multiStmtCaller()
	loopHeaderLine()
	boundsPanicLine()
	nilPanicLine()
}
