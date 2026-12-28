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
	if res.IR.LookupFunc("strconv.appendEscapedRune") != nil {
		t.Fatal("strconv.appendEscapedRune should be DCE'd for Println(string)")
	}
	if res.IR.LookupFunc("reflect.(*rtype).FieldByName") != nil {
		t.Fatal("reflect.(*rtype).FieldByName should be DCE'd when Type.FieldByName is never called")
	}
	if res.IR.LookupFunc("runtime.ReflectTypeName") == nil {
		t.Fatal("runtime.ReflectTypeName missing")
	}
	// m8_fmt_hello must stay map-free: no SwissTable / objId host import.
	if res.IR.LookupFunc("runtime.objId") != nil {
		t.Fatal("runtime.objId must not be linked into m8_fmt_hello")
	}
	if res.IR.LookupFunc("runtime.makemap") != nil {
		t.Fatal("runtime.makemap must not be linked into m8_fmt_hello")
	}
	if res.IR.LookupFunc("runtime.mapaccess1") != nil {
		t.Fatal("runtime.mapaccess1 must not be linked into m8_fmt_hello")
	}
}
