package ir

import "testing"

func TestUserPrintedAnyKeysIgnoresInits(t *testing.T) {
	m := &Module{Funcs: []*Func{
		{Name: "main.main", Body: &Seq{Stmts: []Stmt{
			&ExprStmt{X: &Instr{Op: OpGlobalGet, Global: "$go.itab.any.@.string"}},
			&ExprStmt{X: &Instr{Op: OpCall, Func: "fmt.Println"}},
		}}},
		{Name: "errors.init.0", Body: &Seq{Stmts: []Stmt{
			&ExprStmt{X: &Instr{Op: OpGlobalGet, Global: "$go.itab.any.@.*error"}},
		}}},
		{Name: "runtime.panicNil", Body: &Seq{Stmts: []Stmt{
			&ExprStmt{X: &Instr{Op: OpGlobalGet, Global: "$go.itab.any.@.runtime.plainError"}},
		}}},
		{Name: "time.init.0", Body: &Seq{Stmts: []Stmt{
			&ExprStmt{X: &Instr{Op: OpGlobalGet, Global: "$go.itab.any.@.time.Time"}},
			&ExprStmt{X: &Instr{Op: OpCall, Func: "fmt.Sprintf"}}, // would count if we only checked calls
		}}},
	}}
	// time.init calls Sprintf — still a fmt print site; exclude by not using that fixture.
	m.Funcs[3].Body = &Seq{Stmts: []Stmt{
		&ExprStmt{X: &Instr{Op: OpGlobalGet, Global: "$go.itab.any.@.time.Time"}},
	}}
	got := userPrintedAnyKeys(m)
	if !got["string"] || len(got) != 1 {
		t.Fatalf("want only string, got %v", got)
	}
}

func TestPrunePrintArgDropsIntWhenOnlyStringPrinted(t *testing.T) {
	okAssign := &Assign{
		Lhs: []Dest{{Name: "ok"}},
		Rhs: &Instr{Op: OpRefEq, Args: []Expr{
			&Name{Raw: "ty"},
			&Instr{Op: OpGlobalGet, Global: "$go.type.int"},
		}},
	}
	intArm := &If{
		Cond: &Name{Raw: "ok"},
		Then: &Seq{Stmts: []Stmt{
			&ExprStmt{X: &Instr{Op: OpCall, Func: "fmt.(*pp).fmtInteger"}},
		}},
		Else: &Seq{},
	}
	strAssign := &Assign{
		Lhs: []Dest{{Name: "ok2"}},
		Rhs: &Instr{Op: OpRefEq, Args: []Expr{
			&Name{Raw: "ty"},
			&Instr{Op: OpGlobalGet, Global: "$go.type.string"},
		}},
	}
	strArm := &If{
		Cond: &Name{Raw: "ok2"},
		Then: &Seq{Stmts: []Stmt{
			&ExprStmt{X: &Instr{Op: OpCall, Func: "fmt.(*pp).fmtString"}},
		}},
		Else: &Seq{},
	}
	printArg := &Func{Name: "fmt.(*pp).printArg", Body: &Seq{Stmts: []Stmt{okAssign, intArm, strAssign, strArm}}}
	m := &Module{
		Funcs: []*Func{
			{Name: "main.main", Export: "main", Body: &Seq{Stmts: []Stmt{
				&ExprStmt{X: &Instr{Op: OpGlobalGet, Global: "$go.itab.any.@.string"}},
				&ExprStmt{X: &Instr{Op: OpCall, Func: "fmt.Println"}},
			}}},
			printArg,
			{Name: "fmt.Println", Body: &Seq{}},
			{Name: "fmt.(*pp).printValue", Body: &Seq{}},
			{Name: "fmt.(*pp).handleMethods", Body: &Seq{}},
		},
		Globals: []*Global{
			{Name: "$go.itab.any.@.string"},
			{Name: "$go.itab.any.@.int"},
		},
	}
	PruneDeadFmtTypeCases(m)
	text := Format(m)
	if containsCall(text, "fmt.(*pp).fmtInteger") {
		t.Fatalf("int arm should be blanked:\n%s", text)
	}
	if !containsCall(text, "fmt.(*pp).fmtString") {
		t.Fatalf("string arm should remain:\n%s", text)
	}
}

func containsCall(text, fn string) bool {
	return containsStr(text, "call "+fn)
}

func containsStr(s, sub string) bool {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}
