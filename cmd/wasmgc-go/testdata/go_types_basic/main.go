package main

import "go/types"

// Lightweight go/types smoke under Node (avoids Checker.objDecl cast issue
// still open for full Config.Check). Stage-1 self-host compiles go/types fully.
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
