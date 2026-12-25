package main

import (
	"go/ast"
	"go/parser"
	"go/token"
	"go/types"
)

// Absolute minimal Config.Check — hits Checker.objDecl.
func main() {
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, "p.go", "package p\nfunc F() {}\n", 0)
	if err != nil {
		panic(err)
	}
	var conf types.Config
	pkg, err := conf.Check("p", fset, []*ast.File{f}, nil)
	if err != nil {
		panic(err)
	}
	if pkg.Scope().Lookup("F") == nil {
		panic("missing F")
	}
	println("ok")
}
