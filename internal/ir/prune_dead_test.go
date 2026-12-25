package ir

import (
	"strings"
	"testing"
)

func TestScrubDeadGlobalStores_removesWriteOnlyInit(t *testing.T) {
	src := `low
type $go.array.i64 array mut i64

global mut dead.table refnull $go.array.i64
global mut live.flag i32

func export "run" main.run() {
  call pkg.init.0()
  call main.main()
  return
}

func main.main() {
  var x i32
  x = global.get live.flag
  return
}

func pkg.init.0() {
  var t refnull $go.array.i64
  %data = array.new_data $go.array.i64 $lit0
  t = %data
  global.set dead.table t
  global.set live.flag 1
  return
}

data $lit0 "\x01\x00\x00\x00\x00\x00\x00\x00"
`
	m, err := Parse("test.ir", src)
	if err != nil {
		t.Fatal(err)
	}
	ScrubDeadGlobalStores(m)
	PruneUnusedData(m)

	if m.LookupGlobal("dead.table") != nil {
		t.Fatal("dead.table should have been scrubbed")
	}
	if m.LookupGlobal("live.flag") == nil {
		t.Fatal("live.flag should remain")
	}
	text := Format(m)
	if strings.Contains(text, "global.set dead.table") {
		t.Fatalf("init still sets dead.table:\n%s", text)
	}
	if !strings.Contains(text, "global.set live.flag") {
		t.Fatalf("live.flag store missing:\n%s", text)
	}
}

func TestPruneNoopCalls_dropsPoolCleanup(t *testing.T) {
	src := `low
func export "run" main.run() {
  call sync.init.0()
  return
}

func sync.init.0() {
  call runtime.RegisterPoolCleanup(ref.func sync.poolCleanup)
  return
}

func sync.poolCleanup() {
  return
}

func runtime.RegisterPoolCleanup(cleanup refnull any) {
  return
}
`
	m, err := Parse("test.ir", src)
	if err != nil {
		t.Fatal(err)
	}
	PruneNoopCalls(m)
	PruneUnreachable(m)
	if m.LookupFunc("sync.poolCleanup") != nil {
		t.Fatal("poolCleanup should be unreachable after noop prune + DCE")
	}
}

func TestScrubDeadGlobalStores_removesDeadMapLiteral(t *testing.T) {
	// Dead map global: makemap + mapAssign of hashable string keys must scrub.
	hmap := &Ref{Null: true, Named: "$go.hmap"}
	iface := &Ref{Null: true, Named: "$go.iface"}
	itabT := &Ref{Named: "$go.itab"}
	mlit := &Var{Name: "mlit", Typ: hmap}
	itab := &Var{Name: "itab", Typ: itabT}
	k := &Var{Name: "k", Typ: iface}
	v := &Var{Name: "v", Typ: iface}
	m := &Module{
		Types: []*TypeDef{
			{Name: "$go.hmap", Kind: TypeStruct},
			{Name: "$go.iface", Kind: TypeStruct},
			{Name: "$go.itab", Kind: TypeStruct},
		},
		Globals: []*Global{
			{Name: "dead.m", Mut: true, Typ: hmap},
			{Name: "live.flag", Mut: true, Typ: TypeI32},
			{Name: "$go.itab.any.@.string", Typ: itabT},
		},
		Funcs: []*Func{
			{Name: "main.run", Export: "run", Body: &Seq{Stmts: []Stmt{
				&ExprStmt{X: &Instr{Op: OpCall, Func: "pkg.init.0"}},
				&ExprStmt{X: &Instr{Op: OpCall, Func: "main.main"}},
				&Return{},
			}}},
			{Name: "main.main", Body: &Seq{Stmts: []Stmt{
				&Assign{Lhs: []Dest{{Name: "x"}}, Rhs: &Instr{Op: OpGlobalGet, Global: "live.flag"}},
				&Return{},
			}}},
			{Name: "pkg.init.0", Locals: []*Var{mlit, itab, k, v}, Body: &Seq{Stmts: []Stmt{
				&VarDef{Var: mlit}, &VarDef{Var: itab}, &VarDef{Var: k}, &VarDef{Var: v},
				&Assign{Lhs: []Dest{{Var: mlit, Name: "mlit"}}, Rhs: &Instr{
					Op: OpCall, Func: "runtime.makemap", Args: []Expr{&Const{Op: OpI32Const, I64: 1}},
				}},
				&Assign{Lhs: []Dest{{Var: itab, Name: "itab"}}, Rhs: &Instr{
					Op: OpRefCast, Type: itabT, Args: []Expr{
						&Instr{Op: OpGlobalGet, Global: "$go.itab.any.@.string"},
					},
				}},
				&Assign{Lhs: []Dest{{Var: k, Name: "k"}}, Rhs: &Instr{
					Op: OpStructNew, Type: &Ref{Named: "$go.iface"}, Args: []Expr{
						&Name{Raw: "itab", Var: itab},
						&Instr{Op: OpRefNull, Type: &Ref{Null: true, Heap: HeapAny}},
					},
				}},
				&Assign{Lhs: []Dest{{Var: v, Name: "v"}}, Rhs: &Instr{
					Op: OpStructNew, Type: &Ref{Named: "$go.iface"}, Args: []Expr{
						&Name{Raw: "itab", Var: itab},
						&Instr{Op: OpRefNull, Type: &Ref{Null: true, Heap: HeapAny}},
					},
				}},
				&ExprStmt{X: &Instr{Op: OpCall, Func: "runtime.mapAssign", Args: []Expr{
					&Name{Raw: "mlit", Var: mlit},
					&Name{Raw: "k", Var: k},
					&Name{Raw: "v", Var: v},
				}}},
				&ExprStmt{X: &Instr{Op: OpGlobalSet, Global: "dead.m", Args: []Expr{&Name{Raw: "mlit", Var: mlit}}}},
				&ExprStmt{X: &Instr{Op: OpGlobalSet, Global: "live.flag", Args: []Expr{&Const{Op: OpI32Const, I64: 1}}}},
				&Return{},
			}}},
			{Name: "runtime.makemap", Body: &Seq{Stmts: []Stmt{&Return{}}}},
			{Name: "runtime.mapAssign", Body: &Seq{Stmts: []Stmt{&Return{}}}},
		},
	}
	PruneDeadInits(m)
	text := Format(m)
	if m.LookupGlobal("dead.m") != nil {
		t.Fatal("dead.m global should be scrubbed")
	}
	if strings.Contains(text, "call runtime.makemap") {
		t.Fatalf("dead map construction should be scrubbed:\n%s", text)
	}
	if strings.Contains(text, "call runtime.mapAssign") {
		t.Fatalf("dead mapAssign should be scrubbed:\n%s", text)
	}
	if !strings.Contains(text, "global.set live.flag") {
		t.Fatalf("live.flag store missing:\n%s", text)
	}
}

func TestScrubDeadGlobalStores_keepsSideEffectingInit(t *testing.T) {
	src := `low
global mut dead.x i32
global mut live.flag i32

func export "run" main.run() {
  call pkg.init.0()
  call main.main()
  return
}

func main.main() {
  var x i32
  x = global.get live.flag
  return
}

func pkg.init.0() {
  var t i32
  t = call pkg.bump()
  global.set dead.x t
  global.set live.flag 1
  return
}

func pkg.bump() i32 {
  return 1
}
`
	m, err := Parse("test.ir", src)
	if err != nil {
		t.Fatal(err)
	}
	ScrubDeadGlobalStores(m)
	text := Format(m)
	if !strings.Contains(text, "call pkg.bump") {
		t.Fatalf("side-effecting init RHS must be preserved:\n%s", text)
	}
}

func TestScrubDeadGlobalStores_keepsExternallyReadGlobal(t *testing.T) {
	src := `low
type $go.array.i64 array mut i64

global mut live.table refnull $go.array.i64

func export "run" main.run() {
  call pkg.init.0()
  call main.main()
  return
}

func main.main() {
  var t refnull $go.array.i64
  t = global.get live.table
  return
}

func pkg.init.0() {
  var t refnull $go.array.i64
  %data = array.new_data $go.array.i64 $lit0
  t = %data
  global.set live.table t
  return
}

data $lit0 "\x01\x00\x00\x00\x00\x00\x00\x00"
`
	m, err := Parse("test.ir", src)
	if err != nil {
		t.Fatal(err)
	}
	PruneDeadInits(m)
	if m.LookupGlobal("live.table") == nil {
		t.Fatal("live.table must remain")
	}
	text := Format(m)
	if !strings.Contains(text, "global.set live.table") {
		t.Fatalf("live table init missing:\n%s", text)
	}
	if !strings.Contains(text, "array.new_data") {
		t.Fatalf("live table data missing:\n%s", text)
	}
}

func TestScrubDeadGlobalStores_keepsUnhashableMapAssign(t *testing.T) {
	// mapAssign with a key iface whose itab is a slice type must stay so the
	// unhashable-key panic is preserved.
	hmap := &Ref{Null: true, Named: "$go.hmap"}
	iface := &Ref{Null: true, Named: "$go.iface"}
	itabT := &Ref{Named: "$go.itab"}
	mlit := &Var{Name: "mlit", Typ: hmap}
	itab := &Var{Name: "itab", Typ: itabT}
	k := &Var{Name: "k", Typ: iface}
	v := &Var{Name: "v", Typ: iface}
	m := &Module{
		Types: []*TypeDef{
			{Name: "$go.hmap", Kind: TypeStruct},
			{Name: "$go.iface", Kind: TypeStruct},
			{Name: "$go.itab", Kind: TypeStruct},
		},
		Globals: []*Global{
			{Name: "dead.m", Mut: true, Typ: hmap},
			{Name: "live.flag", Mut: true, Typ: TypeI32},
			{Name: "$go.itab.any.@.[]int", Typ: itabT},
		},
		Funcs: []*Func{
			{Name: "main.run", Export: "run", Body: &Seq{Stmts: []Stmt{
				&ExprStmt{X: &Instr{Op: OpCall, Func: "pkg.init.0"}},
				&ExprStmt{X: &Instr{Op: OpCall, Func: "main.main"}},
				&Return{},
			}}},
			{Name: "main.main", Body: &Seq{Stmts: []Stmt{
				&Assign{Lhs: []Dest{{Name: "x"}}, Rhs: &Instr{Op: OpGlobalGet, Global: "live.flag"}},
				&Return{},
			}}},
			{Name: "pkg.init.0", Locals: []*Var{mlit, itab, k, v}, Body: &Seq{Stmts: []Stmt{
				&VarDef{Var: mlit}, &VarDef{Var: itab}, &VarDef{Var: k}, &VarDef{Var: v},
				&Assign{Lhs: []Dest{{Var: mlit, Name: "mlit"}}, Rhs: &Instr{
					Op: OpCall, Func: "runtime.makemap", Args: []Expr{&Const{Op: OpI32Const, I64: 0}},
				}},
				&Assign{Lhs: []Dest{{Var: itab, Name: "itab"}}, Rhs: &Instr{
					Op: OpRefCast, Type: itabT, Args: []Expr{
						&Instr{Op: OpGlobalGet, Global: "$go.itab.any.@.[]int"},
					},
				}},
				&Assign{Lhs: []Dest{{Var: k, Name: "k"}}, Rhs: &Instr{
					Op: OpStructNew, Type: &Ref{Named: "$go.iface"}, Args: []Expr{
						&Name{Raw: "itab", Var: itab},
						&Instr{Op: OpRefNull, Type: &Ref{Null: true, Heap: HeapAny}},
					},
				}},
				&Assign{Lhs: []Dest{{Var: v, Name: "v"}}, Rhs: &Instr{
					Op: OpStructNew, Type: &Ref{Named: "$go.iface"}, Args: []Expr{
						&Name{Raw: "itab", Var: itab},
						&Instr{Op: OpRefNull, Type: &Ref{Null: true, Heap: HeapAny}},
					},
				}},
				&ExprStmt{X: &Instr{Op: OpCall, Func: "runtime.mapAssign", Args: []Expr{
					&Name{Raw: "mlit", Var: mlit},
					&Name{Raw: "k", Var: k},
					&Name{Raw: "v", Var: v},
				}}},
				&ExprStmt{X: &Instr{Op: OpGlobalSet, Global: "dead.m", Args: []Expr{&Name{Raw: "mlit", Var: mlit}}}},
				&ExprStmt{X: &Instr{Op: OpGlobalSet, Global: "live.flag", Args: []Expr{&Const{Op: OpI32Const, I64: 1}}}},
				&Return{},
			}}},
			{Name: "runtime.makemap", Body: &Seq{Stmts: []Stmt{&Return{}}}},
			{Name: "runtime.mapAssign", Body: &Seq{Stmts: []Stmt{&Return{}}}},
		},
	}
	ScrubDeadGlobalStores(m)
	text := Format(m)
	if !strings.Contains(text, "call runtime.mapAssign") {
		t.Fatalf("unhashable mapAssign must be preserved:\n%s", text)
	}
}

func TestScrubDeadGlobalStores_keepsCrossInitRead(t *testing.T) {
	// pkgb.init reads pkga.m; discovery must see that before scrubbing pkga.
	src := `low
type $go.array.i64 array mut i64

global mut pkga.m refnull $go.array.i64
global mut live.flag i32

func export "run" main.run() {
  call pkga.init.0()
  call pkgb.init.0()
  call main.main()
  return
}

func main.main() {
  var x i32
  x = global.get live.flag
  return
}

func pkga.init.0() {
  var t refnull $go.array.i64
  %data = array.new_data $go.array.i64 $lit0
  t = %data
  global.set pkga.m t
  return
}

func pkgb.init.0() {
  var t refnull $go.array.i64
  t = global.get pkga.m
  global.set live.flag i32.eqz ref.is_null t
  return
}

data $lit0 "\x01\x00\x00\x00\x00\x00\x00\x00"
`
	m, err := Parse("test.ir", src)
	if err != nil {
		t.Fatal(err)
	}
	PruneDeadInits(m)
	if m.LookupGlobal("pkga.m") == nil {
		t.Fatal("pkga.m must remain — read by pkgb.init")
	}
	text := Format(m)
	if !strings.Contains(text, "global.set pkga.m") {
		t.Fatalf("pkga.m init missing:\n%s", text)
	}
}

func TestScrubDeadGlobalStores_keepsAliasedStructSet(t *testing.T) {
	// p, p.i = new(T), 4  lowers with an unread temp holding the old p that
	// aliases live x — must not drop struct.set into that temp (issue23017).
	tT := &Ref{Null: true, Named: "$go.T"}
	x := &Var{Name: "x", Typ: tT}
	p := &Var{Name: "p", Typ: tT}
	tmp := &Var{Name: "%0", Typ: tT}
	mod := &Module{
		Types: []*TypeDef{
			{Name: "$go.T", Kind: TypeStruct, Fields: []Field{{Name: "i", Type: TypeI32, Mut: true}}},
		},
		Funcs: []*Func{
			{Name: "main.run", Export: "run", Body: &Seq{Stmts: []Stmt{
				&ExprStmt{X: &Instr{Op: OpCall, Func: "pkg.init.0"}},
				&Return{},
			}}},
			{Name: "pkg.init.0", Locals: []*Var{x, p, tmp}, Body: &Seq{Stmts: []Stmt{
				&VarDef{Var: x}, &VarDef{Var: p}, &VarDef{Var: tmp},
				&Assign{Lhs: []Dest{{Var: x, Name: "x"}}, Rhs: &Instr{
					Op: OpStructNew, Type: tT, Args: []Expr{&Const{Op: OpI32Const, I64: 0}},
				}},
				&Assign{Lhs: []Dest{{Var: p, Name: "p"}}, Rhs: &Name{Raw: "x", Var: x}},
				&Assign{Lhs: []Dest{{Var: tmp, Name: "%0"}}, Rhs: &Name{Raw: "p", Var: p}},
				&ExprStmt{X: &Instr{Op: OpStructSet, Field: "i", Args: []Expr{
					&Name{Raw: "%0", Var: tmp},
					&Const{Op: OpI32Const, I64: 4},
				}}},
				&ExprStmt{X: &Instr{Op: OpCall, Func: "pkg.check", Args: []Expr{
					&Const{Op: OpI32Const, I64: 4},
					&Instr{Op: OpStructGet, Field: "i", Args: []Expr{&Name{Raw: "x", Var: x}}},
				}}},
				&Return{},
			}}},
			{Name: "pkg.check", Body: &Seq{Stmts: []Stmt{&Return{}}}},
		},
	}
	PruneDeadInits(mod)
	text := Format(mod)
	if !strings.Contains(text, "struct.set") {
		t.Fatalf("aliased struct.set must be kept:\n%s", text)
	}
}

func TestScrubDeadGlobalStores_keepsNestedStructSetForLiveGlobal(t *testing.T) {
	// RuntimeOps nests Seq stmts; nested scrub must not drop struct.set into a
	// local that the parent later stores into a live global (nil map fields).
	holderT := &Ref{Null: true, Named: "$go.holder"}
	hmap := &Ref{Null: true, Named: "$go.hmap"}
	h := &Var{Name: "h", Typ: holderT}
	m := &Var{Name: "m", Typ: hmap}
	mod := &Module{
		Types: []*TypeDef{
			{Name: "$go.holder", Kind: TypeStruct, Fields: []Field{{Name: "m", Type: hmap, Mut: true}}},
			{Name: "$go.hmap", Kind: TypeStruct},
		},
		Globals: []*Global{
			{Name: "live.h", Mut: true, Typ: holderT},
		},
		Funcs: []*Func{
			{Name: "main.run", Export: "run", Body: &Seq{Stmts: []Stmt{
				&ExprStmt{X: &Instr{Op: OpCall, Func: "pkg.init.0"}},
				&ExprStmt{X: &Instr{Op: OpCall, Func: "main.main"}},
				&Return{},
			}}},
			{Name: "main.main", Body: &Seq{Stmts: []Stmt{
				&Assign{Lhs: []Dest{{Name: "x"}}, Rhs: &Instr{Op: OpGlobalGet, Global: "live.h"}},
				&Return{},
			}}},
			{Name: "pkg.init.0", Locals: []*Var{h, m}, Body: &Seq{Stmts: []Stmt{
				&VarDef{Var: h}, &VarDef{Var: m},
				&Assign{Lhs: []Dest{{Var: h, Name: "h"}}, Rhs: &Instr{
					Op: OpStructNewDefault, Type: holderT,
				}},
				&Assign{Lhs: []Dest{{Var: m, Name: "m"}}, Rhs: &Instr{
					Op: OpCall, Func: "runtime.makemap", Args: []Expr{&Const{Op: OpI32Const, I64: 0}},
				}},
				// Nested Seq as emitted by RuntimeOps preambles.
				&Seq{Stmts: []Stmt{
					&ExprStmt{X: &Instr{Op: OpStructSet, Field: "m", Args: []Expr{
						&Name{Raw: "h", Var: h},
						&Name{Raw: "m", Var: m},
					}}},
				}},
				&ExprStmt{X: &Instr{Op: OpGlobalSet, Global: "live.h", Args: []Expr{&Name{Raw: "h", Var: h}}}},
				&Return{},
			}}},
			{Name: "runtime.makemap", Body: &Seq{Stmts: []Stmt{&Return{}}}},
		},
	}
	PruneDeadInits(mod)
	text := Format(mod)
	if !strings.Contains(text, "struct.set") {
		t.Fatalf("nested struct.set into live composite must be kept:\n%s", text)
	}
	if !strings.Contains(text, "call runtime.makemap") {
		t.Fatalf("makemap feeding live holder field must be kept:\n%s", text)
	}
	if !strings.Contains(text, "global.set live.h") {
		t.Fatalf("live.h store missing:\n%s", text)
	}
}

func TestScrubDeadGlobalStores_keepsMutationAfterEscapeToLiveGlobal(t *testing.T) {
	// liveStruct = s; s.X = 42 — must keep the field write (audit repro A).
	sT := &Ref{Null: true, Named: "$go.S"}
	s := &Var{Name: "s", Typ: sT}
	mod := &Module{
		Types: []*TypeDef{
			{Name: "$go.S", Kind: TypeStruct, Fields: []Field{
				{Name: "X", Type: TypeI32, Mut: true},
				{Name: "Y", Type: TypeI32, Mut: true},
			}},
		},
		Globals: []*Global{
			{Name: "liveStruct", Mut: true, Typ: sT},
		},
		Funcs: []*Func{
			{Name: "main.run", Export: "run", Body: &Seq{Stmts: []Stmt{
				&ExprStmt{X: &Instr{Op: OpCall, Func: "pkg.init.0"}},
				&ExprStmt{X: &Instr{Op: OpCall, Func: "main.main"}},
				&Return{},
			}}},
			{Name: "main.main", Body: &Seq{Stmts: []Stmt{
				&Assign{Lhs: []Dest{{Name: "x"}}, Rhs: &Instr{Op: OpGlobalGet, Global: "liveStruct"}},
				&Return{},
			}}},
			{Name: "pkg.init.0", Locals: []*Var{s}, Body: &Seq{Stmts: []Stmt{
				&VarDef{Var: s},
				&Assign{Lhs: []Dest{{Var: s, Name: "s"}}, Rhs: &Instr{
					Op: OpStructNew, Type: sT, Args: []Expr{
						&Const{Op: OpI32Const, I64: 1},
						&Const{Op: OpI32Const, I64: 2},
					},
				}},
				&ExprStmt{X: &Instr{Op: OpGlobalSet, Global: "liveStruct", Args: []Expr{&Name{Raw: "s", Var: s}}}},
				&ExprStmt{X: &Instr{Op: OpStructSet, Field: "X", Args: []Expr{
					&Name{Raw: "s", Var: s},
					&Const{Op: OpI32Const, I64: 42},
				}}},
				&Return{},
			}}},
		},
	}
	PruneDeadInits(mod)
	text := Format(mod)
	if !strings.Contains(text, "struct.set") || !strings.Contains(text, "42") {
		t.Fatalf("mutation after escape to liveStruct must be kept:\n%s", text)
	}
	if !strings.Contains(text, "global.set liveStruct") {
		t.Fatalf("liveStruct store missing:\n%s", text)
	}
}

func TestScrubDeadGlobalStores_keepsMapAssignAfterEscapeToLiveGlobal(t *testing.T) {
	// liveMap = m; m["y"] = 2 — must keep mapAssign (audit repro B).
	hmap := &Ref{Null: true, Named: "$go.hmap"}
	iface := &Ref{Null: true, Named: "$go.iface"}
	itabT := &Ref{Named: "$go.itab"}
	m := &Var{Name: "m", Typ: hmap}
	k := &Var{Name: "k", Typ: iface}
	v := &Var{Name: "v", Typ: iface}
	mod := &Module{
		Types: []*TypeDef{
			{Name: "$go.hmap", Kind: TypeStruct},
			{Name: "$go.iface", Kind: TypeStruct},
			{Name: "$go.itab", Kind: TypeStruct},
		},
		Globals: []*Global{
			{Name: "liveMap", Mut: true, Typ: hmap},
			{Name: "$go.itab.any.@.string", Typ: itabT},
		},
		Funcs: []*Func{
			{Name: "main.run", Export: "run", Body: &Seq{Stmts: []Stmt{
				&ExprStmt{X: &Instr{Op: OpCall, Func: "pkg.init.0"}},
				&ExprStmt{X: &Instr{Op: OpCall, Func: "main.main"}},
				&Return{},
			}}},
			{Name: "main.main", Body: &Seq{Stmts: []Stmt{
				&Assign{Lhs: []Dest{{Name: "x"}}, Rhs: &Instr{Op: OpGlobalGet, Global: "liveMap"}},
				&Return{},
			}}},
			{Name: "pkg.init.0", Locals: []*Var{m, k, v}, Body: &Seq{Stmts: []Stmt{
				&VarDef{Var: m}, &VarDef{Var: k}, &VarDef{Var: v},
				&Assign{Lhs: []Dest{{Var: m, Name: "m"}}, Rhs: &Instr{
					Op: OpCall, Func: "runtime.makemap", Args: []Expr{&Const{Op: OpI32Const, I64: 0}},
				}},
				&ExprStmt{X: &Instr{Op: OpGlobalSet, Global: "liveMap", Args: []Expr{&Name{Raw: "m", Var: m}}}},
				&Assign{Lhs: []Dest{{Var: k, Name: "k"}}, Rhs: &Instr{
					Op: OpStructNew, Type: &Ref{Named: "$go.iface"}, Args: []Expr{
						&Instr{Op: OpRefCast, Type: itabT, Args: []Expr{
							&Instr{Op: OpGlobalGet, Global: "$go.itab.any.@.string"},
						}},
						&Instr{Op: OpRefNull, Type: &Ref{Null: true, Heap: HeapAny}},
					},
				}},
				&Assign{Lhs: []Dest{{Var: v, Name: "v"}}, Rhs: &Instr{
					Op: OpStructNew, Type: &Ref{Named: "$go.iface"}, Args: []Expr{
						&Instr{Op: OpRefCast, Type: itabT, Args: []Expr{
							&Instr{Op: OpGlobalGet, Global: "$go.itab.any.@.string"},
						}},
						&Instr{Op: OpRefNull, Type: &Ref{Null: true, Heap: HeapAny}},
					},
				}},
				&ExprStmt{X: &Instr{Op: OpCall, Func: "runtime.mapAssign", Args: []Expr{
					&Name{Raw: "m", Var: m},
					&Name{Raw: "k", Var: k},
					&Name{Raw: "v", Var: v},
				}}},
				&Return{},
			}}},
			{Name: "runtime.makemap", Body: &Seq{Stmts: []Stmt{&Return{}}}},
			{Name: "runtime.mapAssign", Body: &Seq{Stmts: []Stmt{&Return{}}}},
		},
	}
	PruneDeadInits(mod)
	text := Format(mod)
	if !strings.Contains(text, "call runtime.mapAssign") {
		t.Fatalf("mapAssign after escape to liveMap must be kept:\n%s", text)
	}
	if !strings.Contains(text, "global.set liveMap") {
		t.Fatalf("liveMap store missing:\n%s", text)
	}
}

func TestScrubDeadGlobalStores_keepsSideEffectingDeadGlobalSet(t *testing.T) {
	// dead = sideEffect() must preserve the call even though dead is unread.
	src := `low
global mut dead.x i32
global mut live.flag i32

func export "run" main.run() {
  call pkg.init.0()
  call main.main()
  return
}

func main.main() {
  var x i32
  x = global.get live.flag
  return
}

func pkg.init.0() {
  global.set dead.x call pkg.bump()
  global.set live.flag 1
  return
}

func pkg.bump() i32 {
  return 1
}
`
	mod, err := Parse("test.ir", src)
	if err != nil {
		t.Fatal(err)
	}
	ScrubDeadGlobalStores(mod)
	text := Format(mod)
	if !strings.Contains(text, "call pkg.bump") {
		t.Fatalf("side-effecting dead global.set RHS must be preserved:\n%s", text)
	}
}

func TestScrubDeadGlobalStores_nestedReassignNotHashable(t *testing.T) {
	// var k any = "ok"; if flag { k = []int{1} }; dead[k] = 2
	// Reassignment inside If must clear hashable so mapAssign (and its panic)
	// is preserved — top-level-only assignment scan missed this.
	hmap := &Ref{Null: true, Named: "$go.hmap"}
	iface := &Ref{Null: true, Named: "$go.iface"}
	itabT := &Ref{Named: "$go.itab"}
	mlit := &Var{Name: "mlit", Typ: hmap}
	k := &Var{Name: "k", Typ: iface}
	v := &Var{Name: "v", Typ: iface}
	flag := &Var{Name: "flag", Typ: TypeI32}
	mod := &Module{
		Types: []*TypeDef{
			{Name: "$go.hmap", Kind: TypeStruct},
			{Name: "$go.iface", Kind: TypeStruct},
			{Name: "$go.itab", Kind: TypeStruct},
		},
		Globals: []*Global{
			{Name: "dead.m", Mut: true, Typ: hmap},
			{Name: "live.flag", Mut: true, Typ: TypeI32},
			{Name: "$go.itab.any.@.string", Typ: itabT},
			{Name: "$go.itab.any.@.[]int", Typ: itabT},
		},
		Funcs: []*Func{
			{Name: "main.run", Export: "run", Body: &Seq{Stmts: []Stmt{
				&ExprStmt{X: &Instr{Op: OpCall, Func: "pkg.init.0"}},
				&ExprStmt{X: &Instr{Op: OpCall, Func: "main.main"}},
				&Return{},
			}}},
			{Name: "main.main", Body: &Seq{Stmts: []Stmt{
				&Assign{Lhs: []Dest{{Name: "x"}}, Rhs: &Instr{Op: OpGlobalGet, Global: "live.flag"}},
				&Return{},
			}}},
			{Name: "pkg.init.0", Locals: []*Var{mlit, k, v, flag}, Body: &Seq{Stmts: []Stmt{
				&VarDef{Var: mlit}, &VarDef{Var: k}, &VarDef{Var: v}, &VarDef{Var: flag},
				&Assign{Lhs: []Dest{{Var: flag, Name: "flag"}}, Rhs: &Const{Op: OpI32Const, I64: 1}},
				&Assign{Lhs: []Dest{{Var: mlit, Name: "mlit"}}, Rhs: &Instr{
					Op: OpCall, Func: "runtime.makemap", Args: []Expr{&Const{Op: OpI32Const, I64: 1}},
				}},
				&Assign{Lhs: []Dest{{Var: k, Name: "k"}}, Rhs: &Instr{
					Op: OpStructNew, Type: &Ref{Named: "$go.iface"}, Args: []Expr{
						&Instr{Op: OpGlobalGet, Global: "$go.itab.any.@.string"},
						&Instr{Op: OpRefNull, Type: &Ref{Null: true, Heap: HeapAny}},
					},
				}},
				&If{
					Cond: &Name{Raw: "flag", Var: flag},
					Then: &Seq{Stmts: []Stmt{
						&Assign{Lhs: []Dest{{Var: k, Name: "k"}}, Rhs: &Instr{
							Op: OpStructNew, Type: &Ref{Named: "$go.iface"}, Args: []Expr{
								&Instr{Op: OpGlobalGet, Global: "$go.itab.any.@.[]int"},
								&Instr{Op: OpRefNull, Type: &Ref{Null: true, Heap: HeapAny}},
							},
						}},
					}},
				},
				&Assign{Lhs: []Dest{{Var: v, Name: "v"}}, Rhs: &Instr{
					Op: OpStructNew, Type: &Ref{Named: "$go.iface"}, Args: []Expr{
						&Instr{Op: OpGlobalGet, Global: "$go.itab.any.@.string"},
						&Instr{Op: OpRefNull, Type: &Ref{Null: true, Heap: HeapAny}},
					},
				}},
				&ExprStmt{X: &Instr{Op: OpCall, Func: "runtime.mapAssign", Args: []Expr{
					&Name{Raw: "mlit", Var: mlit},
					&Name{Raw: "k", Var: k},
					&Name{Raw: "v", Var: v},
				}}},
				&ExprStmt{X: &Instr{Op: OpGlobalSet, Global: "dead.m", Args: []Expr{&Name{Raw: "mlit", Var: mlit}}}},
				&ExprStmt{X: &Instr{Op: OpGlobalSet, Global: "live.flag", Args: []Expr{&Const{Op: OpI32Const, I64: 1}}}},
				&Return{},
			}}},
			{Name: "runtime.makemap", Body: &Seq{Stmts: []Stmt{&Return{}}}},
			{Name: "runtime.mapAssign", Body: &Seq{Stmts: []Stmt{&Return{}}}},
		},
	}
	PruneDeadInits(mod)
	text := Format(mod)
	if !strings.Contains(text, "call runtime.mapAssign") {
		t.Fatalf("mapAssign after nested if-reassignment of key must be kept:\n%s", text)
	}
}

func TestScrubDeadGlobalStores_reassignedLocalNotHashable(t *testing.T) {
	// A local first proven hashable then reassigned must not keep the bit
	// (would drop a panicking unhashable mapAssign).
	hmap := &Ref{Null: true, Named: "$go.hmap"}
	iface := &Ref{Null: true, Named: "$go.iface"}
	itabT := &Ref{Named: "$go.itab"}
	mlit := &Var{Name: "mlit", Typ: hmap}
	k := &Var{Name: "k", Typ: iface}
	v := &Var{Name: "v", Typ: iface}
	mod := &Module{
		Types: []*TypeDef{
			{Name: "$go.hmap", Kind: TypeStruct},
			{Name: "$go.iface", Kind: TypeStruct},
			{Name: "$go.itab", Kind: TypeStruct},
		},
		Globals: []*Global{
			{Name: "dead.m", Mut: true, Typ: hmap},
			{Name: "live.flag", Mut: true, Typ: TypeI32},
			{Name: "$go.itab.any.@.string", Typ: itabT},
			{Name: "$go.itab.any.@.[]int", Typ: itabT},
		},
		Funcs: []*Func{
			{Name: "main.run", Export: "run", Body: &Seq{Stmts: []Stmt{
				&ExprStmt{X: &Instr{Op: OpCall, Func: "pkg.init.0"}},
				&ExprStmt{X: &Instr{Op: OpCall, Func: "main.main"}},
				&Return{},
			}}},
			{Name: "main.main", Body: &Seq{Stmts: []Stmt{
				&Assign{Lhs: []Dest{{Name: "x"}}, Rhs: &Instr{Op: OpGlobalGet, Global: "live.flag"}},
				&Return{},
			}}},
			{Name: "pkg.init.0", Locals: []*Var{mlit, k, v}, Body: &Seq{Stmts: []Stmt{
				&VarDef{Var: mlit}, &VarDef{Var: k}, &VarDef{Var: v},
				&Assign{Lhs: []Dest{{Var: mlit, Name: "mlit"}}, Rhs: &Instr{
					Op: OpCall, Func: "runtime.makemap", Args: []Expr{&Const{Op: OpI32Const, I64: 1}},
				}},
				// First: hashable string iface into k.
				&Assign{Lhs: []Dest{{Var: k, Name: "k"}}, Rhs: &Instr{
					Op: OpStructNew, Type: &Ref{Named: "$go.iface"}, Args: []Expr{
						&Instr{Op: OpGlobalGet, Global: "$go.itab.any.@.string"},
						&Instr{Op: OpRefNull, Type: &Ref{Null: true, Heap: HeapAny}},
					},
				}},
				// Reassign k to unhashable []int iface.
				&Assign{Lhs: []Dest{{Var: k, Name: "k"}}, Rhs: &Instr{
					Op: OpStructNew, Type: &Ref{Named: "$go.iface"}, Args: []Expr{
						&Instr{Op: OpGlobalGet, Global: "$go.itab.any.@.[]int"},
						&Instr{Op: OpRefNull, Type: &Ref{Null: true, Heap: HeapAny}},
					},
				}},
				&Assign{Lhs: []Dest{{Var: v, Name: "v"}}, Rhs: &Instr{
					Op: OpStructNew, Type: &Ref{Named: "$go.iface"}, Args: []Expr{
						&Instr{Op: OpGlobalGet, Global: "$go.itab.any.@.string"},
						&Instr{Op: OpRefNull, Type: &Ref{Null: true, Heap: HeapAny}},
					},
				}},
				&ExprStmt{X: &Instr{Op: OpCall, Func: "runtime.mapAssign", Args: []Expr{
					&Name{Raw: "mlit", Var: mlit},
					&Name{Raw: "k", Var: k},
					&Name{Raw: "v", Var: v},
				}}},
				&ExprStmt{X: &Instr{Op: OpGlobalSet, Global: "dead.m", Args: []Expr{&Name{Raw: "mlit", Var: mlit}}}},
				&ExprStmt{X: &Instr{Op: OpGlobalSet, Global: "live.flag", Args: []Expr{&Const{Op: OpI32Const, I64: 1}}}},
				&Return{},
			}}},
			{Name: "runtime.makemap", Body: &Seq{Stmts: []Stmt{&Return{}}}},
			{Name: "runtime.mapAssign", Body: &Seq{Stmts: []Stmt{&Return{}}}},
		},
	}
	PruneDeadInits(mod)
	text := Format(mod)
	if !strings.Contains(text, "call runtime.mapAssign") {
		t.Fatalf("mapAssign with reassigned (unhashable) key must be kept:\n%s", text)
	}
}

func TestPruneEmptyInits_keepsDropOfSideEffectCall(t *testing.T) {
	src := `low
func export "run" main.run() {
  call main.init.0()
  call main.main()
  return
}

func main.init.0() {
  drop call main.bump2()
  return
}

func main.bump2() i32 {
  return 1
}

func main.main() {
  return
}
`
	m, err := Parse("test.ir", src)
	if err != nil {
		t.Fatal(err)
	}
	PruneEmptyInits(m)
	text := Format(m)
	if !strings.Contains(text, "call main.init.0()") {
		t.Fatalf("init with _ = sideEffect() must stay in main.run:\n%s", text)
	}
}

func TestPruneEmptyInits_dropsPureDropResidue(t *testing.T) {
	src := `low
func export "run" main.run() {
  call pkg.init.0()
  call main.main()
  return
}

func pkg.init.0() {
  drop 0
  return
}

func main.main() {
  return
}
`
	m, err := Parse("test.ir", src)
	if err != nil {
		t.Fatal(err)
	}
	PruneEmptyInits(m)
	text := Format(m)
	if strings.Contains(text, "call pkg.init.0()") {
		t.Fatalf("init with only drop of a constant should be pruned:\n%s", text)
	}
}
