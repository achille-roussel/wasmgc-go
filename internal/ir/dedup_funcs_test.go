package ir

import (
	"strings"
	"testing"
)

func TestDedupIdenticalFuncs_mergesLeafHelpers(t *testing.T) {
	anyT := &Ref{Null: true, Heap: HeapAny}
	mk := func(name string) *Func {
		data := &Var{Name: "data", Typ: anyT}
		return &Func{
			Name:    name,
			Params:  []*Var{data},
			Results: []Type{anyT},
			Body: &Seq{Stmts: []Stmt{
				&Return{Results: []Expr{
					&Instr{Op: OpRefNull, Type: anyT},
				}},
			}},
		}
	}
	m := &Module{Funcs: []*Func{
		mk("$go.index.A"),
		mk("$go.index.B"),
		{Name: "main.main", Body: &Seq{Stmts: []Stmt{
			&ExprStmt{X: &Instr{Op: OpCall, Func: "$go.index.A", Args: []Expr{
				&Instr{Op: OpRefNull, Type: anyT},
			}}},
			&ExprStmt{X: &Instr{Op: OpCall, Func: "$go.index.B", Args: []Expr{
				&Instr{Op: OpRefNull, Type: anyT},
			}}},
			&Return{},
		}}},
	}}
	DedupIdenticalFuncs(m)
	if m.LookupFunc("$go.index.B") != nil {
		t.Fatal("duplicate helper should be merged away")
	}
	if m.LookupFunc("$go.index.A") == nil {
		t.Fatal("canonical helper missing")
	}
	main := Format(m)
	if !strings.Contains(main, "call $go.index.A") {
		t.Fatalf("calls should retarget to canonical:\n%s", main)
	}
	if strings.Contains(main, "call $go.index.B") {
		t.Fatalf("no calls should remain to dropped helper:\n%s", main)
	}
}

func TestDedupIdenticalFuncs_skipsDistinctExports(t *testing.T) {
	m := &Module{Funcs: []*Func{
		{Name: "a", Export: "a", Body: &Seq{Stmts: []Stmt{&Return{}}}},
		{Name: "b", Export: "b", Body: &Seq{Stmts: []Stmt{&Return{}}}},
	}}
	DedupIdenticalFuncs(m)
	if len(m.Funcs) != 2 {
		t.Fatalf("exported funcs must not merge, got %d", len(m.Funcs))
	}
}

func TestDedupIdenticalFuncs_skipsTrivialHostStubs(t *testing.T) {
	// Body-less stubs share an empty Seq but must keep distinct IR names.
	m := &Module{Funcs: []*Func{
		{Name: "runtime.readFile", Params: []*Var{{Name: "p", Typ: TypeI32}}, Results: []Type{TypeI32},
			Body: &Seq{}},
		{Name: "runtime.HostReadFile", Params: []*Var{{Name: "p", Typ: TypeI32}}, Results: []Type{TypeI32},
			Body: &Seq{}},
	}}
	DedupIdenticalFuncs(m)
	if len(m.Funcs) != 2 {
		t.Fatalf("trivial host stubs must not merge, got %d", len(m.Funcs))
	}
}
