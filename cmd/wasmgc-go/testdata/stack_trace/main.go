package main

import (
	"reflect"
	"runtime"
	"runtime/debug"
	"strings"
)

func base(file string) string {
	if i := strings.LastIndexByte(file, '/'); i >= 0 {
		return file[i+1:]
	}
	return file
}

// caller reports what runtime.Caller(skip) would report at its call site.
func caller(label string, skip int) {
	pc, file, line, ok := runtime.Caller(skip + 1)
	if !ok {
		println(label, "none")
		return
	}
	fn := runtime.FuncForPC(pc)
	f2, l2 := fn.FileLine(pc)
	if f2 != file || l2 != line {
		println(label, "FileLine mismatch", f2, l2)
	}
	println(label, fn.Name(), base(file), line)
}

func frames(label string, skip int) {
	pcs := make([]uintptr, 32)
	n := runtime.Callers(skip, pcs)
	it := runtime.CallersFrames(pcs[:n])
	out := label
	for i := 0; ; i++ {
		fr, more := it.Next()
		if runtime.FuncForPC(pcs[i]-1) != fr.Func || fr.PC != pcs[i]-1 || fr.Entry != fr.Func.Entry() {
			println(label, "pc mismatch")
		}
		out += " " + fr.Function
		if !strings.HasPrefix(fr.Function, "runtime.") {
			out += "@" + base(fr.File) + ":" + itoa(fr.Line)
		}
		if !more {
			break
		}
	}
	println(out)
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	s := ""
	for n > 0 {
		s = string(rune('0'+n%10)) + s
		n /= 10
	}
	return s
}

func inner() {
	caller("self", 0)
	caller("up", 1)
	caller("up2", 2)
	caller("far", 100)
	frames("callers0", 0)
	frames("callers2", 2)
}

func outer() {
	inner()
}

type T struct{}

func (T) value() { caller("value", 0) }

func (*T) pointer() { caller("pointer", 0) }

func closure() {
	x := 1
	f := func() {
		x++
		caller("closure", 0)
		caller("closure-up", 1)
	}
	f()
}

func deferred() {
	caller("defer", 0)
	caller("defer-up", 1)
}

func withDefer() {
	defer deferred()
	println("body")
}

func withDeferReturn() {
	defer deferred()
	return
}

func boom() {
	panic("boom")
}

func withPanic() {
	defer func() {
		recover()
		frames("panic", 1)
	}()
	boom()
}

func withFault() {
	defer func() {
		recover()
		caller("fault", 1)
	}()
	var p *int
	*p = 3
}

func deep(n int) {
	if n == 0 {
		pcs := make([]uintptr, 100)
		println("deep", runtime.Callers(1, pcs))
		return
	}
	deep(n - 1)
}

func worker(done chan bool) {
	runtime.Gosched()
	frames("goroutine", 1)
	done <- true
}

func stackText(label, s string) {
	out := label
	lines := strings.Split(s, "\n")
	for i, l := range lines {
		if strings.HasSuffix(l, "()") {
			name := strings.TrimSuffix(l, "()")
			out += " " + name
			if strings.HasPrefix(name, "main.") {
				loc := strings.TrimSpace(lines[i+1])
				out += "@" + base(loc[:strings.IndexByte(loc, ' ')])
			}
		}
	}
	println(out)
}

func panicStack() {
	defer func() {
		recover()
		stackText("panic-stack", string(debug.Stack()))
	}()
	boom()
}

func main() {
	outer()
	T{}.value()
	(&T{}).pointer()
	lineDirective()
	closure()
	withDefer()
	withDeferReturn()
	withPanic()
	withFault()
	deep(20)
	done := make(chan bool)
	go worker(done)
	<-done

	pc := reflect.ValueOf(outer).Pointer()
	fn := runtime.FuncForPC(pc)
	file, line := fn.FileLine(pc)
	println("reflect", fn.Name(), base(file), line, pc == fn.Entry())

	buf := make([]byte, 4096)
	n := runtime.Stack(buf, false)
	stackText("stack", string(buf[:n]))
	stackText("debug", string(debug.Stack()))
	panicStack()
}

func lineDirective() {
//line custom.go:500
	caller("line", 0)
	frames("line-frames", 2)
//line :700
	caller("nofile", 0)
}
