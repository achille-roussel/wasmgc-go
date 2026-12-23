package ir

import "testing"

func TestMarkScalarKeysFromTypeKeyComplex(t *testing.T) {
	boxed := map[string]bool{
		"struct{C:complex128}":  true,
		"[2]complex128":         true,
		"[]complex64":           true,
		"map[string]complex128": true,
		"*complex64":            true,
		"string":                true,
	}
	for k := range boxed {
		markScalarKeysFromTypeKey(k, boxed)
	}
	for _, want := range []string{"complex128", "complex64"} {
		if !boxed[want] {
			t.Fatalf("expected boxed[%q] after type-key scan", want)
		}
	}
	// "int" must not light up from "complex128" / identifiers.
	if boxed["int"] {
		t.Fatal("typeKeyMentions must not treat int as part of complex128")
	}
}

func TestMarkFmtFieldTypeComplexRef(t *testing.T) {
	boxed := map[string]bool{}
	var queue []string
	markFmtFieldType(nil, &Ref{Named: "$go.complex128"}, boxed, &queue)
	markFmtFieldType(nil, &Ref{Named: "$go.complex64"}, boxed, &queue)
	if !boxed["complex128"] || !boxed["complex64"] {
		t.Fatalf("complex refs: %v", boxed)
	}
	live := kindsFromBoxed(nil, boxed)
	if !live[kindComplex64] || !live[kindComplex128] {
		t.Fatalf("kindsFromBoxed missing complex: %v", live)
	}
}

func TestIsReflectKind(t *testing.T) {
	for _, tc := range []struct {
		n    int64
		want bool
	}{
		{0, true},  // Invalid
		{1, true},  // Bool
		{17, true}, // Array
		{23, true}, // Slice
		{26, true}, // UnsafePointer
		{27, false},
		{88, false},  // 'X'
		{113, false}, // 'q'
		{115, false}, // 's'
		{120, false}, // 'x'
		{-1, false},
	} {
		if g := isReflectKind(tc.n); g != tc.want {
			t.Errorf("isReflectKind(%d)=%v want %v", tc.n, g, tc.want)
		}
	}
}

func TestAllOrKindsDeadIgnoresVerbRunes(t *testing.T) {
	// i32.or (i32.eq tag, 115) (i32.eq tag, 113) — fmt verb 's'|'q'
	tag := &Name{Raw: "tag"}
	eq := func(n int64) Expr {
		return &Instr{Op: OpI32Eq, Args: []Expr{tag, &Const{Op: OpI32Const, I64: n}}}
	}
	cond := &Instr{Op: OpI32Or, Args: []Expr{eq(115), eq(113), eq(120), eq(88)}}
	live := map[int64]bool{1: true} // only Bool live — irrelevant for verbs
	if allOrKindsDead(cond, live) {
		t.Fatal("verb or-chain must not be treated as dead kind cascade")
	}
}

func TestAllOrKindsDeadClearsDeadKinds(t *testing.T) {
	tag := &Name{Raw: "tag"}
	eq := func(n int64) Expr {
		return &Instr{Op: OpI32Eq, Args: []Expr{tag, &Const{Op: OpI32Const, I64: n}}}
	}
	// Complex64|Complex128 with neither live
	cond := &Instr{Op: OpI32Or, Args: []Expr{eq(15), eq(16)}}
	live := map[int64]bool{1: true}
	if !allOrKindsDead(cond, live) {
		t.Fatal("dead kind or-chain should clear")
	}
	live[15] = true
	if allOrKindsDead(cond, live) {
		t.Fatal("live kind in or-chain must keep arm")
	}
}

func TestPruneFmtTypeSwitchCopiedOK(t *testing.T) {
	// Matches RuntimeOps type-assert shape:
	//   ok = ref.eq ty, global.get $go.type.float64
	//   h = ok
	//   if h { call fmtFloat }
	ok := &Var{Name: "$rt.ok", Typ: TypeI32}
	h := &Var{Name: "$rt.h", Typ: TypeI32}
	ty := &Var{Name: "$rt.ty", Typ: &Ref{Named: "$go.type"}}
	body := &Seq{Stmts: []Stmt{
		&Assign{Lhs: []Dest{{Name: "$rt.ok", Var: ok}}, Rhs: &Instr{
			Op: OpRefEq,
			Args: []Expr{
				&Name{Raw: "$rt.ty", Var: ty},
				&Instr{Op: OpGlobalGet, Global: "$go.type.float64"},
			},
		}},
		&Assign{Lhs: []Dest{{Name: "$rt.h", Var: h}}, Rhs: &Name{Raw: "$rt.ok", Var: ok}},
		&If{
			Cond: &Name{Raw: "$rt.h", Var: h},
			Then: &Seq{Stmts: []Stmt{
				&ExprStmt{X: &Instr{Op: OpCall, Func: "fmt.(*pp).fmtFloat"}},
			}},
			Else: &Seq{},
		},
	}}
	f := &Func{Name: "fmt.(*pp).printArg", Body: body}
	m := &Module{
		Funcs: []*Func{f},
		Globals: []*Global{
			{Name: "$go.itab.any.@.string"},
			{Name: "$go.type.float64"},
		},
	}
	PruneDeadFmtTypeCases(m)
	// Float arm must be blanked: no float itab.
	iff := body.Stmts[2].(*If)
	then := iff.Then.(*Seq)
	if len(then.Stmts) != 0 {
		t.Fatalf("float arm not blanked, then=%v", then.Stmts)
	}
}

func TestPruneFmtTypeSwitchNullCheckShape(t *testing.T) {
	// RuntimeOps iface type-switch arm shape (printArg):
	//   ok = 0
	//   if ref.is_null ia {} else { ok = ref.eq ty, $go.type.float64 }
	//   h = ok
	//   if h { fmtFloat }
	ok := &Var{Name: "$rt.ok", Typ: TypeI32}
	h := &Var{Name: "$rt.h", Typ: TypeI32}
	ia := &Var{Name: "$rt.ia", Typ: &Ref{Named: "$go.iface"}}
	ty := &Var{Name: "$rt.ty", Typ: &Ref{Named: "$go.type"}}
	body := &Seq{Stmts: []Stmt{
		&Assign{Lhs: []Dest{{Name: "$rt.ok", Var: ok}}, Rhs: &Const{Op: OpI32Const, I64: 0}},
		&If{
			Cond: &Instr{Op: OpRefIsNull, Args: []Expr{&Name{Raw: "$rt.ia", Var: ia}}},
			Then: &Seq{},
			Else: &Seq{Stmts: []Stmt{
				&Assign{Lhs: []Dest{{Name: "$rt.ok", Var: ok}}, Rhs: &Instr{
					Op: OpRefEq,
					Args: []Expr{
						&Name{Raw: "$rt.ty", Var: ty},
						&Instr{Op: OpGlobalGet, Global: "$go.type.float64"},
					},
				}},
			}},
		},
		&Assign{Lhs: []Dest{{Name: "$rt.h", Var: h}}, Rhs: &Name{Raw: "$rt.ok", Var: ok}},
		&If{
			Cond: &Name{Raw: "$rt.h", Var: h},
			Then: &Seq{Stmts: []Stmt{
				&ExprStmt{X: &Instr{Op: OpCall, Func: "fmt.(*pp).fmtFloat"}},
			}},
			Else: &Seq{},
		},
	}}
	m := &Module{
		Funcs:   []*Func{{Name: "fmt.(*pp).printArg", Body: body}},
		Globals: []*Global{{Name: "$go.itab.any.@.string"}, {Name: "$go.type.float64"}},
	}
	PruneDeadFmtTypeCases(m)
	iff := body.Stmts[3].(*If)
	then := iff.Then.(*Seq)
	if len(then.Stmts) != 0 {
		t.Fatalf("float arm not blanked after null-check shape")
	}
}

func TestTypeKeyConstituents(t *testing.T) {
	got := map[string]bool{}
	for _, c := range typeKeyConstituents("[5]main.byteFormatter") {
		got[c] = true
	}
	if !got["main.byteFormatter"] {
		t.Fatalf("[5]T constituents: %v", got)
	}
	got = map[string]bool{}
	for _, c := range typeKeyConstituents("map[string][]main.T") {
		got[c] = true
	}
	if !got["string"] || !got["[]main.T"] || !got["main.T"] {
		t.Fatalf("map constituents: %v", got)
	}
	got = map[string]bool{}
	for _, c := range typeKeyConstituents("struct{F:main.byteFormatter;N:int}") {
		got[c] = true
	}
	if !got["main.byteFormatter"] || !got["int"] {
		t.Fatalf("struct constituents: %v", got)
	}
	got = map[string]bool{}
	for _, c := range typeKeyConstituents("*[]main.byteFormatter") {
		got[c] = true
	}
	if !got["[]main.byteFormatter"] || !got["main.byteFormatter"] {
		t.Fatalf("pointer constituents: %v", got)
	}
}

func TestPruneFmtKeepsArrayElemNamedType(t *testing.T) {
	body, arm := fmtTypeArmBody("main.byteFormatter")
	m := &Module{
		Funcs: []*Func{
			{Name: "main.main", Export: "main", Body: &Seq{Stmts: []Stmt{
				&ExprStmt{X: &Instr{Op: OpGlobalGet, Global: "$go.itab.any.@.[5]main.byteFormatter"}},
			}}},
			{Name: "fmt.(*pp).handleMethods", Body: body},
		},
		Globals: []*Global{
			{Name: "$go.itab.any.@.[5]main.byteFormatter"},
			{Name: "$go.type.main.byteFormatter"},
		},
	}
	PruneDeadFmtTypeCases(m)
	then := arm.Then.(*Seq)
	if len(then.Stmts) == 0 {
		t.Fatal("Formatter arm for array elem type was blanked")
	}
}

func TestPruneFmtKeepsLiveIfaceConcreteKey(t *testing.T) {
	body, arm := fmtTypeArmBody("*reflect.rtype")
	m := &Module{
		Funcs: []*Func{
			{Name: "main.main", Export: "main", Body: &Seq{Stmts: []Stmt{
				&ExprStmt{X: &Instr{Op: OpGlobalGet, Global: "$go.itab.reflect.Type.@.*reflect.rtype"}},
			}}},
			{Name: "fmt.(*pp).handleMethods", Body: body},
		},
		Globals: []*Global{
			{Name: "$go.itab.reflect.Type.@.*reflect.rtype"},
			{Name: "$go.type.*reflect.rtype"},
		},
	}
	PruneDeadFmtTypeCases(m)
	then := arm.Then.(*Seq)
	if len(then.Stmts) == 0 {
		t.Fatal("Stringer arm for live reflect.Type concrete was blanked")
	}
}

func fmtTypeArmBody(key string) (*Seq, *If) {
	ok := &Var{Name: "$rt.ok", Typ: TypeI32}
	h := &Var{Name: "$rt.h", Typ: TypeI32}
	ty := &Var{Name: "$rt.ty", Typ: &Ref{Named: "$go.type"}}
	arm := &If{
		Cond: &Name{Raw: "$rt.h", Var: h},
		Then: &Seq{Stmts: []Stmt{
			&ExprStmt{X: &Instr{Op: OpCall, Func: "fmt.(*pp).fmtString"}},
		}},
		Else: &Seq{},
	}
	body := &Seq{Stmts: []Stmt{
		&Assign{Lhs: []Dest{{Name: "$rt.ok", Var: ok}}, Rhs: &Instr{
			Op: OpRefEq,
			Args: []Expr{
				&Name{Raw: "$rt.ty", Var: ty},
				&Instr{Op: OpGlobalGet, Global: "$go.type." + key},
			},
		}},
		&Assign{Lhs: []Dest{{Name: "$rt.h", Var: h}}, Rhs: &Name{Raw: "$rt.ok", Var: ok}},
		arm,
	}}
	return body, arm
}
