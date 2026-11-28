package main

import "runtime"

func main() {
	defer func() {
		recover()
		_, file, line, ok := runtime.Caller(1)
		if !ok || line == 0 || file == "" {
			println("caller failed")
			return
		}
		println("ok")
	}()
	var p *int
	_ = *p
}
