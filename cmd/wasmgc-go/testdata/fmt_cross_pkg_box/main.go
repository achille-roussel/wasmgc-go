package main

import (
	"fmt"

	"example.com/fmt_cross_pkg_box/pkga"
)

func main() {
	fmt.Println(pkga.GetStruct(), pkga.GetFloat(), pkga.GetComplex(), pkga.GetSlice(), pkga.GetMap())
}
