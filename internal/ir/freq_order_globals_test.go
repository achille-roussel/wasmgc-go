package ir

import "testing"

func TestOrderGlobalsByReferenceFrequency(t *testing.T) {
	m := &Module{
		Globals: []*Global{
			{Name: "cold", Typ: TypeI32, Init: &Const{Op: OpI32Const, I64: 0}},
			{Name: "hot", Typ: TypeI32, Init: &Const{Op: OpI32Const, I64: 1}},
		},
		Funcs: []*Func{{
			Name: "main.main",
			Body: &Seq{Stmts: []Stmt{
				&ExprStmt{X: &Instr{Op: OpGlobalGet, Global: "hot"}},
				&ExprStmt{X: &Instr{Op: OpGlobalGet, Global: "hot"}},
				&ExprStmt{X: &Instr{Op: OpGlobalGet, Global: "cold"}},
				&Return{},
			}},
		}},
	}
	OrderGlobalsByReferenceFrequency(m)
	if len(m.Globals) < 2 || m.Globals[0].Name != "hot" {
		t.Fatalf("hot global should be first, got %#v", globalNames(m))
	}
}

func TestOrderGlobalsInitDependency(t *testing.T) {
	m := &Module{
		Globals: []*Global{
			{Name: "leaf", Typ: TypeI32, Init: &Const{Op: OpI32Const, I64: 0}},
			{Name: "root", Typ: TypeI32, Init: &Instr{
				Op: OpGlobalGet, Global: "leaf",
			}},
		},
	}
	OrderGlobalsByReferenceFrequency(m)
	if m.Globals[0].Name != "leaf" {
		t.Fatalf("leaf must precede root, got %#v", globalNames(m))
	}
}

func globalNames(m *Module) []string {
	out := make([]string, len(m.Globals))
	for i, g := range m.Globals {
		out[i] = g.Name
	}
	return out
}
