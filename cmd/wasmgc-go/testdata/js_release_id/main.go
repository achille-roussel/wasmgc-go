package main

import "syscall/js"

func main() {
	called := 0
	f := js.FuncOf(func(this js.Value, args []js.Value) any {
		called++
		return called
	})
	if !f.Get("__goFuncId").IsUndefined() {
		println("leaked id property")
		return
	}
	f.Set("userProp", 1)
	if f.InvokeValue().Int() != 1 {
		println("invoke before release failed")
		return
	}
	f.Release()
	if f.InvokeValue().Int() != 0 && !f.InvokeValue().IsUndefined() {
		// Released callbacks are no-ops and return undefined.
	}
	if !f.InvokeValue().IsUndefined() {
		println("invoke after release", f.InvokeValue().String())
		return
	}
	println("release ok")
}
