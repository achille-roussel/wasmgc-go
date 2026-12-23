package ir

import "testing"

func TestPruneUnusedItabMethodsStubsUnloadedSlots(t *testing.T) {
	fnTy := "$go.ifacefn.I.M"
	keepTy := "$go.ifacefn.I.N"
	m := &Module{
		Types: []*TypeDef{
			{Name: fnTy, Kind: TypeFunc, Params: []Type{&Ref{Null: true, Heap: HeapAny}}, Results: []Type{TypeI32}},
			{Name: keepTy, Kind: TypeFunc, Params: []Type{&Ref{Null: true, Heap: HeapAny}}, Results: []Type{TypeI32}},
			{Name: "$go.itabtype.I", Kind: TypeStruct, Fields: []Field{
				{Name: "type", Type: &Ref{Named: "$go.type"}},
				{Name: "m0", Type: &Ref{Named: fnTy}},
				{Name: "m1", Type: &Ref{Named: keepTy}},
			}},
		},
		Funcs: []*Func{
			{Name: "$go.wrap.I.C.M", Params: []*Var{{Name: "data", Typ: &Ref{Null: true, Heap: HeapAny}}}, Results: []Type{TypeI32}, Body: &Seq{}},
			{Name: "$go.wrap.I.C.N", Params: []*Var{{Name: "data", Typ: &Ref{Null: true, Heap: HeapAny}}}, Results: []Type{TypeI32}, Body: &Seq{}},
			{Name: "main.main", Export: "run", Body: &Seq{Stmts: []Stmt{
				&ExprStmt{X: &Instr{
					Op:    OpStructGet,
					Type:  &Ref{Named: "$go.itabtype.I"},
					Field: "m1",
					Args:  []Expr{&Instr{Op: OpGlobalGet, Global: "$go.itab.I.@.C"}},
				}},
			}}},
		},
		Globals: []*Global{{
			Name: "$go.itab.I.@.C",
			Typ:  &Ref{Named: "$go.itabtype.I"},
			Init: &Instr{
				Op:   OpStructNew,
				Type: &Ref{Named: "$go.itabtype.I"},
				Args: []Expr{
					&Instr{Op: OpGlobalGet, Global: "$go.type.C"},
					&Instr{Op: OpRefFunc, Func: "$go.wrap.I.C.M"},
					&Instr{Op: OpRefFunc, Func: "$go.wrap.I.C.N"},
				},
			},
		}},
	}
	PruneUnusedItabMethods(m)
	init := m.LookupGlobal("$go.itab.I.@.C").Init.(*Instr)
	m0 := init.Args[1].(*Instr)
	m1 := init.Args[2].(*Instr)
	if m0.Func == "$go.wrap.I.C.M" {
		t.Fatal("unloaded slot m0 should be stubbed")
	}
	if m1.Func != "$go.wrap.I.C.N" {
		t.Fatalf("loaded slot m1 rewritten to %s", m1.Func)
	}
	if m.LookupFunc(m0.Func) == nil {
		t.Fatal("stub func missing")
	}
}
