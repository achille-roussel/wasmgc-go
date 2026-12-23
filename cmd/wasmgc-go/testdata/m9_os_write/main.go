package main

import "os"

func main() {
	err := os.Write("/tmp/wasmgc-m9-os-write", []byte("hi"), 0644)
	if err != nil {
		println(1)
	} else {
		println(0)
	}
}
