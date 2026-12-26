package main

import (
	"go/ast"
	"go/parser"
	"go/token"
	"go/types"
)

// Config.Check exercises Checker.objDecl (map[Object] + Object methods) and
// typ() MapType later().describef, which captures the type-switch case var.
func main() {
	srcs := []string{
		"package p\nfunc F() {}\n",
		"package p\ntype M map[string]int\n",
		"package p\nvar M map[string]int\n",
		"package p\nfunc F(m map[string]int) {}\n",
		"package p\ntype M = map[string]int\n",
	}
	for _, src := range srcs {
		fset := token.NewFileSet()
		f, err := parser.ParseFile(fset, "p.go", src, 0)
		if err != nil {
			panic(err)
		}
		var conf types.Config
		_, err = conf.Check("p", fset, []*ast.File{f}, nil)
		if err != nil {
			panic(err)
		}
	}
	println("ok")
}
