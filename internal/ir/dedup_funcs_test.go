package ir

import (
	"math"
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

func TestDedupIdenticalFuncs_rejectsSwappedParamNames(t *testing.T) {
	// simpleFirst(x,y) return x  vs  simpleSecond(y,x) return x
	// Same string names in different slots must NOT merge.
	x1 := &Var{Name: "x", Typ: TypeI32}
	y1 := &Var{Name: "y", Typ: TypeI32}
	y2 := &Var{Name: "y", Typ: TypeI32}
	x2 := &Var{Name: "x", Typ: TypeI32}
	m := &Module{Funcs: []*Func{
		{Name: "simpleFirst", Params: []*Var{x1, y1}, Results: []Type{TypeI32}, Body: &Seq{Stmts: []Stmt{
			&Return{Results: []Expr{&Name{Raw: "x", Var: x1}}},
		}}},
		{Name: "simpleSecond", Params: []*Var{y2, x2}, Results: []Type{TypeI32}, Body: &Seq{Stmts: []Stmt{
			&Return{Results: []Expr{&Name{Raw: "x", Var: x2}}},
		}}},
		{Name: "main.main", Body: &Seq{Stmts: []Stmt{
			&ExprStmt{X: &Instr{Op: OpCall, Func: "simpleFirst", Args: []Expr{
				&Const{Op: OpI32Const, I64: 7}, &Const{Op: OpI32Const, I64: 3},
			}}},
			&ExprStmt{X: &Instr{Op: OpCall, Func: "simpleSecond", Args: []Expr{
				&Const{Op: OpI32Const, I64: 7}, &Const{Op: OpI32Const, I64: 3},
			}}},
			&Return{},
		}}},
	}}
	DedupIdenticalFuncs(m)
	if m.LookupFunc("simpleSecond") == nil {
		t.Fatal("simpleSecond must not merge into simpleFirst (swapped param names)")
	}
	if m.LookupFunc("simpleFirst") == nil {
		t.Fatal("simpleFirst missing")
	}
}

func TestDedupIdenticalFuncs_rejectsNegZeroVsPosZero(t *testing.T) {
	mk := func(name string, f float64) *Func {
		return &Func{
			Name:    name,
			Results: []Type{TypeF64},
			Body: &Seq{Stmts: []Stmt{
				&Return{Results: []Expr{&Const{Op: OpF64Const, F64: f}}},
			}},
		}
	}
	m := &Module{Funcs: []*Func{
		mk("retPos0", 0.0),
		mk("retNeg0", math.Copysign(0, -1)),
	}}
	DedupIdenticalFuncs(m)
	if len(m.Funcs) != 2 {
		t.Fatalf("+0.0 and -0.0 helpers must not merge, got %d funcs", len(m.Funcs))
	}
}

func TestDedupIdenticalFuncs_rejectsDistinctStringLits(t *testing.T) {
	mk := func(name, s string) *Func {
		return &Func{
			Name:    name,
			Results: []Type{&Ref{Named: "$go.string"}},
			Body: &Seq{Stmts: []Stmt{
				&Return{Results: []Expr{&Const{Op: OpStringLit, Str: s}}},
			}},
		}
	}
	m := &Module{Funcs: []*Func{
		mk("retA", "a"),
		mk("retB", "b"),
	}}
	DedupIdenticalFuncs(m)
	if len(m.Funcs) != 2 {
		t.Fatalf("distinct string-lit helpers must not merge, got %d", len(m.Funcs))
	}
}
