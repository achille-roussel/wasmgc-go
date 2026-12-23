package pipeline_test

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/achille-roussel/wasmgc-go/internal/ir"
	"github.com/achille-roussel/wasmgc-go/internal/pipeline"
	"github.com/achille-roussel/wasmgc-go/internal/stdlib"
)

func TestHelloFmtFloatPruned(t *testing.T) {
	root, err := stdlib.CompilerModuleRoot()
	if err != nil {
		t.Fatal(err)
	}
	p, err := stdlib.DefaultPaths(root)
	if err != nil {
		t.Fatal(err)
	}
	mat, err := stdlib.Materialize(p)
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(root, "cmd/wasmgc-go/testdata/m8_fmt_hello")
	res, err := pipeline.Compile(pipeline.Options{
		Package: ".",
		Dir:     dir,
		GOROOT:  mat.GOROOT,
	})
	if err != nil {
		t.Fatal(err)
	}
	if res.IR.LookupFunc("fmt.(*fmt).fmtFloat") != nil {
		t.Fatal("fmt.(*fmt).fmtFloat should be DCE'd for Println(string)")
	}
	f := res.IR.LookupFunc("fmt.(*pp).printArg")
	s := ir.Format(&ir.Module{Funcs: []*ir.Func{f}})
	if strings.Contains(s, "fmtFloat") {
		t.Fatal("printArg still references fmtFloat")
	}
}
