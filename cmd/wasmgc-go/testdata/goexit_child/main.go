package main

import (
	"fmt"
	"runtime"
)

func main() {
	done := make(chan int)
	go func() {
		defer func() { done <- 1 }()
		defer fmt.Println("child-defer")
		defer func() {
			if recover() != nil {
				fmt.Println("child-recovered")
			} else {
				fmt.Println("child-recover-nil")
			}
		}()
		runtime.Goexit()
		fmt.Println("child-after")
	}()
	<-done
	fmt.Println("main-continue")
}
