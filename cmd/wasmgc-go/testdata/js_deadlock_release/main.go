package main

import "syscall/js"

func never() {
	_ = js.FuncOf(func(this js.Value, args []js.Value) any { return nil })
}

func main() {
	if false {
		never()
	}
	f := js.FuncOf(func(this js.Value, args []js.Value) any { return nil })
	f.Release()
	ch := make(chan int)
	<-ch
}
