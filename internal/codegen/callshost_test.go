package codegen

import (
	"testing"

	"github.com/achille-roussel/wasmgc-go/internal/ir"
)

func TestCallsHostSetMatchesLinear(t *testing.T) {
	m := &ir.Module{
		Funcs: []*ir.Func{
			{Name: "runtime.exit", Body: &ir.Seq{}},
			{Name: "main.main", Body: &ir.Seq{Stmts: []ir.Stmt{
				&ir.ExprStmt{X: &ir.Instr{Op: ir.OpCall, Func: "runtime.exit"}},
			}}},
			{Name: "runtime.self", Body: &ir.Seq{Stmts: []ir.Stmt{
				&ir.ExprStmt{X: &ir.Instr{Op: ir.OpCall, Func: "runtime.self"}},
			}}},
			{Name: "other", Body: &ir.Seq{Stmts: []ir.Stmt{
				&ir.ExprStmt{X: &ir.Instr{Op: ir.OpCall, Func: "runtime.walltime"}},
			}}},
		},
		Low: true,
	}
	g := newGen(m, Options{})
	names := []string{
		"runtime.exit", "runtime.self", "runtime.walltime",
		"main.main", "missing", "",
	}
	for _, name := range names {
		got := g.callsHost(name)
		want := callsHostLinear(m, name)
		if got != want {
			t.Fatalf("callsHost(%q)=%v want linear %v", name, got, want)
		}
	}
	// Second call must reuse the set.
	if !g.hostCalleesBuilt {
		t.Fatal("expected hostCalleesBuilt")
	}
	if !g.callsHost("runtime.exit") {
		t.Fatal("expected runtime.exit reachable")
	}
	if g.callsHost("runtime.self") {
		t.Fatal("self-only call must not count")
	}
}

func callsHostLinear(m *ir.Module, name string) bool {
	for _, f := range m.Funcs {
		if f.Name == name {
			continue
		}
		found := false
		walkExprs(f.Body, func(e ir.Expr) {
			in, ok := e.(*ir.Instr)
			if ok && in.Op == ir.OpCall && in.Func == name {
				found = true
			}
		})
		if found {
			return true
		}
	}
	return false
}
