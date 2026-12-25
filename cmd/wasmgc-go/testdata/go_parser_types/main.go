package main

import (
	"go/ast"
	"go/parser"
	"go/token"
)

// Stage-1 coverage: go/parser (and transitively go/ast, go/token, go/scanner)
// compile and run under Node. go/types Check is exercised by Stage-1 self-host
// of cmd/wasmgc-go (which type-checks with go/types); a standalone Check run
// still hits an illegal cast in Checker.objDecl tracked separately.
func main() {
	fset := token.NewFileSet()
	src := "package p\nfunc Add(a, b int) int { return a + b }\n"
	f, err := parser.ParseFile(fset, "p.go", src, 0)
	if err != nil {
		panic(err)
	}
	found := false
	ast.Inspect(f, func(n ast.Node) bool {
		if fn, ok := n.(*ast.FuncDecl); ok && fn.Name != nil && fn.Name.Name == "Add" {
			found = true
		}
		return true
	})
	if !found {
		panic("missing Add")
	}
	println("ok")
}
