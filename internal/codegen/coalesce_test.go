package codegen

import (
	"testing"

	"github.com/achille-roussel/wasmgc-go/internal/ir"
	"github.com/achille-roussel/wasmgc-go/internal/wasm"
)

func planLocals(t *testing.T, fn *ir.Func) (map[string]uint32, int) {
	t.Helper()
	m := &ir.Module{Low: true}
	m.Funcs = []*ir.Func{fn}
	if err := ir.Verify(m); err != nil {
		t.Fatal(err)
	}
	g := newGen(m, Options{})
	fe := newFuncEmitter(g, fn)

	var pending []pendingLocal
	seen := map[string]int{}
	addPending := func(name string, typ ir.Type) {
		if name == "" {
			return
		}
		if _, isParam := fe.localOf[name]; isParam {
			return
		}
		if _, ok := seen[name]; ok {
			return
		}
		if typ == nil {
			typ = ir.TypeI32
		}
		vt, err := g.valType(typ)
		if err != nil {
			vt = wasm.I32()
		}
		seen[name] = len(pending)
		pending = append(pending, pendingLocal{name: name, vt: vt})
	}
	for _, v := range fn.Locals {
		addPending(v.Name, v.Typ)
	}
	collectTemps(fn.Body, func(name string, typ ir.Type) {
		addPending(name, typ)
	})
	collectVarDefs(fn.Body, func(v *ir.Var) {
		addPending(v.Name, v.Typ)
	})
	uses := map[string]int{}
	countLocalUses(fn.Body, uses)
	for i := range pending {
		pending[i].uses = uses[pending[i].name]
	}
	paramNames := make([]string, len(fn.Params))
	for i, p := range fn.Params {
		paramNames[i] = p.Name
	}
	var alias map[string]string
	pending, alias = coalescePendingLocals(fn.Body, pending, paramNames)
	fe.assignGroupedLocals(pending)
	for name, rep := range alias {
		if name != rep {
			fe.localOf[name] = fe.localOf[rep]
		}
	}
	return fe.localOf, countLocals(fe.locals)
}

func sameSlot(t *testing.T, m map[string]uint32, a, b string) {
	t.Helper()
	if m[a] != m[b] {
		t.Fatalf("%s@%d and %s@%d expected same Wasm local", a, m[a], b, m[b])
	}
}

func diffSlot(t *testing.T, m map[string]uint32, a, b string) {
	t.Helper()
	if m[a] == m[b] {
		t.Fatalf("%s and %s expected different Wasm locals, both %d", a, b, m[a])
	}
}

func TestCoalesceIfElseDisjoint(t *testing.T) {
	src := `low
func main.f() {
  if i32.const 1 {
    %0 = i32.const 1
    call main.sink(%0)
  } else {
    %1 = i32.const 2
    call main.sink(%1)
  }
  return
}
func main.sink(x i32) { return }
`
	m, err := ir.Parse("if_coalesce.ir", src)
	if err != nil {
		t.Fatal(err)
	}
	loc, n := planLocals(t, m.Funcs[0])
	if n != 1 {
		t.Fatalf("want 1 non-param local slot, got %d", n)
	}
	sameSlot(t, loc, "%0", "%1")
}

func TestCoalesceLoopCarriedNoMerge(t *testing.T) {
	src := `low
func main.f() {
  var i i32
  var sum i32
  i = 0
  sum = 0
  block $done {
    loop $L {
      br_if $done i32.ge_u i, 5
      sum = i32.add sum, i
      i = i32.add i, 1
      br $L
    }
  }
  return
}
`
	m, err := ir.Parse("loop_coalesce.ir", src)
	if err != nil {
		t.Fatal(err)
	}
	loc, n := planLocals(t, m.Funcs[0])
	if n != 2 {
		t.Fatalf("want 2 slots (i and sum), got %d", n)
	}
	diffSlot(t, loc, "i", "sum")
}

func TestCoalesceLoopSequentialTemps(t *testing.T) {
	src := `low
func main.f() {
  loop $L {
    %0 = i32.const 1
    call main.sink(%0)
    br_if $L i32.const 1
  }
  return
}
func main.sink(x i32) { return }
`
	m, err := ir.Parse("loop_seq.ir", src)
	if err != nil {
		t.Fatal(err)
	}
	// Single temp reused each iteration — still one slot.
	loc, n := planLocals(t, m.Funcs[0])
	if n != 1 {
		t.Fatalf("want 1 slot for %%0, got %d", n)
	}
	_ = loc
}

func TestCoalesceSwitchCases(t *testing.T) {
	src := `low
func main.f(tag i32) {
  block $sw {
    switch tag {
      case 0: {
        %0 = i32.const 10
        call main.sink(%0)
      }
      case 1: {
        %1 = i32.const 20
        call main.sink(%1)
      }
      default: {
        %2 = i32.const 30
        call main.sink(%2)
      }
    }
  }
  return
}
func main.sink(x i32) { return }
`
	m, err := ir.Parse("sw.ir", src)
	if err != nil {
		t.Fatal(err)
	}
	if err := ir.Verify(m); err != nil {
		t.Fatal(err)
	}
	loc, n := planLocals(t, m.Funcs[0])
	if n != 1 {
		t.Fatalf("want 1 coalesced temp slot across switch arms, got %d", n)
	}
	sameSlot(t, loc, "%0", "%1")
	sameSlot(t, loc, "%1", "%2")
}

func TestCoalesceTryHandler(t *testing.T) {
	src := `low
func main.f() {
  try {
    %0 = i32.const 1
    call main.sink(%0)
  } catch $go.panic payload exn {
    %1 = i32.const 2
    call main.sink(%1)
  }
  return
}
func main.sink(x i32) { return }
`
	m, err := ir.Parse("try.ir", src)
	if err != nil {
		t.Fatal(err)
	}
	if err := ir.Verify(m); err != nil {
		t.Fatal(err)
	}
	loc, n := planLocals(t, m.Funcs[0])
	// Body and handler temps may not overlap live ranges but exception edge
	// makes conservative merge unsafe if both could be live across throw;
	// disjoint temps in try vs handler typically coalesce to one slot.
	if n != 1 {
		t.Fatalf("want 1 i32 temp slot for try/handler, got %d", n)
	}
	sameSlot(t, loc, "%0", "%1")
}

func TestCoalesceNonNullRefDisjoint(t *testing.T) {
	src := `low
type $go.object struct {}
func main.f() {
  if i32.const 1 {
    %0 = struct.new_default $go.object
    call main.use(%0)
  } else {
    %1 = struct.new_default $go.object
    call main.use(%1)
  }
  return
}
func main.use(p ref $go.object) { return }
`
	m, err := ir.Parse("ref.ir", src)
	if err != nil {
		t.Fatal(err)
	}
	if err := ir.Verify(m); err != nil {
		t.Fatal(err)
	}
	loc, n := planLocals(t, m.Funcs[0])
	if n != 1 {
		t.Fatalf("want 1 non-null ref slot, got %d", n)
	}
	sameSlot(t, loc, "%0", "%1")
}

func TestCoalesceNonNullRefOverlapping(t *testing.T) {
	src := `low
type $go.object struct {}
func main.f() {
  %0 = struct.new_default $go.object
  %1 = struct.new_default $go.object
  call main.use(%0)
  call main.use(%1)
  return
}
func main.use(p ref $go.object) { return }
`
	m, err := ir.Parse("ref2.ir", src)
	if err != nil {
		t.Fatal(err)
	}
	if err := ir.Verify(m); err != nil {
		t.Fatal(err)
	}
	loc, n := planLocals(t, m.Funcs[0])
	if n != 2 {
		t.Fatalf("want 2 non-null ref slots (simultaneously live), got %d", n)
	}
	diffSlot(t, loc, "%0", "%1")
}