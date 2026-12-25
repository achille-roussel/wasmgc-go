package ir

import "testing"

func TestScrubUnreadBytesArshalerGlobals(t *testing.T) {
	fncs := &Var{Name: "fncs", Typ: &Ref{Named: "$go.struct.encoding.json.v2.arshaler"}}
	m := &Module{
		Globals: []*Global{
			{Name: "encoding.json.v2.appendEncodeBase64", Typ: &Ref{Named: "$go.clos"}},
			{Name: "encoding.json.v2.keepMe", Typ: &Ref{Named: "$go.clos"}},
		},
		Funcs: []*Func{
			{
				Name: "encoding.json.v2.init.0",
				Body: &Seq{Stmts: []Stmt{
					&Assign{Rhs: &Instr{Op: OpGlobalSet, Global: "encoding.json.v2.appendEncodeBase64", Args: []Expr{&Instr{Op: OpRefNull}}}},
					&Assign{Rhs: &Instr{Op: OpGlobalSet, Global: "encoding.json.v2.keepMe", Args: []Expr{&Instr{Op: OpRefNull}}}},
				}},
			},
			{
				Name: "main.main",
				Body: &Seq{Stmts: []Stmt{
					&ExprStmt{X: &Instr{Op: OpGlobalGet, Global: "encoding.json.v2.keepMe"}},
				}},
			},
		},
	}
	if !isPackageInit("encoding.json.v2.init.0") {
		t.Fatal("isPackageInit failed")
	}
	if !isBytesArshalerHookGlobal("encoding.json.v2.appendEncodeBase64") {
		t.Fatal("hook global match failed")
	}
	if !scrubUnreadBytesArshalerGlobals(m) {
		t.Fatal("expected scrub to change something")
	}
	init := m.LookupFunc("encoding.json.v2.init.0")
	n := 0
	for _, s := range init.Body.(*Seq).Stmts {
		as := s.(*Assign)
		in := as.Rhs.(*Instr)
		t.Log("remaining set", in.Global)
		n++
		if in.Global == "encoding.json.v2.appendEncodeBase64" {
			t.Fatal("appendEncodeBase64 store should be scrubbed")
		}
	}
	if n != 1 {
		t.Fatalf("want 1 remaining store, got %d", n)
	}
	_ = fncs
}
