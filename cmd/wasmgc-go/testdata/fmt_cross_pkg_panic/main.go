package main

import (
	"fmt"

	"example.com/fmt_cross_pkg_panic/pkgp"
)

func printRecover(fn func()) {
	defer func() { fmt.Println("recovered:", recover()) }()
	fn()
}

func main() {
	printRecover(pkgp.PanicStruct)
	printRecover(pkgp.PanicComplex)
	printRecover(pkgp.PanicSlice)
	printRecover(pkgp.PanicInt)
	printRecover(pkgp.PanicMap)
}
