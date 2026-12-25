package ir

import (
	"testing"
)

func TestReflectReachableAnyBoxNotConstruct(t *testing.T) {
	// time.Time is constructed but never boxed into any; Config is boxed.
	m := &Module{
		Funcs: []*Func{
			{
				Name: "main.main",
				Body: &Seq{Stmts: []Stmt{
					&ExprStmt{X: &Instr{
						Op: OpStructNew, Type: &Ref{Named: "$go.struct.time.Time"},
					}},
					&ExprStmt{X: &Instr{
						Op: OpIfaceMake, Global: "$go.itab.any.@.main.Config",
						Args: []Expr{&Instr{Op: OpStructNew, Type: &Ref{Named: "$go.struct.main.Config"}}},
					}},
				}},
			},
			{Name: "main.run", Export: "run", Body: &Seq{Stmts: []Stmt{
				&ExprStmt{X: &Instr{Op: OpCall, Func: "main.main"}},
			}}},
		},
		Globals: []*Global{
			{Name: "$go.itab.any.@.main.Config"},
			{Name: "$go.type.main.Config", Init: &Instr{Op: OpStructNew, Type: &Ref{Named: "$go.type"},
				Args: []Expr{&Const{Op: OpI32Const, I64: 1}, &Const{Op: OpI32Const, I64: 25}}}},
			{Name: "$go.type.time.Time", Init: &Instr{Op: OpStructNew, Type: &Ref{Named: "$go.type"},
				Args: []Expr{&Const{Op: OpI32Const, I64: 2}, &Const{Op: OpI32Const, I64: 25}}}},
		},
	}
	s := AnalyzeInstantiatedTypes(m)
	if s.ReflectReachable["time.Time"] || s.ValueReflectReachable["time.Time"] {
		t.Fatalf("time.Time must not be ReflectReachable when only constructed: rr=%v vrr=%v",
			keysOf(s.ReflectReachable), keysOf(s.ValueReflectReachable))
	}
	if !s.ReflectReachable["main.Config"] || !s.ValueReflectReachable["main.Config"] {
		t.Fatalf("main.Config must be ReflectReachable when boxed into any: rr=%v vrr=%v",
			keysOf(s.ReflectReachable), keysOf(s.ValueReflectReachable))
	}
}

func TestReflectReachableTypeForInspectSeedsRRNotVRR(t *testing.T) {
	tv := &Var{Name: "t"}
	m := &Module{
		Funcs: []*Func{
			{
				Name: "reflect.TypeFor$main.S",
				Body: &Seq{Stmts: []Stmt{
					&Return{Results: []Expr{&Instr{Op: OpGlobalGet, Global: "$go.type.main.S"}}},
				}},
			},
			{
				Name: "main.main",
				Body: &Seq{Stmts: []Stmt{
					&Assign{
						Lhs: []Dest{{Var: tv, Name: "t"}},
						Rhs: &Instr{Op: OpCall, Func: "reflect.TypeFor$main.S"},
					},
					&ExprStmt{X: &Instr{Op: OpCall, Func: "reflect.Type.NumField", Args: []Expr{&Name{Raw: "t", Var: tv}}}},
					&ExprStmt{X: &Instr{Op: OpCall, Func: "reflect.Type.Name", Args: []Expr{&Name{Raw: "t", Var: tv}}}},
				}},
			},
			{Name: "main.run", Export: "run", Body: &Seq{Stmts: []Stmt{
				&ExprStmt{X: &Instr{Op: OpCall, Func: "main.main"}},
			}}},
		},
		Globals: []*Global{
			{Name: "$go.type.main.S", Init: &Instr{Op: OpStructNew, Type: &Ref{Named: "$go.type"},
				Args: []Expr{&Const{Op: OpI32Const, I64: 1}, &Const{Op: OpI32Const, I64: 25}}}},
		},
	}
	s := AnalyzeInstantiatedTypes(m)
	if !s.ReflectReachable["main.S"] {
		t.Fatalf("inspected TypeFor must seed ReflectReachable: %v", keysOf(s.ReflectReachable))
	}
	if s.ValueReflectReachable["main.S"] {
		t.Fatalf("inspect-only TypeFor must not seed ValueReflectReachable: %v", keysOf(s.ValueReflectReachable))
	}
}

func TestReflectReachableTypeForNewSeedsVRR(t *testing.T) {
	tv := &Var{Name: "t"}
	m := &Module{
		Funcs: []*Func{
			{
				Name: "reflect.TypeFor$main.S",
				Body: &Seq{Stmts: []Stmt{
					&Return{Results: []Expr{&Instr{Op: OpGlobalGet, Global: "$go.type.main.S"}}},
				}},
			},
			{
				Name: "main.main",
				Body: &Seq{Stmts: []Stmt{
					&Assign{
						Lhs: []Dest{{Var: tv, Name: "t"}},
						Rhs: &Instr{Op: OpCall, Func: "reflect.TypeFor$main.S"},
					},
					&ExprStmt{X: &Instr{Op: OpCall, Func: "reflect.New", Args: []Expr{&Name{Raw: "t", Var: tv}}}},
				}},
			},
			{Name: "main.run", Export: "run", Body: &Seq{Stmts: []Stmt{
				&ExprStmt{X: &Instr{Op: OpCall, Func: "main.main"}},
			}}},
		},
		Globals: []*Global{
			{Name: "$go.type.main.S", Init: &Instr{Op: OpStructNew, Type: &Ref{Named: "$go.type"},
				Args: []Expr{&Const{Op: OpI32Const, I64: 1}, &Const{Op: OpI32Const, I64: 25}}}},
		},
	}
	s := AnalyzeInstantiatedTypes(m)
	if !s.ValueReflectReachable["main.S"] {
		t.Fatalf("TypeFor→New must seed ValueReflectReachable: %v", keysOf(s.ValueReflectReachable))
	}
}

func TestHasReflectReachableKindSeesCompoundInterface(t *testing.T) {
	m := &Module{}
	for _, key := range []string{"*any", "[]any", "map[string]any", "map[any]int", "chan_any"} {
		s := &InstantiatedSet{
			ValueReflectReachable: map[string]bool{key: true},
		}
		if !hasReflectReachableKind(s, m, reflectKindInterface) {
			t.Fatalf("%s must keep interface kind", key)
		}
		if !hasReflectReachableKind(s, m, reflectKindMap) {
			t.Fatalf("%s must keep map kind (interface unmarshal allocates maps)", key)
		}
		if !hasReflectReachableKind(s, m, reflectKindSlice) {
			t.Fatalf("%s must keep slice kind (interface unmarshal allocates slices)", key)
		}
	}
}

func TestHasReflectReachableKindIgnoresBareAnyToken(t *testing.T) {
	s := &InstantiatedSet{
		ValueReflectReachable: map[string]bool{"any": true, "main.Config": true},
	}
	if hasReflectReachableKind(s, &Module{}, reflectKindInterface) {
		t.Fatal("bare any TypeFor token must not keep interface kind")
	}
}

func TestHasReflectReachableKindMapOfCallSite(t *testing.T) {
	s := &InstantiatedSet{
		ValueReflectReachable: map[string]bool{"main.Config": true},
		ReflectMapOf:          true,
	}
	if !hasReflectReachableKind(s, &Module{}, reflectKindMap) {
		t.Fatal("reflect.MapOf call site must keep map kind")
	}
}

func TestHasReflectReachableKindIgnoresTypeForMapToken(t *testing.T) {
	s := &InstantiatedSet{
		ReflectReachable: map[string]bool{
			"main.Config":    true,
			"map.string.any": true, // TypeFor token in RR only
		},
		ValueReflectReachable: map[string]bool{
			"main.Config": true,
			"string":      true,
			"int":         true,
		},
	}
	m := &Module{}
	if hasReflectReachableKind(s, m, reflectKindMap) {
		t.Fatal("TypeFor map token in RR must not keep makeMap when absent from VRR")
	}
}

func TestFoldKindEqBlanksSwitchCase(t *testing.T) {
	sw := &Switch{
		Tag: &Name{Raw: "k"},
		Cases: []Case{
			{Value: reflectKindMap, Body: &Seq{Stmts: []Stmt{
				&Return{Results: []Expr{&Instr{Op: OpCall, Func: "encoding.json.v2.makeMapArshaler"}}},
			}}},
			{Value: 25 /* reflect.Struct */, Body: &Seq{Stmts: []Stmt{
				&Return{Results: []Expr{&Instr{Op: OpCall, Func: "encoding.json.v2.makeStructArshaler"}}},
			}}},
		},
		Default: &Seq{Stmts: []Stmt{
			&Return{Results: []Expr{&Instr{Op: OpCall, Func: "encoding.json.v2.makeInvalidArshaler"}}},
		}},
	}
	body := &Seq{Stmts: []Stmt{sw}}
	if !foldKindEqInArshaler(body, reflectKindMap, []string{"makeMapArshaler"}) {
		t.Fatal("expected switch case blanked")
	}
	if thenCallsHelper(sw.Cases[0].Body, []string{"makeMapArshaler"}) {
		t.Fatal("map case still calls makeMapArshaler")
	}
	if !thenCallsHelper(sw.Cases[0].Body, []string{"makeInvalidArshaler"}) {
		t.Fatal("map case should redirect to default invalid arshaler")
	}
}

func TestIfaceCanReachAnyStartsWithAny(t *testing.T) {
	can := analyzeIfaceCanReachAny(nil, nil, true)
	if !can["any"] {
		t.Fatal("any must reach any")
	}
}

func TestSkipReflectReachableSeedFuncKeepsJSONClosures(t *testing.T) {
	if skipReflectReachableSeedFunc("encoding.json.v2.clos.156") {
		t.Fatal("json marshal closures construct reflected wrapper values")
	}
	if !skipReflectReachableSeedFunc("encoding.json.v2.makeInterfaceArshaler") {
		t.Fatal("interface arshaler factory must not seed RR")
	}
	if !skipReflectReachableSeedFunc("encoding.json.v2.makeTimeArshaler") {
		t.Fatal("time arshaler factory must not seed RR")
	}
}

func TestJSONClosureSeedsReflectReachable(t *testing.T) {
	// json v1 nil-marshaler path: makeInterfaceArshaler's closure boxes
	// struct{TextMarshaler:encoding.TextMarshaler} into any, then reflect.New.
	itab := "$go.itab.any.@.struct{TextMarshaler:encoding.TextMarshaler}"
	m := &Module{
		Funcs: []*Func{
			{Name: "encoding.json.v2.clos.156", Body: &Seq{Stmts: []Stmt{
				&ExprStmt{X: &Instr{
					Op:   OpStructNew,
					Type: &Ref{Named: "$go.iface"},
					Args: []Expr{
						&Instr{Op: OpGlobalGet, Global: itab},
						&Instr{Op: OpStructNew, Type: &Ref{Named: "$go.struct.anon.TextMarshaler.encoding.TextMarshaler"}},
					},
				}},
			}}},
			{Name: "main.run", Export: "run", Body: &Seq{Stmts: []Stmt{
				&ExprStmt{X: &Instr{Op: OpCall, Func: "encoding.json.v2.clos.156"}},
			}}},
		},
		Globals: []*Global{
			{Name: itab},
			{Name: "$go.type.struct{TextMarshaler:encoding.TextMarshaler}", Init: &Instr{Op: OpStructNew, Type: &Ref{Named: "$go.type"},
				Args: []Expr{&Const{Op: OpI32Const, I64: 1}, &Const{Op: OpI32Const, I64: 25}}}},
		},
	}
	s := AnalyzeInstantiatedTypes(m)
	if !s.ReflectReachable["struct{TextMarshaler:encoding.TextMarshaler}"] {
		t.Fatalf("json closure any-box must seed ReflectReachable: rr=%v", keysOf(s.ReflectReachable))
	}
}

func TestSkipReflectValueSeedFuncStdlib(t *testing.T) {
	if !skipReflectValueSeedFunc("encoding.json.v2.makeMapArshaler", nil) {
		t.Fatal("json arshaler should skip VRR seed")
	}
	if skipReflectValueSeedFunc("main.main", nil) {
		t.Fatal("app main must not skip")
	}
	testPkgs := map[string]bool{"encoding.json": true}
	if skipReflectValueSeedFunc("encoding.json.init.0", testPkgs) {
		t.Fatal("test package init must seed ReflectReachable")
	}
}

func TestTestPackageInitSeedsReflectReachable(t *testing.T) {
	// encoding/json TestUnmarshal stores destinations as any in unmarshalTests,
	// boxed in encoding.json.init.0 after RuntimeOps lowering.
	itab := "$go.itab.any.@.*encoding.json.T"
	m := &Module{
		Funcs: []*Func{
			{Name: "encoding.json.TestUnmarshal", Body: &Seq{Stmts: []Stmt{
				&ExprStmt{X: &Instr{Op: OpCall, Func: "encoding.json.Unmarshal"}},
			}}},
			{Name: "encoding.json.init.0", Body: &Seq{Stmts: []Stmt{
				&Assign{
					Lhs: []Dest{{Name: "t"}},
					Rhs: &Instr{Op: OpGlobalGet, Global: itab},
				},
				&ExprStmt{X: &Instr{
					Op:   OpStructNew,
					Type: &Ref{Named: "$go.iface"},
					Args: []Expr{
						&Name{Raw: "t"},
						&Instr{Op: OpStructNew, Type: &Ref{Named: "$go.ptr.encoding.json.T"}},
					},
				}},
			}}},
			{Name: "encoding.json.Unmarshal", Body: &Seq{Stmts: []Stmt{&Return{}}}},
			{Name: "main.run", Export: "run", Body: &Seq{Stmts: []Stmt{
				&ExprStmt{X: &Instr{Op: OpCall, Func: "encoding.json.init.0"}},
				&ExprStmt{X: &Instr{Op: OpCall, Func: "encoding.json.TestUnmarshal"}},
			}}},
		},
		Globals: []*Global{
			{Name: itab},
			{Name: "$go.type.*encoding.json.T", Init: &Instr{Op: OpStructNew, Type: &Ref{Named: "$go.type"},
				Args: []Expr{&Const{Op: OpI32Const, I64: 1}, &Const{Op: OpI32Const, I64: 22}}}},
			{Name: "$go.type.encoding.json.T", Init: &Instr{Op: OpStructNew, Type: &Ref{Named: "$go.type"},
				Args: []Expr{&Const{Op: OpI32Const, I64: 2}, &Const{Op: OpI32Const, I64: 25}}}},
		},
	}
	s := AnalyzeInstantiatedTypes(m)
	if !s.ReflectReachable["*encoding.json.T"] && !s.ReflectReachable["encoding.json.T"] {
		t.Fatalf("test init box must seed ReflectReachable: rr=%v", keysOf(s.ReflectReachable))
	}
}

func keysOf(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	for i := 0; i < len(out); i++ {
		for j := i + 1; j < len(out); j++ {
			if out[j] < out[i] {
				out[i], out[j] = out[j], out[i]
			}
		}
	}
	return out
}
