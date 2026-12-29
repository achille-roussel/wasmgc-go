package ir

import "testing"

func TestPackageGlobalsStillRead_subpackageInitDoesNotKeepParent(t *testing.T) {
	// Old scan skipped every init whose name starts with pkg+".", so a
	// time.tzdata.init that reads time.localLoc must not keep time "still
	// read". The shared cache previously excluded only the exact package.
	m := &Module{
		Funcs: []*Func{
			{
				Name: "time.tzdata.init.0",
				Body: &Seq{Stmts: []Stmt{
					&ExprStmt{X: &Instr{Op: OpGlobalGet, Global: "time.localLoc"}},
				}},
			},
			{
				Name: "main.main",
				Body: &Seq{Stmts: []Stmt{&Return{}}},
			},
		},
	}
	if packageGlobalsStillRead(m, "time") {
		t.Fatal("subpackage init get of time.localLoc must not count as time still read")
	}
	cache := newPkgGlobalReadCache(m)
	if packageGlobalsStillReadCached(m, "time", cache) {
		t.Fatal("cached lookup: subpackage init get of time.localLoc must not count")
	}
}

func TestPackageGlobalsStillRead_otherPackageInitKeepsParent(t *testing.T) {
	m := &Module{
		Funcs: []*Func{
			{
				Name: "encoding.json.v2.init.0",
				Body: &Seq{Stmts: []Stmt{
					&ExprStmt{X: &Instr{Op: OpGlobalGet, Global: "time.localLoc"}},
				}},
			},
		},
	}
	if !packageGlobalsStillRead(m, "time") {
		t.Fatal("foreign init get of time.localLoc should keep time still read")
	}
}

func TestScrubDeadGlobalStores_reportsLocalsTrim(t *testing.T) {
	used := &Var{Name: "t"}
	unused := &Var{Name: "dead"}
	m := &Module{
		Globals: []*Global{
			{Name: "live.flag", Typ: TypeI32},
		},
		Funcs: []*Func{
			{
				Name: "main.main",
				Body: &Seq{Stmts: []Stmt{
					&ExprStmt{X: &Instr{Op: OpGlobalGet, Global: "live.flag"}},
				}},
			},
			{
				Name:   "pkg.init.0",
				Locals: []*Var{used, unused},
				Body: &Seq{Stmts: []Stmt{
					&Assign{Lhs: []Dest{{Var: used, Name: "t"}}, Rhs: &Const{Op: OpI32Const, I64: 1}},
					&Assign{Rhs: &Instr{Op: OpGlobalSet, Global: "live.flag", Args: []Expr{&Name{Var: used, Raw: "t"}}}},
					&Return{},
				}},
			},
		},
	}
	if !scrubDeadGlobalStores(m) {
		t.Fatal("expected changed signal when usedLocals trims unused init locals")
	}
	init := m.LookupFunc("pkg.init.0")
	if init == nil {
		t.Fatal("pkg.init.0 missing")
	}
	if len(init.Locals) != 1 || init.Locals[0] != used {
		t.Fatalf("locals = %v, want only t", init.Locals)
	}
}
