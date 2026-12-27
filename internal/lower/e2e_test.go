package lower_test

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/achille-roussel/wasmgc-go/internal/codegen"
	"github.com/achille-roussel/wasmgc-go/internal/escape"
	"github.com/achille-roussel/wasmgc-go/internal/ir"
	"github.com/achille-roussel/wasmgc-go/internal/lower"
)

func repoRoot(t *testing.T) string {
	t.Helper()
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("no caller")
	}
	return filepath.Clean(filepath.Join(filepath.Dir(file), "..", ".."))
}

func lowerToWasm(t *testing.T, src string) []byte {
	t.Helper()
	m, err := lower.Compile("e2e.go", src)
	if err != nil {
		t.Fatal(err)
	}
	if err := escape.Analyze(m); err != nil {
		t.Fatal(err)
	}
	if err := lower.RuntimeOps(m); err != nil {
		t.Fatal(err)
	}
	if !m.Low {
		t.Fatal("expected Low module")
	}
	if err := ir.Verify(m); err != nil {
		t.Fatalf("verify: %v\n%s", err, ir.Format(m))
	}
	b, err := codegen.Module(m, codegen.Options{SynthPrintRuntime: true})
	if err != nil {
		t.Fatalf("codegen: %v\n%s", err, ir.Format(m))
	}
	return b
}

func runNode(t *testing.T, wasm []byte, wantStdout string) {
	t.Helper()
	if _, err := exec.LookPath("node"); err != nil {
		t.Skip("node not installed")
	}
	dir := t.TempDir()
	wasmPath := filepath.Join(dir, "prog.wasm")
	if err := os.WriteFile(wasmPath, wasm, 0o644); err != nil {
		t.Fatal(err)
	}
	glue := filepath.Join(repoRoot(t), "lib", "wasmgc.js")
	cmd := exec.Command("node", glue, wasmPath)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		t.Fatalf("node: %v\nstderr: %s\nstdout: %s", err, stderr.String(), stdout.String())
	}
	if stdout.String() != wantStdout {
		t.Fatalf("stdout %q, want %q", stdout.String(), wantStdout)
	}
}

func TestE2EEmptyMain(t *testing.T) {
	b := lowerToWasm(t, `package main
func main() {}
`)
	runNode(t, b, "")
}

func TestE2EPrintln(t *testing.T) {
	b := lowerToWasm(t, `package main
func main() {
	println("hello, world")
}
`)
	runNode(t, b, "hello, world\n")
}

// Closure bodies take an implicit IR param named "clos". A Go parameter or
// capture with that name must not steal the receiver slot (deferClosure's
// callBuilder is `func(child, clos, fieldOf)` and trapped on stage1).
func TestE2EClosParamName(t *testing.T) {
	b := lowerToWasm(t, `package main
func add(clos int) int { return clos + 1 }
func main() {
	n := 7
	f := func(clos int) int { return n + clos }
	println(f(3))
	g := add
	println(g(9))
	clos := 4
	h := func() { println(clos) }
	h()
}
`)
	runNode(t, b, "10\n10\n4\n")
}

// Assignments to an address-taken local must write the cell even when &x
// appears later in the function (deferClosure appends then takes &stmts).
func TestE2EAddrTakenSliceAfterAssign(t *testing.T) {
	b := lowerToWasm(t, `package main
func maybe(p *[]int) {
	*p = append(*p, 99)
}
func main() {
	var s []int
	s = append(s, 1)
	if false {
		maybe(&s)
	}
	println(len(s), s[0])
}
`)
	runNode(t, b, "1 1\n")
}

// Address-taken struct locals declared in a loop must be distinct objects.
// Otherwise go/types.replaceRecvType's `newsig := *sig; &newsig` aliases every
// method onto one Signature and Equal picks up Hash's parameter types.
func TestE2ELoopStructAddr(t *testing.T) {
	b := lowerToWasm(t, `package main
type Sig struct{ a, b int }
func main() {
	in := []Sig{{1, 10}, {2, 20}, {3, 30}}
	var out []*Sig
	for _, s := range in {
		copy := s
		out = append(out, &copy)
	}
	same := 0
	if out[0] == out[1] {
		same = 1
	}
	println(out[0].a, out[0].b, same)
	println(out[1].a, out[1].b)
	println(out[2].a, out[2].b)
}
`)
	runNode(t, b, "1 10 0\n2 20\n3 30\n")
}

// Value-receiver clone must land in the address-taken cell. Otherwise
// WithPadding-style `clone; mutate; return &recv` writes the caller's object
// (encoding/base64 StdEncoding lost padding when RawStdEncoding inited).
func TestE2EValueRecvAddrClone(t *testing.T) {
	b := lowerToWasm(t, `package main
type Enc struct{ pad int }
func (e Enc) WithPad(p int) *Enc {
	e.pad = p
	return &e
}
var Std = Enc{pad: 1}
func main() {
	p := Std.WithPad(-1)
	println(Std.pad, p.pad)
}
`)
	runNode(t, b, "1 -1\n")
}

// Nested struct fields in a composite literal must copy. Assignment updates
// the source in place; aliasing would rewrite every stored copy. The
// self-host compiler hit this in emitGlobals / AddGlobal.
func TestE2ENestedStructCompositeCopy(t *testing.T) {
	b := lowerToWasm(t, `package main
type Inner struct { N int }
type Outer struct { Inner Inner }
func add(gs []Outer, o Outer) []Outer { return append(gs, o) }
func main() {
	var gs []Outer
	var in Inner
	for i := 1; i <= 3; i++ {
		in = Inner{N: i}
		gs = add(gs, Outer{Inner: in})
	}
	in.N = 99
	for i := 0; i < len(gs); i++ {
		println(gs[i].Inner.N)
	}
}
`)
	runNode(t, b, "1\n2\n3\n")
}

// In-place field writes must not rewrite nested copies already stored in a
// composite literal. The previous test reseated `in = Inner{N: i}`, which
// hid aliasing; emitGlobals mutates one ValType local and stores it.
func TestE2ENestedStructCompositeInPlace(t *testing.T) {
	b := lowerToWasm(t, `package main
type Inner struct { N int }
type Outer struct { Inner Inner }
func main() {
	var gs []Outer
	var in Inner
	for i := 1; i <= 3; i++ {
		in.N = i
		gs = append(gs, Outer{Inner: in})
	}
	in.N = 99
	for i := 0; i < len(gs); i++ {
		println(gs[i].Inner.N)
	}
}
`)
	runNode(t, b, "1\n2\n3\n")
}

func TestE2ELoopAddrCells(t *testing.T) {
	b := lowerToWasm(t, `package main
func main() {
	var ps []*int
	for i := 0; i < 3; i++ {
		var t int
		t = i + 1
		ps = append(ps, &t)
	}
	println(*ps[0], *ps[1], *ps[2])
	var rs []*int
	for i := range 3 {
		rs = append(rs, &i)
	}
	println(*rs[0], *rs[1], *rs[2])
}
`)
	runNode(t, b, "1 2 3\n0 1 2\n")
}

// Assign-form range reuses the same binding, so stored &v pointers alias
// (escape.go range_escapes2). DEFINE-form range still gets a fresh cell.
func TestE2ERangeAssignAddrAlias(t *testing.T) {
	b := lowerToWasm(t, `package main
func main() {
	var a [2]int
	a[0] = 101
	a[1] = 102
	var p [2]*int
	var k, v int
	for k, v = range a {
		p[k] = &v
	}
	same := 0
	if p[0] == p[1] {
		same = 1
	}
	println(*p[0], *p[1], same)
	var q [2]*int
	for i, x := range a {
		q[i] = &x
	}
	diff := 0
	if q[0] != q[1] {
		diff = 1
	}
	println(*q[0], *q[1], diff)
}
`)
	runNode(t, b, "102 102 1\n101 102 1\n")
}

// A captured slice assigned before range-over-func must keep later writes.
// issue69507 shrinks `all = all[:k]` then continues, and only later ranges
// Keys(bestM) which captures all.
func TestE2ERangeFuncCapturedSliceShrink(t *testing.T) {
	b := lowerToWasm(t, `package main
func seq(yield func(int) bool) {
	yield(1)
}
func main() {
	all := []int{2, 1}
	steps := 0
	for len(all) > 0 {
		cur := all[0]
		next := []int{}
		for i := 1; i < len(all); i++ {
			next = append(next, all[i])
		}
		all = next
		if cur == 1 {
			steps++
			continue
		}
		for c := range seq {
			all = append(all, c)
		}
		steps++
		if steps > 8 {
			println("loop")
			return
		}
	}
	println("ok", steps)
}
`)
	runNode(t, b, "ok 3\n")
}

// Captured 3-clause indexes must not restore a stale cell over i++
// (gcgort chanT: for i := 0; i < mods; i++ { go func() { a <- i }() }).
func TestE2ECapturedForIndexProgress(t *testing.T) {
	b := lowerToWasm(t, `package main
func main() {
	var fs []func() int
	n := 0
	for i := 0; i < 5; i++ {
		fs = append(fs, func() int { return i })
		n++
		if n > 8 {
			println("loop")
			return
		}
	}
	println(n, fs[0](), fs[4]())
}
`)
	runNode(t, b, "5 0 4\n")
}

func TestE2EFib(t *testing.T) {
	b := lowerToWasm(t, `package main
func fib(n int) int {
	if n < 2 {
		return n
	}
	return fib(n-1) + fib(n-2)
}
func main() {
	println(fib(20))
}
`)
	runNode(t, b, "6765\n")
}

func TestE2ERangeFunc(t *testing.T) {
	b := lowerToWasm(t, `package main
func seq(yield func(int) bool) {
	if !yield(1) {
		return
	}
	if !yield(2) {
		return
	}
}
func main() {
	for x := range seq {
		println(x)
	}
}
`)
	runNode(t, b, "1\n2\n")
}

// High-IR unit checks (full Node coverage lives in cmd/wasmgc-go e2e).

func TestIRNestedRangeFuncReturn(t *testing.T) {
	m := mustCompile(t, `package main
func outer(yield func(string) bool) {
	for _, s := range []string{"a,b", "c,wasm"} {
		if !yield(s) {
			return
		}
	}
}
func split(s string) func(func(string) bool) {
	return func(yield func(string) bool) {
		start := 0
		for i := 0; i < len(s); i++ {
			if s[i] == ',' {
				if !yield(s[start:i]) {
					return
				}
				start = i + 1
			}
		}
		yield(s[start:])
	}
}
func find() bool {
	for f := range outer {
		for t := range split(f) {
			if t == "wasm" {
				return true
			}
		}
	}
	return false
}
func main() {
	_ = find()
}
`)
	text := ir.Format(m)
	if !strings.Contains(text, "#rfstate0") || !strings.Contains(text, "#rfstate1") {
		t.Fatalf("expected unique nested #rfstateN vars\n%s", text)
	}
}

func TestIRMapRangeContinue(t *testing.T) {
	// continue inside for-range-map must br to a $cont that wraps the body.
	m := mustCompile(t, `package main
func main() {
	m := map[string]int{"a": 1, "skip": 99, "b": 2}
	sum := 0
	for k, v := range m {
		if k == "skip" {
			continue
		}
		sum += v
	}
	_ = sum
}
`)
	fn := m.LookupFunc("main.main")
	if fn == nil {
		t.Fatal("missing main.main")
	}
	if !contWrapsBodyContinue(fn.Body) {
		t.Fatalf("map-range continue $cont does not wrap body\n%s", ir.Format(m))
	}
}

func TestIRFieldPtrLocate(t *testing.T) {
	m := mustCompile(t, `package main
type node struct {
	key         int
	left, right *node
}
type tree struct{ root *node }
func (t *tree) locate(k int) (pos **node, parent *node) {
	pos, x := &t.root, t.root
	for x != nil {
		if k < x.key {
			pos, x, parent = &x.left, x.left, x
		} else if k > x.key {
			pos, x, parent = &x.right, x.right, x
		} else {
			break
		}
	}
	return pos, parent
}
func main() {
	var t tree
	pos, _ := t.locate(1)
	*pos = &node{key: 1}
	_, _ = t.locate(1)
}
`)
	_ = m
}

// contWrapsBodyContinue reports whether every br $cont.* is nested inside a
// Block named that same $cont (the range-map lowering bug put an empty $cont
// after the body, leaving continue out of scope).
func contWrapsBodyContinue(r ir.Region) bool {
	ok := true
	var walk func(ir.Region, map[string]bool)
	walk = func(r ir.Region, inCont map[string]bool) {
		if r == nil || !ok {
			return
		}
		switch r := r.(type) {
		case *ir.Seq:
			for _, s := range r.Stmts {
				walkStmt(s, inCont, &ok, walk)
			}
		case *ir.Block:
			next := inCont
			if strings.HasPrefix(r.Name, "$cont") {
				next = copyStrSet(inCont)
				next[r.Name] = true
			}
			walk(r.Body, next)
		case *ir.Loop:
			walk(r.Body, inCont)
		case *ir.If:
			walk(r.Then, inCont)
			walk(r.Else, inCont)
		case *ir.Switch:
			for _, c := range r.Cases {
				walk(c.Body, inCont)
			}
			walk(r.Default, inCont)
		case *ir.Try:
			walk(r.Body, inCont)
			walk(r.Handler, inCont)
		case *ir.Dispatch:
			for _, a := range r.Arms {
				walk(a, inCont)
			}
		}
	}
	walk(r, map[string]bool{})
	return ok
}

func walkStmt(s ir.Stmt, inCont map[string]bool, ok *bool, walk func(ir.Region, map[string]bool)) {
	if s == nil || !*ok {
		return
	}
	switch s := s.(type) {
	case *ir.Br:
		if strings.HasPrefix(s.Label, "$cont") && !inCont[s.Label] {
			*ok = false
		}
	case *ir.Block:
		next := inCont
		if strings.HasPrefix(s.Name, "$cont") {
			next = copyStrSet(inCont)
			next[s.Name] = true
		}
		walk(s.Body, next)
	case *ir.Loop:
		walk(s.Body, inCont)
	case *ir.If:
		walk(s.Then, inCont)
		walk(s.Else, inCont)
	case *ir.Switch:
		for _, c := range s.Cases {
			walk(c.Body, inCont)
		}
		walk(s.Default, inCont)
	case *ir.Try:
		walk(s.Body, inCont)
		walk(s.Handler, inCont)
	case *ir.Dispatch:
		for _, a := range s.Arms {
			walk(a, inCont)
		}
	case *ir.Seq:
		for _, st := range s.Stmts {
			walkStmt(st, inCont, ok, walk)
		}
	}
}

func copyStrSet(m map[string]bool) map[string]bool {
	out := make(map[string]bool, len(m)+1)
	for k, v := range m {
		out[k] = v
	}
	return out
}
