package ir

import "testing"

func TestUserPrintedAnyKeysScansCrossPackageBoxing(t *testing.T) {
	// pkga never calls fmt; main prints the returned any. Boxing in pkga
	// must still count as print-reachable. reflect.Value.Interface must not.
	m := &Module{Funcs: []*Func{
		{Name: "main.run", Export: "run", Body: &Seq{Stmts: []Stmt{
			&ExprStmt{X: &Instr{Op: OpCall, Func: "errors.init.0"}},
			&ExprStmt{X: &Instr{Op: OpCall, Func: "main.main"}},
		}}},
		{Name: "main.main", Body: &Seq{Stmts: []Stmt{
			&ExprStmt{X: &Instr{Op: OpCall, Func: "pkga.GetFloat"}},
			&ExprStmt{X: &Instr{Op: OpCall, Func: "fmt.Println"}},
		}}},
		{Name: "pkga.GetFloat", Body: &Seq{Stmts: []Stmt{
			&ExprStmt{X: &Instr{Op: OpGlobalGet, Global: "$go.itab.any.@.float64"}},
		}}},
		{Name: "errors.init.0", Body: &Seq{Stmts: []Stmt{
			&ExprStmt{X: &Instr{Op: OpGlobalGet, Global: "$go.itab.any.@.*error"}},
		}}},
		{Name: "reflect.Value.Interface", Body: &Seq{Stmts: []Stmt{
			&ExprStmt{X: &Instr{Op: OpGlobalGet, Global: "$go.itab.any.@.int"}},
		}}},
		{Name: "fmt.Println", Body: &Seq{}},
	}}
	got := userPrintedAnyKeys(m)
	if !got["float64"] {
		t.Fatalf("cross-package float64 box missing: %v", got)
	}
	if !got["*error"] {
		t.Fatalf("reachable errors.init *error box should count: %v", got)
	}
	if got["int"] {
		t.Fatalf("reflect.Value.Interface int must not count: %v", got)
	}
}

func TestUserPrintedAnyKeysIgnoresUnreachable(t *testing.T) {
	m := &Module{Funcs: []*Func{
		{Name: "main.main", Export: "main", Body: &Seq{Stmts: []Stmt{
			&ExprStmt{X: &Instr{Op: OpGlobalGet, Global: "$go.itab.any.@.string"}},
			&ExprStmt{X: &Instr{Op: OpCall, Func: "fmt.Println"}},
		}}},
		{Name: "dead.pkg.Box", Body: &Seq{Stmts: []Stmt{
			&ExprStmt{X: &Instr{Op: OpGlobalGet, Global: "$go.itab.any.@.float64"}},
		}}},
		{Name: "fmt.Println", Body: &Seq{}},
	}}
	got := userPrintedAnyKeys(m)
	if !got["string"] || got["float64"] {
		t.Fatalf("want only string from reachable main, got %v", got)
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
