package lower_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/achille-roussel/wasmgc-go/internal/ir"
	"github.com/achille-roussel/wasmgc-go/internal/lower"
	"github.com/achille-roussel/wasmgc-go/internal/pipeline"
	"github.com/achille-roussel/wasmgc-go/internal/stdlib"
)

func TestNoShadowStackIR(t *testing.T) {
	if !pipeline.Default.Real() {
		t.Fatal("expected real pipeline")
	}
	root, err := stdlib.CompilerModuleRoot()
	if err != nil {
		t.Fatal(err)
	}
	p, err := stdlib.DefaultPaths(root)
	if err != nil {
		t.Fatal(err)
	}
	mat, err := stdlib.Materialize(p)
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(root, "cmd/wasmgc-go/testdata/framepos_lines")
	if _, err := os.Stat(dir); err != nil {
		t.Fatal(err)
	}
	text, _, err := pipeline.DumpIR(pipeline.Options{Dir: dir, GOROOT: mat.GOROOT})
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"runtime.pushFrame", "runtime.popFrame", "runtime.setFramePos", "runtime.setFrameLine"} {
		if strings.Contains(text, name) {
			t.Fatalf("lower IR must not emit %s:\n%s", name, text)
		}
	}
}

func TestAttachIRPos(t *testing.T) {
	src := `package main

func add(a, b int) int { return a + b }

type T struct{}

func (T) A() int { return 1 }

func main() {
	_ = add(1, 2)
	var v T
	_ = v.
		A()
	s := []int{1}
	_ = s[2]
	panic("x")
}
`
	m, err := lower.Compile("pos.go", src)
	if err != nil {
		t.Fatal(err)
	}

	mainFn := m.LookupFunc("main.main")
	if mainFn == nil {
		t.Fatal("main.main missing")
	}
	if !mainFn.Pos.IsValid() || mainFn.Pos.Line <= 0 {
		t.Fatalf("main.main Func.Pos = %+v, want a valid defer-return position", mainFn.Pos)
	}

	addFn := m.LookupFunc("main.add")
	if addFn == nil {
		t.Fatal("main.add missing")
	}
	if addFn.Pos.Line != 3 {
		t.Fatalf("main.add Func.Pos.Line = %d, want 3 (body rbrace)", addFn.Pos.Line)
	}

	var addCall, methodCall, indexCheck, throwPanic *ir.Instr
	walkInstrs(mainFn.Body, func(in *ir.Instr) {
		switch {
		case in.Op == ir.OpCall && in.Func == "main.add":
			addCall = in
		case in.Op == ir.OpCall && strings.HasSuffix(in.Func, ".A"):
			methodCall = in
		case in.Op == ir.OpCall && (in.Func == "$go.checkIndex" || in.Func == "runtime.panicIndex"):
			indexCheck = in
		case in.Op == ir.OpCall && in.Func == "runtime.throwPanic":
			throwPanic = in
		}
	})
	if addCall == nil {
		t.Fatal("missing call to main.add")
	}
	if addCall.Pos.Line != 10 {
		t.Fatalf("add call Pos.Line = %d, want 10", addCall.Pos.Line)
	}
	if methodCall == nil {
		t.Fatal("missing method call T.A")
	}
	if methodCall.Pos.Line != 13 {
		t.Fatalf("method call Pos.Line = %d, want 13 (selector A, not receiver)", methodCall.Pos.Line)
	}
	if indexCheck == nil {
		t.Fatal("missing bounds-check / panicIndex call")
	}
	if indexCheck.Pos.Line != 15 {
		t.Fatalf("index panic Pos.Line = %d, want 15", indexCheck.Pos.Line)
	}
	if throwPanic == nil {
		t.Fatal("missing runtime.throwPanic")
	}
	if throwPanic.Pos.Line != 16 {
		t.Fatalf("panic Pos.Line = %d, want 16", throwPanic.Pos.Line)
	}
}

func TestRuntimeOpsPreservesTrapPos(t *testing.T) {
	src := `package main

func main() {
	var p *int
	_ = *p
	s := []int{1}
	s[2] = 3
}
`
	m, err := lower.Compile("trap.go", src)
	if err != nil {
		t.Fatal(err)
	}
	if err := lower.RuntimeOps(m); err != nil {
		t.Fatal(err)
	}
	mainFn := m.LookupFunc("main.main")
	if mainFn == nil {
		t.Fatal("main.main missing")
	}
	var nilCheck, sliceSetCheck *ir.Instr
	walkInstrs(mainFn.Body, func(in *ir.Instr) {
		if in.Op != ir.OpCall {
			return
		}
		switch in.Func {
		case "$go.panicIfNull":
			nilCheck = in
		case "$go.checkIndex", "runtime.panicIndex":
			if sliceSetCheck == nil {
				sliceSetCheck = in
			}
		}
	})
	if nilCheck == nil {
		t.Fatal("missing $go.panicIfNull after RuntimeOps")
	}
	if nilCheck.Pos.Line != 5 {
		t.Fatalf("nil deref Pos.Line = %d, want 5", nilCheck.Pos.Line)
	}
	if sliceSetCheck == nil {
		t.Fatal("missing slice-assign bounds check after RuntimeOps")
	}
	if sliceSetCheck.Pos.Line != 7 {
		t.Fatalf("slice assign Pos.Line = %d, want 7", sliceSetCheck.Pos.Line)
	}
}

func TestLineDirectiveEmptyFile(t *testing.T) {
	src := "package main\n" +
		"func main() {\n" +
		"//line :40\n" +
		"	f()\n" +
		"}\n" +
		"func f() {}\n"
	m, err := lower.Compile("dir.go", src)
	if err != nil {
		t.Fatal(err)
	}
	mainFn := m.LookupFunc("main.main")
	if mainFn == nil {
		t.Fatal("main.main missing")
	}
	var call *ir.Instr
	walkInstrs(mainFn.Body, func(in *ir.Instr) {
		if in.Op == ir.OpCall && in.Func == "main.f" {
			call = in
		}
	})
	if call == nil {
		t.Fatal("missing call to main.f")
	}
	if call.Pos.File != "" {
		t.Fatalf("//line :N must keep empty File, got %q", call.Pos.File)
	}
	if call.Pos.Line != 40 {
		t.Fatalf("//line :N call Pos.Line = %d, want 40", call.Pos.Line)
	}
}

func walkInstrs(n any, fn func(*ir.Instr)) {
	switch n := n.(type) {
	case *ir.Instr:
		fn(n)
		for _, a := range n.Args {
			walkInstrs(a, fn)
		}
	case *ir.Assign:
		walkInstrs(n.Rhs, fn)
	case *ir.ExprStmt:
		walkInstrs(n.X, fn)
	case *ir.Return:
		for _, r := range n.Results {
			walkInstrs(r, fn)
		}
	case *ir.Br:
		walkInstrs(n.Cond, fn)
		for _, a := range n.Args {
			walkInstrs(a, fn)
		}
	case *ir.Seq:
		for _, s := range n.Stmts {
			walkInstrs(s, fn)
		}
	case *ir.Block:
		walkInstrs(n.Body, fn)
	case *ir.Loop:
		walkInstrs(n.Body, fn)
	case *ir.If:
		walkInstrs(n.Cond, fn)
		walkInstrs(n.Then, fn)
		walkInstrs(n.Else, fn)
	case *ir.Switch:
		walkInstrs(n.Tag, fn)
		for _, c := range n.Cases {
			walkInstrs(c.Body, fn)
		}
		walkInstrs(n.Default, fn)
	case *ir.Try:
		walkInstrs(n.Body, fn)
		walkInstrs(n.Handler, fn)
	case *ir.Dispatch:
		for _, arm := range n.Arms {
			walkInstrs(arm, fn)
		}
	case []ir.Stmt:
		for _, s := range n {
			walkInstrs(s, fn)
		}
	}
}
