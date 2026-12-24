package lower_test

import (
	"strings"
	"testing"

	"github.com/achille-roussel/wasmgc-go/internal/ir"
	"github.com/achille-roussel/wasmgc-go/internal/lower"
)

// Round 7: value struct read-before-write still gets a zero (nested array).
func TestRound7ValueStructZeroBeforeRead(t *testing.T) {
	m := mustCompile(t, `package main
type Box struct { N int; A [4]byte }
func main() {
	var b Box
	println(b.N)
	println(int(b.A[0]))
}
`)
	fn := funcIR(t, m, "main.main")
	if !strings.Contains(fn, "struct.new") && !strings.Contains(fn, "struct.new_default") {
		t.Fatalf("expected value-struct zero init:\n%s", fn)
	}
}

// Round 7: flat value structs may use struct.new_default.
func TestRound7FlatStructNewDefault(t *testing.T) {
	m := mustCompile(t, `package main
type S struct { X int }
func main() {
	var s S
	println(s.X)
}
`)
	fn := funcIR(t, m, "main.main")
	if !strings.Contains(fn, "struct.new_default") {
		t.Fatalf("expected struct.new_default for flat S:\n%s", fn)
	}
}

// Round 7: outlined $go.checkIndex appears for indexed loads.
func TestRound7OutlinedCheckIndex(t *testing.T) {
	m := mustCompile(t, `package main
func main() {
	s := []int{1, 2, 3}
	println(s[1])
}
`)
	if err := lower.RuntimeOps(m); err != nil {
		t.Fatal(err)
	}
	text := ir.Format(m)
	if !strings.Contains(text, "func $go.checkIndex") {
		t.Fatalf("expected $go.checkIndex helper:\n%s", text)
	}
	if !strings.Contains(text, "call $go.checkIndex") {
		t.Fatalf("expected call $go.checkIndex:\n%s", text)
	}
}

// Round 7: direct field access on a local pointer skips pf scratch copy.
func TestRound7DirectFieldAccess(t *testing.T) {
	m := mustCompile(t, `package main
type S struct { X int }
func f(p *S) int { return p.X }
func main() { println(f(&S{X: 7})) }
`)
	fn := funcIR(t, m, "main.f")
	if strings.Contains(fn, "var pf ") {
		t.Fatalf("expected no pf scratch for local pointer field get:\n%s", fn)
	}
	if !strings.Contains(fn, "panicIfNull") && !strings.Contains(fn, "$go.panicIfNull") {
		t.Fatalf("expected nil check on first field access:\n%s", fn)
	}
}

func funcIR(t *testing.T, m *ir.Module, name string) string {
	t.Helper()
	for _, f := range m.Funcs {
		if f.Name == name {
			return ir.Format(&ir.Module{Funcs: []*ir.Func{f}})
		}
	}
	t.Fatalf("func %s not found", name)
	return ""
}
