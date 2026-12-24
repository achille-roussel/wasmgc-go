package main

import "syscall/js"

func main() {
	obj := js.Global().Get("Object").New()
	obj.Set("k", "v")

	fnVal := js.FuncOf(func(this js.Value, args []js.Value) any { return obj })
	r := fnVal.InvokeValue()
	println("val", r.Get("k").String())
	fnVal.Release()

	inner := js.FuncOf(func(this js.Value, args []js.Value) any { return "fn" })
	fnFunc := js.FuncOf(func(this js.Value, args []js.Value) any { return inner })
	rf := fnFunc.InvokeValue()
	println("func", rf.Invoke().String())
	fnFunc.Release()
	inner.Release()

	fnPrim := js.FuncOf(func(this js.Value, args []js.Value) any { return 7 })
	println("prim", fnPrim.InvokeValue().Int())
	fnPrim.Release()

	fnNil := js.FuncOf(func(this js.Value, args []js.Value) any { return nil })
	if fnNil.InvokeValue().IsUndefined() {
		println("nil ok")
	}
	fnNil.Release()

	fnSlice := js.FuncOf(func(this js.Value, args []js.Value) any {
		return []any{1, "a", obj}
	})
	rs := fnSlice.InvokeValue()
	println("slice", rs.Length(), rs.Index(1).String(), rs.Index(2).Get("k").String())
	fnSlice.Release()

	fnMap := js.FuncOf(func(this js.Value, args []js.Value) any {
		return map[string]any{"n": 3, "s": "z"}
	})
	rm := fnMap.InvokeValue()
	println("map", rm.Get("n").Int(), rm.Get("s").String())
	fnMap.Release()
}
