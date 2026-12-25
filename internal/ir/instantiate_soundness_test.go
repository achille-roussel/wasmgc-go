package ir

import (
	"testing"
	"time"
)

func TestNamesHoldingItabGlobalsConvergesOnMulti(t *testing.T) {
	tv := &Var{Name: "t"}
	body := &Seq{Stmts: []Stmt{
		&Assign{Lhs: []Dest{{Var: tv, Name: "t"}}, Rhs: &Instr{Op: OpGlobalGet, Global: "$go.itab.any.@.time.Time"}},
		&Assign{Lhs: []Dest{{Var: tv, Name: "t"}}, Rhs: &Instr{Op: OpGlobalGet, Global: "$go.itab.any.@.[]uint8"}},
		&Assign{Lhs: []Dest{{Var: tv, Name: "t"}}, Rhs: &Instr{Op: OpGlobalGet, Global: "$go.itab.any.@.time.Time"}},
	}}
	done := make(chan map[string]string, 1)
	go func() { done <- namesHoldingItabGlobals(body) }()
	select {
	case got := <-done:
		if got["t"] != "<multi>" {
			t.Fatalf("multi-itab local = %q, want <multi>", got["t"])
		}
	case <-time.After(2 * time.Second):
		t.Fatal("namesHoldingItabGlobals did not converge")
	}
}

func TestFoldDeadTokenIfaceEqKeepsTypeForIdentity(t *testing.T) {
	eq := &Var{Name: "eq"}
	body := &Seq{Stmts: []Stmt{
		&Assign{Lhs: []Dest{{Var: eq, Name: "eq"}}, Rhs: &Instr{
			Op: OpI32Eq,
			Args: []Expr{
				&Instr{Op: OpCall, Func: "reflect.TypeFor$time.Time"},
				&Instr{Op: OpGlobalGet, Global: "encoding.json.v2.timeTimeType"},
			},
		}},
		&If{
			Cond: &Name{Raw: "eq", Var: eq},
			Then: &Seq{Stmts: []Stmt{&ExprStmt{X: &Instr{Op: OpCall, Func: "keep"}}}},
			Else: &Seq{},
		},
	}}
	f := &Func{Name: "main.main", Body: body}
	m := &Module{
		Funcs: []*Func{
			f,
			{Name: "encoding.json.v2.init.0", Body: &Seq{Stmts: []Stmt{
				&Assign{Rhs: &Instr{Op: OpGlobalSet, Global: "encoding.json.v2.timeTimeType", Args: []Expr{
					&Instr{Op: OpCall, Func: "reflect.TypeFor$time.Time"},
				}}},
			}}},
		},
		Globals: []*Global{{Name: "encoding.json.v2.timeTimeType"}},
	}
	s := &InstantiatedSet{
		Instantiated: map[string]bool{},
		TokenGlobals: map[string]string{"encoding.json.v2.timeTimeType": "time.Time"},
	}
	_ = foldDeadTokenIfaceEq(m, s)
	iff := f.Body.(*Seq).Stmts[1].(*If)
	if _, ok := iff.Cond.(*Const); ok {
		t.Fatal("must not fold TypeFor[T]()==token / TypeFor identity to false")
	}
}

func TestFoldDeadTokenIfaceEqLinearOnNestedRegions(t *testing.T) {
	var nest Region = &Seq{}
	for i := 0; i < 20; i++ {
		nest = &Seq{Stmts: []Stmt{
			&If{Cond: &Const{Op: OpI32Const, I64: 1}, Then: nest, Else: &Seq{}},
		}}
	}
	eq := &Var{Name: "eq"}
	body := &Seq{Stmts: []Stmt{
		nest,
		&Assign{Lhs: []Dest{{Var: eq, Name: "eq"}}, Rhs: &Instr{Op: OpGlobalGet, Global: "tok"}},
		&If{Cond: &Name{Raw: "eq", Var: eq}, Then: &Seq{}, Else: &Seq{}},
	}}
	m := &Module{Funcs: []*Func{{Name: "main.main", Body: body}}}
	s := &InstantiatedSet{
		Instantiated: map[string]bool{},
		TokenGlobals: map[string]string{"tok": "time.Time"},
	}
	done := make(chan struct{})
	go func() {
		foldDeadTokenIfaceEq(m, s)
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("foldDeadTokenIfaceEq hung on nested regions")
	}
}

func TestBufferishIncludesNestedByteSlices(t *testing.T) {
	if !isBufferishUint8Type("[256][]uint8") {
		t.Fatal("[256][]uint8 should be treated as a stdlib byte buffer")
	}
	if !isStdlibBufferSeedFunc("io.clos.37") {
		t.Fatal("io closures that box []byte buffers must not seed Instantiated")
	}
	if skipFoldableSeedFunc("encoding.json.Marshal", map[string]bool{"[]uint8": true}, nil) {
		t.Fatal("must not skip encoding/json when []byte is Instantiated")
	}
	if skipFoldableSeedFunc("time.Now", map[string]bool{"time.Time": true}, nil) {
		t.Fatal("must not skip time when time.Time is Instantiated")
	}
	if !skipFoldableSeedFunc("encoding.json.Marshal", map[string]bool{}, nil) {
		t.Fatal("json internals may be skipped until []byte is Instantiated")
	}
}

func TestTypeForEscapedKeysReturnStructSlice(t *testing.T) {
	ret := &Func{Name: "main.getT", Body: &Seq{Stmts: []Stmt{
		&Return{Results: []Expr{&Instr{Op: OpCall, Func: "reflect.TypeFor$time.Time"}}},
	}}}
	st := &Func{Name: "main.structof", Body: &Seq{Stmts: []Stmt{
		&Assign{Lhs: []Dest{{Name: "sf"}}, Rhs: &Instr{
			Op:   OpStructNew,
			Type: &Ref{Named: "$go.struct.reflect.StructField"},
			Args: []Expr{&Instr{Op: OpCall, Func: "reflect.TypeFor$time.Time"}},
		}},
	}}}
	sl := &Func{Name: "main.slice", Body: &Seq{Stmts: []Stmt{
		&Assign{Lhs: []Dest{{Name: "a"}}, Rhs: &Instr{
			Op:   OpArrayNewFixed,
			Type: &Ref{Named: "$go.array.go.iface"},
			Args: []Expr{&Instr{Op: OpCall, Func: "reflect.TypeFor$time.Time"}},
		}},
	}}}
	cmp := &Func{Name: "main.cmp", Body: &Seq{Stmts: []Stmt{
		&Assign{Lhs: []Dest{{Name: "eq"}}, Rhs: &Instr{
			Op:  OpConv,
			Str: "iface.eq",
			Args: []Expr{
				&Instr{Op: OpCall, Func: "reflect.TypeFor$time.Time"},
				&Instr{Op: OpGlobalGet, Global: "encoding.json.v2.timeTimeType"},
			},
		}},
	}}}
	m := &Module{Funcs: []*Func{ret, st, sl, cmp}}
	got := TypeForEscapedKeys(m, nil, true)
	if !got["time.Time"] {
		t.Fatalf("expected time.Time escaped, got %v", got)
	}

	onlyCmp := &Module{Funcs: []*Func{cmp}}
	if TypeForEscapedKeys(onlyCmp, nil, true)["time.Time"] {
		t.Fatal("TypeFor equality compare must not count as escape")
	}
}

// TestTypeForMultiKeyHoldersTerminate covers locals/globals that may hold
// more than one TypeFor token. The holder maps must union keys monotonically
// (no overwrite oscillation) and escaping a multi-key holder marks every key.
func TestTypeForMultiKeyHoldersTerminate(t *testing.T) {
	pick := &Func{Name: "main.pick", Body: &Seq{Stmts: []Stmt{
		&Assign{Lhs: []Dest{{Name: "t"}}, Rhs: &Instr{Op: OpCall, Func: "reflect.TypeFor$int"}},
		&If{
			Cond: &Const{Op: OpI32Const, I64: 1},
			Then: &Seq{Stmts: []Stmt{
				&Assign{Lhs: []Dest{{Name: "t"}}, Rhs: &Instr{Op: OpCall, Func: "reflect.TypeFor$time.Time"}},
			}},
		},
		&Return{Results: []Expr{&Name{Raw: "t"}}},
	}}}
	done := make(chan map[string]bool, 1)
	go func() {
		done <- TypeForEscapedKeys(&Module{Funcs: []*Func{pick}}, nil, true)
	}()
	select {
	case got := <-done:
		if !got["int"] || !got["time.Time"] {
			t.Fatalf("multi-key local return must escape both keys, got %v", got)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("typeForLocalHolders oscillated on multi-key local")
	}

	store := &Func{Name: "main.store", Body: &Seq{Stmts: []Stmt{
		&ExprStmt{X: &Instr{
			Op:     OpGlobalSet,
			Global: "main.g",
			Args:   []Expr{&Instr{Op: OpCall, Func: "reflect.TypeFor$int"}},
		}},
		&ExprStmt{X: &Instr{
			Op:     OpGlobalSet,
			Global: "main.g",
			Args:   []Expr{&Instr{Op: OpCall, Func: "reflect.TypeFor$time.Time"}},
		}},
	}}}
	use := &Func{Name: "main.use", Body: &Seq{Stmts: []Stmt{
		&Return{Results: []Expr{&Instr{Op: OpGlobalGet, Global: "main.g"}}},
	}}}
	done = make(chan map[string]bool, 1)
	go func() {
		done <- TypeForEscapedKeys(&Module{
			Globals: []*Global{{Name: "main.g"}},
			Funcs:   []*Func{store, use},
		}, nil, true)
	}()
	select {
	case got := <-done:
		if !got["int"] || !got["time.Time"] {
			t.Fatalf("multi-key global escape must mark both keys, got %v", got)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("typeForGlobalHolders oscillated on multi-key global")
	}

	holders := typeForLocalHolders(pick.Body, nil)
	if !holders["t"]["int"] || !holders["t"]["time.Time"] {
		t.Fatalf("local holder must keep both keys, got %v", holders["t"])
	}
}
