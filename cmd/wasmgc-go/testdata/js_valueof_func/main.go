package main

import "syscall/js"

func main() {
	done := make(chan int, 4)
	f := js.FuncOf(func(this js.Value, args []js.Value) any {
		n := 0
		if len(args) > 0 {
			n = args[0].Int()
		}
		done <- n
		return n + 10
	})
	defer f.Release()

	// fn.Invoke(f) boxes Func through any (GOROOT issue38093).
	ctor := js.Global().Get("Function").New("cb", "cb(1); return 0;")
	ctor.Invoke(f)
	println("invoke", <-done)

	// Call("setTimeout", f, 0) also converts Func with ValueOf.
	js.Global().Call("setTimeout", f, 0)
	println("timeout", <-done)

	// Set(name, f) stores the function; calling it re-enters Go.
	holder := js.Global().Get("Object").New()
	holder.Set("cb", f)
	got := holder.Call("cb", 3)
	println("set", <-done, got.Int())

	// *Func is accepted the same way as Func.
	pf := &f
	holder.Set("cb", pf)
	got = holder.Call("cb", 4)
	println("ptr", <-done, got.Int())

	v := js.ValueOf(f)
	if v.Type() != js.TypeFunction {
		println("valueof type", v.Type().String())
		return
	}
	println("valueof ok")
}
