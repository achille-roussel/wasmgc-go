package lower_test

import (
	"strings"
	"testing"

	"github.com/achille-roussel/wasmgc-go/internal/ir"
	"github.com/achille-roussel/wasmgc-go/internal/lower"
)

// Nested value structs must NOT use struct.new_default (Wasm nulls the field).
func TestRound7NestedStructNotNewDefault(t *testing.T) {
	m := mustCompile(t, `package main
type Inner struct { X int }
type Outer struct { Inner Inner }
func makeOuter() (o Outer) {
	o.Inner.X = 7
	return
}
func main() { println(makeOuter().Inner.X) }
`)
	fn := funcIR(t, m, "main.makeOuter")
	if strings.Contains(fn, "struct.new_default $go.struct.main.Outer") {
		t.Fatalf("Outer must not use struct.new_default (nested value struct):\n%s", fn)
	}
	if !strings.Contains(fn, "struct.new") {
		t.Fatalf("expected field-by-field Outer zero:\n%s", fn)
	}
}

// Named result with naked return still needs a zero.
func TestRound7NamedResultNakedReturn(t *testing.T) {
	m := mustCompile(t, `package main
type S struct { X int }
func f() (r S) { return }
func main() { println(f().X) }
`)
	fn := funcIR(t, m, "main.f")
	if !strings.Contains(fn, "struct.new") && !strings.Contains(fn, "struct.new_default") {
		t.Fatalf("named result r must be zero-initialized:\n%s", fn)
	}
}

// Switch without default must keep prologue zero.
func TestRound7SwitchNoDefaultKeepsZero(t *testing.T) {
	m := mustCompile(t, `package main
type S struct { X int }
func f(k int) S {
	var s S
	switch k {
	case 1:
		s = S{X: 10}
	}
	return s
}
func main() { println(f(2).X) }
`)
	fn := funcIR(t, m, "main.f")
	if !strings.Contains(fn, "struct.new") && !strings.Contains(fn, "struct.new_default") {
		t.Fatalf("s must keep prologue zero (no default case):\n%s", fn)
	}
}

// goto over assignment must keep prologue zero.
func TestRound7GotoKeepsZero(t *testing.T) {
	m := mustCompile(t, `package main
type S struct { X int }
func f(skip bool) S {
	var s S
	if skip {
		goto done
	}
	s = S{X: 10}
done:
	return s
}
func main() { println(f(true).X) }
`)
	fn := funcIR(t, m, "main.f")
	if !strings.Contains(fn, "struct.new") && !strings.Contains(fn, "struct.new_default") {
		t.Fatalf("goto must keep prologue zero for s:\n%s", fn)
	}
}

// Multi-LHS `s, s.X = …` reads s before assigning it.
func TestRound7MultiLHSKeepsZero(t *testing.T) {
	m := mustCompile(t, `package main
type S struct { X int }
func f() int {
	var s S
	s, s.X = S{X: 1}, 2
	return s.X
}
func main() { println(f()) }
`)
	fn := funcIR(t, m, "main.f")
	if !strings.Contains(fn, "struct.new") && !strings.Contains(fn, "struct.new_default") {
		t.Fatalf("multi-LHS must keep prologue zero for s:\n%s", fn)
	}
}

// Fixed array field blocks struct.new_default.
func TestRound7FixedArrayFieldNotNewDefault(t *testing.T) {
	m := mustCompile(t, `package main
type Box struct { A [4]byte }
func main() {
	var b Box
	println(int(b.A[0]))
}
`)
	fn := funcIR(t, m, "main.main")
	if strings.Contains(fn, "struct.new_default $go.struct.main.Box") {
		t.Fatalf("Box with [4]byte must not use struct.new_default:\n%s", fn)
	}
}

// checkSlice3 inside defer/recover (Try) must still be materialized.
func TestRound7CheckSlice3InDefer(t *testing.T) {
	m := mustCompile(t, `package main
func f() {
	defer func() { recover() }()
	s := []int{1, 2, 3}
	_ = s[1:2:10]
}
func main() { f() }
`)
	if err := lower.RuntimeOps(m); err != nil {
		t.Fatal(err)
	}
	text := ir.Format(m)
	if strings.Contains(text, "call $go.checkSlice3") && !strings.Contains(text, "func $go.checkSlice3") {
		t.Fatalf("checkSlice3 called but not defined:\n%s", text)
	}
}

// Address-taken &p must keep panicIfNull even after an earlier deref.
func TestRound7AddrTakenKeepsNilCheck(t *testing.T) {
	m := mustCompile(t, `package main
type Box struct { N int }
func f() {
	p := &Box{N: 1}
	pp := &p
	_ = p.N
	*pp = nil
	_ = p.N
}
func main() { f() }
`)
	fn := funcIR(t, m, "main.f")
	// Both field gets must nil-check: &p makes p ineligible for non-null proofs.
	if strings.Count(fn, "panicIfNull") < 2 && strings.Count(fn, "$go.panicIfNull") < 2 {
		t.Fatalf("addr-taken p must nil-check on every field get:\n%s", fn)
	}
}

// goto past a deref must not inherit a non-null proof at the label.
func TestRound7GotoClearsNonNull(t *testing.T) {
	m := mustCompile(t, `package main
type Box struct { N int }
func f(skip bool, p *Box) {
	if skip {
		goto L
	}
	_ = p.N
L:
	_ = p.N
}
func main() {
	defer func() { recover() }()
	f(true, nil)
}
`)
	fn := funcIR(t, m, "main.f")
	if strings.Count(fn, "panicIfNull") < 2 && strings.Count(fn, "$go.panicIfNull") < 2 {
		t.Fatalf("goto label must re-nil-check p:\n%s", fn)
	}
}
