package main

import "syscall/js"

var keep js.Func

func main() {
	keep = js.FuncOf(func(this js.Value, args []js.Value) any { return nil })
	println("min")
}
