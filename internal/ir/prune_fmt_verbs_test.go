package ir

import "testing"

func TestIsPrintfFamilyFunc(t *testing.T) {
	for _, name := range []string{
		"fmt.Printf", "fmt.Sprintf", "fmt.Fprintf", "fmt.Appendf", "fmt.Errorf",
		"fmt.Sprintf$clos", "fmt.Printf$clos",
	} {
		if !isPrintfFamilyFunc(name) {
			t.Errorf("isPrintfFamilyFunc(%q)=false", name)
		}
	}
	if isPrintfFamilyFunc("fmt.Println") || isPrintfFamilyFunc("fmt.Sprintf$closer") {
		t.Fatal("Println and non-$clos suffixes must not count as Printf-family values")
	}
}

func TestPruneDeadFmtVerbsKeepsIndirectSprintf(t *testing.T) {
	// Direct constant Printf("%d") plus fn := fmt.Sprintf must not drop %q.
	qArm := &If{
		Cond: &Instr{Op: OpI32Eq, Args: []Expr{
			&Name{Raw: "verb"},
			&Const{Op: OpI32Const, I64: int64('q')},
		}},
		Then: &Seq{Stmts: []Stmt{
			&ExprStmt{X: &Instr{Op: OpCall, Func: "strconv.appendEscapedRune"}},
		}},
		Else: &Seq{},
	}
	printArg := &Func{Name: "fmt.(*pp).printArg", Body: &Seq{Stmts: []Stmt{qArm}}}
	mainFn := &Func{
		Name:   "main.main",
		Export: "main",
		Body: &Seq{Stmts: []Stmt{
			&ExprStmt{X: &Instr{Op: OpCall, Func: "fmt.Printf", Args: []Expr{
				&Const{Op: OpStringLit, Str: "%d\n"},
			}}},
			&Assign{
				Lhs: []Dest{{Name: "fn"}},
				Rhs: &Instr{Op: OpStructNew, Args: []Expr{
					&Instr{Op: OpRefFunc, Func: "fmt.Sprintf$clos"},
				}},
			},
		}},
	}
	m := &Module{Funcs: []*Func{
		mainFn,
		printArg,
		{Name: "fmt.Printf", Body: &Seq{}},
		{Name: "fmt.Sprintf", Body: &Seq{}},
		{Name: "fmt.Sprintf$clos", Body: &Seq{Stmts: []Stmt{
			&Return{Results: []Expr{&Instr{Op: OpCall, Func: "fmt.Sprintf"}}},
		}}},
		{Name: "fmt.(*pp).doPrintf", Body: &Seq{}},
	}}
	PruneDeadFmtVerbs(m)
	body := printArg.Body.(*Seq)
	if len(body.Stmts) != 1 {
		t.Fatalf("indirect Sprintf must keep %%q arm, got %d stmts", len(body.Stmts))
	}
	if _, ok := body.Stmts[0].(*If); !ok {
		t.Fatalf("%%q arm was folded away: %#v", body.Stmts[0])
	}
}

func TestPruneDeadFmtVerbsPrintlnOnlyStillPrunes(t *testing.T) {
	qArm := &If{
		Cond: &Instr{Op: OpI32Eq, Args: []Expr{
			&Name{Raw: "verb"},
			&Const{Op: OpI32Const, I64: int64('q')},
		}},
		Then: &Seq{Stmts: []Stmt{
			&ExprStmt{X: &Instr{Op: OpCall, Func: "strconv.appendEscapedRune"}},
		}},
		Else: &Seq{},
	}
	printArg := &Func{Name: "fmt.(*pp).printArg", Body: &Seq{Stmts: []Stmt{qArm}}}
	m := &Module{Funcs: []*Func{
		{Name: "main.main", Export: "main", Body: &Seq{Stmts: []Stmt{
			&ExprStmt{X: &Instr{Op: OpCall, Func: "fmt.Println"}},
		}}},
		printArg,
		{Name: "fmt.Println", Body: &Seq{}},
		{Name: "fmt.(*pp).doPrintf", Body: &Seq{}},
	}}
	PruneDeadFmtVerbs(m)
	body := printArg.Body.(*Seq)
	if len(body.Stmts) != 0 {
		t.Fatalf("Println-only should still prune %%q, got %#v", body.Stmts)
	}
}
