package ir

import "testing"

func TestUserPrintedAnyKeysIgnoresOtherPackageInits(t *testing.T) {
	m := &Module{Funcs: []*Func{
		{Name: "main.main", Body: &Seq{Stmts: []Stmt{
			&ExprStmt{X: &Instr{Op: OpGlobalGet, Global: "$go.itab.any.@.string"}},
			&ExprStmt{X: &Instr{Op: OpCall, Func: "fmt.Println"}},
		}}},
		{Name: "main.init.0", Body: &Seq{Stmts: []Stmt{
			&ExprStmt{X: &Instr{Op: OpGlobalGet, Global: "$go.itab.any.@.float64"}},
		}}},
		{Name: "errors.init.0", Body: &Seq{Stmts: []Stmt{
			&ExprStmt{X: &Instr{Op: OpGlobalGet, Global: "$go.itab.any.@.*error"}},
		}}},
		{Name: "runtime.panicNil", Body: &Seq{Stmts: []Stmt{
			&ExprStmt{X: &Instr{Op: OpGlobalGet, Global: "$go.itab.any.@.runtime.plainError"}},
		}}},
	}}
	got := userPrintedAnyKeys(m)
	if !got["string"] || !got["float64"] {
		t.Fatalf("want string+float64 from main package, got %v", got)
	}
	if got["*error"] || got["runtime.plainError"] {
		t.Fatalf("other-package inits leaked: %v", got)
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
