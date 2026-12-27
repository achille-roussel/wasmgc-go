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

func ifaceEq(a, b any) bool {
	defer func() {
		recover()
		_, _, line, ok := runtime.Caller(1)
		if !ok || line != 94 {
			println("iface-eq want 94 got", line, ok)
			return
		}
		println("iface-eq ok")
	}()
	return a == b
}

func rangeExprLine() {
	defer func() {
		recover()
		_, _, line, ok := runtime.Caller(1)
		if !ok || line != 108 {
			println("range-expr want 108 got", line, ok)
			return
		}
		println("range-expr ok")
	}()
	var x *string
	for range *x {
	}
}

func continuePostLine() {
	defer func() {
		recover()
		_, _, line, ok := runtime.Caller(1)
		if !ok || line != 124 {
			println("continue-post want 124 got", line, ok)
			return
		}
		println("continue-post ok")
	}()
	xs := []int{1}
	ys := []int{1}
	for i := 0; i < 1; i = xs[9] {
		_ = ys[0]
		continue
	}
}

type inner struct{ X int }
type outer struct{ *inner }

func promoFieldLine() {
	defer func() {
		recover()
		_, _, line, ok := runtime.Caller(1)
		if !ok || line != 144 {
			println("promo want 144 got", line, ok)
			return
		}
		println("promo ok")
	}()
	var o outer
	_ = o.X
}

func iterLine(yield func(int) bool) {
	_, _, line, ok := runtime.Caller(1)
	if !ok || line != 157 {
		println("rangefunc want 157 got", line, ok)
		return
	}
	yield(1)
}

func rangeFuncLine() {
	for range iterLine {
	}
	println("rangefunc ok")
}

func ifaceSwitchLine(a, b any) {
	defer func() {
		recover()
		_, _, line, ok := runtime.Caller(1)
		if !ok || line != 174 {
			println("iface-switch want 174 got", line, ok)
			return
		}
		println("iface-switch ok")
	}()
	n := 1
	_ = n
	switch a {
	case b:
	}
}

func ifaceSwitchLeaf(a, b any) {
	switch a {
	case b:
	}
}

func main() {
	_ = pureLeaf(1, 2)
	sameLineSites()
	multiStmtCaller()
	loopHeaderLine()
	boundsPanicLine()
	nilPanicLine()
	_ = ifaceEq([]int{1}, []int{1})
	rangeExprLine()
	continuePostLine()
	promoFieldLine()
	rangeFuncLine()
	ifaceSwitchLine([]int{1}, []int{1})
	ifaceSwitchLeaf(1, 1)
}
