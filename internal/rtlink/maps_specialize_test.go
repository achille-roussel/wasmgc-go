package rtlink

import (
	"path/filepath"
	"testing"

	"github.com/achille-roussel/wasmgc-go/internal/desc"
	"github.com/achille-roussel/wasmgc-go/internal/ir"
	"github.com/achille-roussel/wasmgc-go/internal/stdlib"
)

func TestSpecializeMapHashesIntOnly(t *testing.T) {
	root, err := stdlib.CompilerModuleRoot()
	if err != nil {
		t.Fatal(err)
	}
	mod := &ir.Module{}
	mod.Funcs = []*ir.Func{{
		Name:   "main.main",
		Export: "run",
		Body: &ir.Seq{Stmts: []ir.Stmt{&ir.ExprStmt{X: &ir.Instr{
			Op: ir.OpMapSet, Str: "int",
		}}}},
	}}
	rd := filepath.Join(root, "std", "src")
	if err := EnsureMaps(mod, rd); err != nil {
		t.Fatal(err)
	}
	if err := desc.Populate(mod, nil); err != nil {
		t.Fatal(err)
	}
	f := mod.LookupFunc("runtime.mapKeyHash")
	if f == nil {
		t.Fatal("missing mapKeyHash")
	}
	var calls []string
	walkCalls(f.Body, func(name string) { calls = append(calls, name) })
	if len(calls) == 0 {
		t.Fatal("mapKeyHash was not generated")
	}
	for _, c := range calls {
		if c != "runtime.mix32" {
			t.Fatalf("mapKeyHash still calls %s: %v", c, calls)
		}
	}
	if mod.LookupFunc("$go.dispatchHash") != nil {
		t.Fatal("unexpected $go.dispatchHash for int-only map")
	}
}
