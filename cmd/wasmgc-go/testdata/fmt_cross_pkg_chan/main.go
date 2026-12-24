package main

import (
	"fmt"

	"example.com/fmt_cross_pkg_chan/pkgc"
)

func main() {
	for v := range pkgc.MakeChan() {
		fmt.Println(v)
	}
	for _, v := range pkgc.MakeSlice() {
		fmt.Println(v)
	}
}
