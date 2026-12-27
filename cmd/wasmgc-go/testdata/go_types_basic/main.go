package main

import "go/types"

// Lightweight go/types smoke under Node. Full Config.Check is TestGoTypesCheckE2E.
func main() {
	t := types.Typ[types.Int]
	if t == nil || t.String() != "int" {
		panic(t)
	}
	ptr := types.NewPointer(t)
	if ptr.Elem() != t {
		panic("elem")
	}
	println("ok")
}
