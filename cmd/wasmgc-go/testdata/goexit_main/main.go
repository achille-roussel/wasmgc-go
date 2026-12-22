package main

import (
	"fmt"
	"runtime"
)

func main() {
	defer fmt.Println("main-defer")
	runtime.Goexit()
	fmt.Println("main-after")
}
