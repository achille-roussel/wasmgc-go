package ir

import "testing"

// TestPruneReflectTypeArmsIdempotent verifies that a second pruneReflectTypeArms
// pass on an already-pruned module is a no-op (changed=false). Without the
// already-stubbed guards, stubDeadFieldTypeHelpers / pruneReflectArmsInRegion
// keep returning true and PruneNonInstantiatedTypes burns all 8 outer rounds.
func TestPruneReflectTypeArmsIdempotent(t *testing.T) {
	typeNull := &Ref{Null: true, Named: "$go.type"}
	anyNull := &Ref{Null: true, Heap: HeapAny}
	m := &Module{
		Globals: []*Global{
			{Name: "$go.type.struct{}", Typ: typeNull, Init: &Instr{
				Op: OpStructNew, Type: &Ref{Named: "$go.type"},
				Args: []Expr{
					&Const{Op: OpI32Const, I64: 0},
					&Const{Op: OpI32Const, I64: 25}, // Struct
				},
			}},
			{Name: "$go.type.int", Typ: typeNull, Init: &Instr{
				Op: OpStructNew, Type: &Ref{Named: "$go.type"},
				Args: []Expr{
					&Const{Op: OpI32Const, I64: 1},
					&Const{Op: OpI32Const, I64: 2}, // Int
				},
			}},
			{Name: "$go.type.time.Time", Typ: typeNull, Init: &Instr{
				Op: OpStructNew, Type: &Ref{Named: "$go.type"},
				Args: []Expr{
					&Const{Op: OpI32Const, I64: 42},
					&Const{Op: OpI32Const, I64: 25}, // Struct
				},
			}},
		},
		Funcs: []*Func{
			{
				Name: "runtime.ReflectTypeAt",
				Body: &Switch{
					Tag: &Name{Raw: "id"},
					Cases: []Case{
						{
							Value: 42,
							Body: &Seq{Stmts: []Stmt{
								&Return{Results: []Expr{&Instr{Op: OpGlobalGet, Global: "$go.type.time.Time"}}},
							}},
						},
						{
							Value: 1,
							Body: &Seq{Stmts: []Stmt{
								&Return{Results: []Expr{&Instr{Op: OpGlobalGet, Global: "$go.type.int"}}},
							}},
						},
					},
					Default: &Seq{Stmts: []Stmt{
						&Return{Results: []Expr{&Instr{Op: OpRefNull, Type: typeNull}}},
					}},
				},
			},
			{
				Name: "runtime.ReflectNew",
				Body: &Switch{
					Tag: &Name{Raw: "id"},
					Cases: []Case{
						{
							Value: 42,
							Body: &Seq{Stmts: []Stmt{
								&Return{Results: []Expr{&Instr{Op: OpGlobalGet, Global: "$go.type.time.Time"}}},
							}},
						},
					},
					Default: &Seq{Stmts: []Stmt{
						&Return{Results: []Expr{&Instr{Op: OpRefNull, Type: anyNull}}},
					}},
				},
			},
			{
				Name: "$go.fieldType.time_Time",
				Body: &Seq{Stmts: []Stmt{
					&Return{Results: []Expr{&Instr{Op: OpGlobalGet, Global: "$go.type.int"}}},
				}},
			},
			{
				Name: "main.main",
				Body: &Seq{},
			},
		},
	}

	s := &InstantiatedSet{
		Instantiated:     map[string]bool{"int": true},
		ReflectReachable: map[string]bool{"int": true},
	}

	if !pruneReflectTypeArms(m, s) {
		t.Fatal("first pruneReflectTypeArms should change something")
	}
	// Arms for time.Time (not ReflectReachable) and its fieldType helper must
	// now be stubbed; int arm stays live.
	at := m.LookupFunc("runtime.ReflectTypeAt")
	sw := at.Body.(*Switch)
	if !isRefNullReturn(sw.Cases[0].Body, typeNull) {
		t.Fatal("ReflectTypeAt arm for time.Time should be stubbed")
	}
	if isRefNullReturn(sw.Cases[1].Body, typeNull) {
		t.Fatal("ReflectTypeAt arm for int must stay live")
	}
	ft := m.LookupFunc("$go.fieldType.time_Time")
	if !isGlobalGetReturn(ft.Body, "$go.type.struct{}") && !isGlobalGetReturn(ft.Body, "$go.type.int") {
		t.Fatal("dead fieldType helper should be stubbed to a live descriptor")
	}

	if pruneReflectTypeArms(m, s) {
		t.Fatal("second pruneReflectTypeArms must be a no-op (changed=false)")
	}

	// Full fixed-point entry must also stop early once stubs are in place.
	pruneInstRoundsForTest = -1
	PruneNonInstantiatedTypes(m)
	if pruneInstRoundsForTest < 1 || pruneInstRoundsForTest > 4 {
		t.Fatalf("PruneNonInstantiatedTypes rounds = %d, want 1..4", pruneInstRoundsForTest)
	}
}
