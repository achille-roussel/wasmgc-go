package desc

import (
	"go/types"
	"strconv"
	"strings"

	"github.com/achille-roussel/wasmgc-go/internal/ir"
)

func (g *gen) fillReflectSetBoxI32() {
	g.fillReflectSetBox("runtime.ReflectSetBoxI32", "$go.box.i32", ir.TypeI32)
}
func (g *gen) fillReflectSetBoxI64() {
	g.fillReflectSetBox("runtime.ReflectSetBoxI64", "$go.box.i64", ir.TypeI64)
}
func (g *gen) fillReflectSetBoxF32() {
	g.fillReflectSetBox("runtime.ReflectSetBoxF32", "$go.box.f32", ir.TypeF32)
}
func (g *gen) fillReflectSetBoxF64() {
	g.fillReflectSetBox("runtime.ReflectSetBoxF64", "$go.box.f64", ir.TypeF64)
}
func (g *gen) fillReflectSetBoxString() {
	f := g.mod.LookupFunc("runtime.ReflectSetBoxString")
	if f == nil || !emptyBody(f) {
		return
	}
	g.ensureBoxString()
	g.fillReflectSetBox("runtime.ReflectSetBoxString", "$go.box.string", &ir.Ref{Named: "$go.string"})
}

func (g *gen) fillReflectSetBoxRef() {
	f := g.mod.LookupFunc("runtime.ReflectSetBoxRef")
	if f == nil || !emptyBody(f) {
		return
	}
	g.ensureBoxRef()
	anyT := &ir.Ref{Null: true, Heap: ir.HeapAny}
	g.fillReflectSetBox("runtime.ReflectSetBoxRef", "$go.box.ref", anyT)
}

func (g *gen) fillReflectNewRefBox() {
	name := "runtime.ReflectNewRefBox"
	f := g.mod.LookupFunc(name)
	if f == nil || !emptyBody(f) {
		return
	}
	g.ensureBoxRef()
	anyT := &ir.Ref{Null: true, Heap: ir.HeapAny}
	v := &ir.Var{Name: "v", Typ: anyT}
	boxTy := &ir.Ref{Named: "$go.box.ref"}
	body := &ir.Seq{Stmts: []ir.Stmt{
		&ir.Return{Results: []ir.Expr{&ir.Instr{
			Op:   ir.OpRefCast,
			Type: anyT,
			Args: []ir.Expr{&ir.Instr{
				Op:   ir.OpStructNew,
				Type: boxTy,
				Args: []ir.Expr{&ir.Name{Raw: "v", Var: v}},
			}},
		}}},
	}}
	g.replaceBody(name, []*ir.Var{v}, []ir.Type{anyT}, body)
}

func (g *gen) fillReflectUnboxRef() {
	name := "runtime.ReflectUnboxRef"
	f := g.mod.LookupFunc(name)
	if f == nil || !emptyBody(f) {
		return
	}
	g.ensureBoxRef()
	anyT := &ir.Ref{Null: true, Heap: ir.HeapAny}
	data := &ir.Var{Name: "data", Typ: anyT}
	boxTy := &ir.Ref{Named: "$go.box.ref"}
	b := &ir.Var{Name: "b", Typ: boxTy}
	body := &ir.Seq{Stmts: []ir.Stmt{
		&ir.VarDef{Var: b},
		&ir.If{
			Cond: &ir.Instr{Op: ir.OpRefIsNull, Args: []ir.Expr{&ir.Name{Raw: "data", Var: data}}},
			Then: &ir.Seq{Stmts: []ir.Stmt{&ir.Return{Results: []ir.Expr{
				&ir.Instr{Op: ir.OpRefNull, Type: anyT},
			}}}},
			Else: &ir.Seq{Stmts: []ir.Stmt{
				&ir.Assign{Lhs: []ir.Dest{{Name: "b", Var: b}}, Rhs: &ir.Instr{
					Op: ir.OpRefCast, Type: boxTy, Args: []ir.Expr{&ir.Name{Raw: "data", Var: data}},
				}},
				&ir.Return{Results: []ir.Expr{&ir.Instr{
					Op: ir.OpStructGet, Type: boxTy, Field: "v",
					Args: []ir.Expr{&ir.Name{Raw: "b", Var: b}},
				}}},
			}},
		},
		&ir.Unreachable{},
	}}
	g.replaceBody(name, []*ir.Var{data}, []ir.Type{anyT}, body)
}

// ensureFatPtrKindTypes interns $go.ptr.<kind> / class / get / set so reflect
// can load/store through ValueOf(&local) fat pointers.
func (g *gen) ensureFatPtrKindTypes(kind string, val ir.Type) {
	anyT := &ir.Ref{Null: true, Heap: ir.HeapAny}
	getName := "$go.get." + kind
	setName := "$go.set." + kind
	className := "$go.class." + kind
	ptrName := "$go.ptr." + kind
	g.mod.InternType(&ir.TypeDef{
		Name: getName, Kind: ir.TypeFunc,
		Params: []ir.Type{anyT, ir.TypeI32}, Results: []ir.Type{val},
	})
	g.mod.InternType(&ir.TypeDef{
		Name: setName, Kind: ir.TypeFunc,
		Params: []ir.Type{anyT, ir.TypeI32, val},
	})
	g.mod.InternType(&ir.TypeDef{
		Name: className, Kind: ir.TypeStruct, Super: "$go.object",
		Fields: []ir.Field{
			{Name: "get", Type: &ir.Ref{Named: getName}},
			{Name: "set", Type: &ir.Ref{Named: setName}},
		},
	})
	g.mod.InternType(&ir.TypeDef{
		Name: ptrName, Kind: ir.TypeStruct, Super: "$go.object",
		Fields: []ir.Field{
			{Name: "class", Type: &ir.Ref{Named: className}},
			{Name: "base", Type: anyT},
			{Name: "index", Type: ir.TypeI32},
		},
	})
}

// ensureFatPtrRefTypes interns $go.ptr.ref / class / get / set so reflect can
// load/store through ValueOf(&mapVar) fat pointers (json Unmarshal).
func (g *gen) ensureFatPtrRefTypes() {
	g.ensureFatPtrKindTypes("ref", &ir.Ref{Null: true, Heap: ir.HeapAny})
}

func (g *gen) ensureFatPtrScalarTypes() {
	g.ensureFatPtrKindTypes("i32", ir.TypeI32)
	g.ensureFatPtrKindTypes("i64", ir.TypeI64)
	g.ensureFatPtrKindTypes("f32", ir.TypeF32)
	g.ensureFatPtrKindTypes("f64", ir.TypeF64)
	// Boxes used when wrapping scalar get results for ReflectUnbox*.
	for _, name := range []string{"$go.box.i32", "$go.box.i64", "$go.box.f32", "$go.box.f64"} {
		if g.mod.LookupType(name) != nil {
			continue
		}
		var vt ir.Type = ir.TypeI32
		switch name {
		case "$go.box.i64":
			vt = ir.TypeI64
		case "$go.box.f32":
			vt = ir.TypeF32
		case "$go.box.f64":
			vt = ir.TypeF64
		}
		g.mod.InternType(&ir.TypeDef{
			Name: name, Kind: ir.TypeStruct, Super: "$go.object",
			Fields: []ir.Field{{Name: "v", Type: vt, Mut: true}},
		})
	}
}

// fatPtrGetScalarBranch: ref.test $go.ptr.<kind> → class.get → box → return any.
func (g *gen) fatPtrGetScalarBranch(data *ir.Var, kind, box string, valTy ir.Type, elseBody ir.Region) ir.Region {
	anyT := &ir.Ref{Null: true, Heap: ir.HeapAny}
	ptrTy := &ir.Ref{Named: "$go.ptr." + kind}
	classTy := &ir.Ref{Named: "$go.class." + kind}
	boxTy := &ir.Ref{Named: box}
	p := &ir.Var{Name: "p_" + kind, Typ: ptrTy}
	cl := &ir.Var{Name: "cl_" + kind, Typ: classTy}
	loaded := &ir.Var{Name: "v_" + kind, Typ: valTy}
	return &ir.Seq{Stmts: []ir.Stmt{
		&ir.VarDef{Var: p},
		&ir.VarDef{Var: cl},
		&ir.VarDef{Var: loaded},
		&ir.If{
			Cond: &ir.Instr{Op: ir.OpRefTest, Type: ptrTy, Args: []ir.Expr{&ir.Name{Raw: "data", Var: data}}},
			Then: &ir.Seq{Stmts: []ir.Stmt{
				&ir.Assign{Lhs: []ir.Dest{{Name: p.Name, Var: p}}, Rhs: &ir.Instr{
					Op: ir.OpRefCast, Type: ptrTy, Args: []ir.Expr{&ir.Name{Raw: "data", Var: data}},
				}},
				&ir.Assign{Lhs: []ir.Dest{{Name: cl.Name, Var: cl}}, Rhs: &ir.Instr{
					Op: ir.OpStructGet, Type: ptrTy, Field: "class",
					Args: []ir.Expr{&ir.Name{Raw: p.Name, Var: p}},
				}},
				&ir.Assign{Lhs: []ir.Dest{{Name: loaded.Name, Var: loaded}}, Rhs: &ir.Instr{
					Op: ir.OpCallRef, Type: &ir.Ref{Named: "$go.get." + kind},
					Args: []ir.Expr{
						&ir.Instr{Op: ir.OpStructGet, Type: ptrTy, Field: "base", Args: []ir.Expr{&ir.Name{Raw: p.Name, Var: p}}},
						&ir.Instr{Op: ir.OpStructGet, Type: ptrTy, Field: "index", Args: []ir.Expr{&ir.Name{Raw: p.Name, Var: p}}},
						&ir.Instr{Op: ir.OpStructGet, Type: classTy, Field: "get", Args: []ir.Expr{&ir.Name{Raw: cl.Name, Var: cl}}},
					},
				}},
				&ir.Return{Results: []ir.Expr{&ir.Instr{
					Op: ir.OpRefCast, Type: anyT,
					Args: []ir.Expr{&ir.Instr{
						Op: ir.OpStructNew, Type: boxTy,
						Args: []ir.Expr{&ir.Name{Raw: loaded.Name, Var: loaded}},
					}},
				}}},
			}},
			Else: elseBody,
		},
	}}
}

// fatPtrSetScalarBranch: ref.test $go.ptr.<kind> → unbox v → class.set.
func (g *gen) fatPtrSetScalarBranch(data, v *ir.Var, kind, box string, valTy ir.Type, elseBody ir.Region) ir.Region {
	ptrTy := &ir.Ref{Named: "$go.ptr." + kind}
	classTy := &ir.Ref{Named: "$go.class." + kind}
	boxTy := &ir.Ref{Named: box}
	p := &ir.Var{Name: "sp_" + kind, Typ: ptrTy}
	cl := &ir.Var{Name: "scl_" + kind, Typ: classTy}
	bv := &ir.Var{Name: "sb_" + kind, Typ: boxTy}
	return &ir.Seq{Stmts: []ir.Stmt{
		&ir.VarDef{Var: p},
		&ir.VarDef{Var: cl},
		&ir.VarDef{Var: bv},
		&ir.If{
			Cond: &ir.Instr{Op: ir.OpRefTest, Type: ptrTy, Args: []ir.Expr{&ir.Name{Raw: "data", Var: data}}},
			Then: &ir.Seq{Stmts: []ir.Stmt{
				&ir.Assign{Lhs: []ir.Dest{{Name: p.Name, Var: p}}, Rhs: &ir.Instr{
					Op: ir.OpRefCast, Type: ptrTy, Args: []ir.Expr{&ir.Name{Raw: "data", Var: data}},
				}},
				&ir.Assign{Lhs: []ir.Dest{{Name: cl.Name, Var: cl}}, Rhs: &ir.Instr{
					Op: ir.OpStructGet, Type: ptrTy, Field: "class",
					Args: []ir.Expr{&ir.Name{Raw: p.Name, Var: p}},
				}},
				&ir.Assign{Lhs: []ir.Dest{{Name: bv.Name, Var: bv}}, Rhs: &ir.Instr{
					Op: ir.OpRefCast, Type: boxTy, Args: []ir.Expr{&ir.Name{Raw: "v", Var: v}},
				}},
				&ir.ExprStmt{X: &ir.Instr{
					Op: ir.OpCallRef, Type: &ir.Ref{Named: "$go.set." + kind},
					Args: []ir.Expr{
						&ir.Instr{Op: ir.OpStructGet, Type: ptrTy, Field: "base", Args: []ir.Expr{&ir.Name{Raw: p.Name, Var: p}}},
						&ir.Instr{Op: ir.OpStructGet, Type: ptrTy, Field: "index", Args: []ir.Expr{&ir.Name{Raw: p.Name, Var: p}}},
						&ir.Instr{Op: ir.OpStructGet, Type: boxTy, Field: "v", Args: []ir.Expr{&ir.Name{Raw: bv.Name, Var: bv}}},
						&ir.Instr{Op: ir.OpStructGet, Type: classTy, Field: "set", Args: []ir.Expr{&ir.Name{Raw: cl.Name, Var: cl}}},
					},
				}},
				&ir.Return{},
			}},
			Else: elseBody,
		},
	}}
}

func (g *gen) fillReflectFatPtrGet() {
	name := "runtime.ReflectFatPtrGet"
	f := g.mod.LookupFunc(name)
	if f == nil || !emptyBody(f) {
		return
	}
	g.ensureFatPtrRefTypes()
	g.ensureFatPtrScalarTypes()
	anyT := &ir.Ref{Null: true, Heap: ir.HeapAny}
	data := &ir.Var{Name: "data", Typ: anyT}
	ptrTy := &ir.Ref{Named: "$go.ptr.ref"}
	classTy := &ir.Ref{Named: "$go.class.ref"}
	p := &ir.Var{Name: "p", Typ: ptrTy}
	cl := &ir.Var{Name: "cl", Typ: classTy}
	// Fallback: not a known fat pointer — return data unchanged (fmt walk).
	fallthrough_ := &ir.Seq{Stmts: []ir.Stmt{&ir.Return{Results: []ir.Expr{
		&ir.Name{Raw: "data", Var: data},
	}}}}
	// Chain: i32 → i64 → f32 → f64 → ref → fallthrough.
	refBranch := &ir.Seq{Stmts: []ir.Stmt{
		&ir.VarDef{Var: p},
		&ir.VarDef{Var: cl},
		&ir.If{
			Cond: &ir.Instr{Op: ir.OpRefTest, Type: ptrTy, Args: []ir.Expr{&ir.Name{Raw: "data", Var: data}}},
			Then: &ir.Seq{Stmts: []ir.Stmt{
				&ir.Assign{Lhs: []ir.Dest{{Name: "p", Var: p}}, Rhs: &ir.Instr{
					Op: ir.OpRefCast, Type: ptrTy, Args: []ir.Expr{&ir.Name{Raw: "data", Var: data}},
				}},
				&ir.Assign{Lhs: []ir.Dest{{Name: "cl", Var: cl}}, Rhs: &ir.Instr{
					Op: ir.OpStructGet, Type: ptrTy, Field: "class",
					Args: []ir.Expr{&ir.Name{Raw: "p", Var: p}},
				}},
				&ir.Return{Results: []ir.Expr{&ir.Instr{
					Op:   ir.OpCallRef,
					Type: &ir.Ref{Named: "$go.get.ref"},
					Args: []ir.Expr{
						&ir.Instr{Op: ir.OpStructGet, Type: ptrTy, Field: "base", Args: []ir.Expr{&ir.Name{Raw: "p", Var: p}}},
						&ir.Instr{Op: ir.OpStructGet, Type: ptrTy, Field: "index", Args: []ir.Expr{&ir.Name{Raw: "p", Var: p}}},
						&ir.Instr{Op: ir.OpStructGet, Type: classTy, Field: "get", Args: []ir.Expr{&ir.Name{Raw: "cl", Var: cl}}},
					},
				}}},
			}},
			Else: fallthrough_,
		},
	}}
	f64 := g.fatPtrGetScalarBranch(data, "f64", "$go.box.f64", ir.TypeF64, refBranch)
	f32 := g.fatPtrGetScalarBranch(data, "f32", "$go.box.f32", ir.TypeF32, f64)
	i64 := g.fatPtrGetScalarBranch(data, "i64", "$go.box.i64", ir.TypeI64, f32)
	i32 := g.fatPtrGetScalarBranch(data, "i32", "$go.box.i32", ir.TypeI32, i64)
	body := &ir.Seq{Stmts: []ir.Stmt{
		&ir.If{
			Cond: &ir.Instr{Op: ir.OpRefIsNull, Args: []ir.Expr{&ir.Name{Raw: "data", Var: data}}},
			Then: &ir.Seq{Stmts: []ir.Stmt{&ir.Return{Results: []ir.Expr{
				&ir.Instr{Op: ir.OpRefNull, Type: anyT},
			}}}},
			Else: i32,
		},
		&ir.Unreachable{},
	}}
	g.replaceBody(name, []*ir.Var{data}, []ir.Type{anyT}, body)
}

// fillReflectNormalizeScalarPtr: box → fat ptr (addr of .v); pass through
// existing $go.ptr.* / null. Used when Set stores New(scalar) into *scalar slots.
func (g *gen) fillReflectNormalizeScalarPtr() {
	name := "runtime.ReflectNormalizeScalarPtr"
	f := g.mod.LookupFunc(name)
	if f == nil || !emptyBody(f) {
		return
	}
	g.ensureFatPtrScalarTypes()
	g.ensureFatPtrRefTypes()
	g.ensureBoxString()
	g.ensureBoxRef()
	anyT := &ir.Ref{Null: true, Heap: ir.HeapAny}
	v := &ir.Var{Name: "v", Typ: anyT}
	// Fallthrough: already a fat ptr / unknown — return as-is.
	var chain ir.Region = &ir.Seq{Stmts: []ir.Stmt{&ir.Return{Results: []ir.Expr{
		&ir.Name{Raw: "v", Var: v},
	}}}}
	wrapBox := func(boxName, ptrName string, elseBody ir.Region) ir.Region {
		boxTy := &ir.Ref{Named: boxName}
		ptrTy := &ir.Ref{Named: ptrName}
		addr := &ir.Instr{
			Op:    ir.OpAddr,
			Type:  ptrTy,
			Field: "v",
			Str:   boxName,
			Args: []ir.Expr{&ir.Instr{
				Op: ir.OpRefCast, Type: boxTy, Args: []ir.Expr{&ir.Name{Raw: "v", Var: v}},
			}},
		}
		return &ir.Seq{Stmts: []ir.Stmt{
			&ir.If{
				Cond: &ir.Instr{Op: ir.OpRefTest, Type: boxTy, Args: []ir.Expr{&ir.Name{Raw: "v", Var: v}}},
				Then: &ir.Seq{Stmts: []ir.Stmt{
					&ir.Return{Results: []ir.Expr{&ir.Instr{
						Op: ir.OpRefCast, Type: anyT, Args: []ir.Expr{addr},
					}}},
				}},
				Else: elseBody,
			},
		}}
	}
	// New(*T) / New(map)/… boxes → $go.ptr.ref; scalars → typed $go.ptr.*.
	chain = wrapBox("$go.box.ref", "$go.ptr.ref", chain)
	chain = wrapBox("$go.box.string", "$go.ptr.ref", chain)
	chain = wrapBox("$go.box.f64", "$go.ptr.f64", chain)
	chain = wrapBox("$go.box.f32", "$go.ptr.f32", chain)
	chain = wrapBox("$go.box.i64", "$go.ptr.i64", chain)
	chain = wrapBox("$go.box.i32", "$go.ptr.i32", chain)
	body := &ir.Seq{Stmts: []ir.Stmt{
		&ir.If{
			Cond: &ir.Instr{Op: ir.OpRefIsNull, Args: []ir.Expr{&ir.Name{Raw: "v", Var: v}}},
			Then: &ir.Seq{Stmts: []ir.Stmt{&ir.Return{Results: []ir.Expr{
				&ir.Instr{Op: ir.OpRefNull, Type: anyT},
			}}}},
			Else: chain,
		},
		&ir.Unreachable{},
	}}
	g.replaceBody(name, []*ir.Var{v}, []ir.Type{anyT}, body)
}

// fillReflectPtrRefOrKeep: if loaded is $go.ptr.ref return it; else return keep.
func (g *gen) fillReflectPtrRefOrKeep() {
	name := "runtime.ReflectPtrRefOrKeep"
	f := g.mod.LookupFunc(name)
	if f == nil || !emptyBody(f) {
		return
	}
	g.ensureFatPtrRefTypes()
	anyT := &ir.Ref{Null: true, Heap: ir.HeapAny}
	keep := &ir.Var{Name: "keep", Typ: anyT}
	loaded := &ir.Var{Name: "loaded", Typ: anyT}
	ptrTy := &ir.Ref{Named: "$go.ptr.ref"}
	body := &ir.Seq{Stmts: []ir.Stmt{
		&ir.If{
			Cond: &ir.Instr{Op: ir.OpRefIsNull, Args: []ir.Expr{&ir.Name{Raw: "loaded", Var: loaded}}},
			Then: &ir.Seq{Stmts: []ir.Stmt{&ir.Return{Results: []ir.Expr{
				&ir.Name{Raw: "keep", Var: keep},
			}}}},
			Else: &ir.Seq{Stmts: []ir.Stmt{
				&ir.If{
					Cond: &ir.Instr{Op: ir.OpRefTest, Type: ptrTy, Args: []ir.Expr{&ir.Name{Raw: "loaded", Var: loaded}}},
					Then: &ir.Seq{Stmts: []ir.Stmt{&ir.Return{Results: []ir.Expr{
						&ir.Name{Raw: "loaded", Var: loaded},
					}}}},
					Else: &ir.Seq{Stmts: []ir.Stmt{&ir.Return{Results: []ir.Expr{
						&ir.Name{Raw: "keep", Var: keep},
					}}}},
				},
			}},
		},
		&ir.Unreachable{},
	}}
	g.replaceBody(name, []*ir.Var{keep, loaded}, []ir.Type{anyT}, body)
}

func (g *gen) fillReflectFatPtrSet() {
	name := "runtime.ReflectFatPtrSet"
	f := g.mod.LookupFunc(name)
	if f == nil || !emptyBody(f) {
		return
	}
	g.ensureFatPtrRefTypes()
	g.ensureFatPtrScalarTypes()
	anyT := &ir.Ref{Null: true, Heap: ir.HeapAny}
	data := &ir.Var{Name: "data", Typ: anyT}
	v := &ir.Var{Name: "v", Typ: anyT}
	ptrTy := &ir.Ref{Named: "$go.ptr.ref"}
	classTy := &ir.Ref{Named: "$go.class.ref"}
	p := &ir.Var{Name: "p", Typ: ptrTy}
	cl := &ir.Var{Name: "cl", Typ: classTy}
	// Unknown shape: no-op (matches prior ref-cast-or-trap → soft fail).
	fallthrough_ := &ir.Seq{Stmts: []ir.Stmt{&ir.Return{}}}
	refBranch := &ir.Seq{Stmts: []ir.Stmt{
		&ir.VarDef{Var: p},
		&ir.VarDef{Var: cl},
		&ir.If{
			Cond: &ir.Instr{Op: ir.OpRefTest, Type: ptrTy, Args: []ir.Expr{&ir.Name{Raw: "data", Var: data}}},
			Then: &ir.Seq{Stmts: []ir.Stmt{
				&ir.Assign{Lhs: []ir.Dest{{Name: "p", Var: p}}, Rhs: &ir.Instr{
					Op: ir.OpRefCast, Type: ptrTy, Args: []ir.Expr{&ir.Name{Raw: "data", Var: data}},
				}},
				&ir.Assign{Lhs: []ir.Dest{{Name: "cl", Var: cl}}, Rhs: &ir.Instr{
					Op: ir.OpStructGet, Type: ptrTy, Field: "class",
					Args: []ir.Expr{&ir.Name{Raw: "p", Var: p}},
				}},
				&ir.ExprStmt{X: &ir.Instr{
					Op:   ir.OpCallRef,
					Type: &ir.Ref{Named: "$go.set.ref"},
					Args: []ir.Expr{
						&ir.Instr{Op: ir.OpStructGet, Type: ptrTy, Field: "base", Args: []ir.Expr{&ir.Name{Raw: "p", Var: p}}},
						&ir.Instr{Op: ir.OpStructGet, Type: ptrTy, Field: "index", Args: []ir.Expr{&ir.Name{Raw: "p", Var: p}}},
						&ir.Name{Raw: "v", Var: v},
						&ir.Instr{Op: ir.OpStructGet, Type: classTy, Field: "set", Args: []ir.Expr{&ir.Name{Raw: "cl", Var: cl}}},
					},
				}},
				&ir.Return{},
			}},
			Else: fallthrough_,
		},
	}}
	f64 := g.fatPtrSetScalarBranch(data, v, "f64", "$go.box.f64", ir.TypeF64, refBranch)
	f32 := g.fatPtrSetScalarBranch(data, v, "f32", "$go.box.f32", ir.TypeF32, f64)
	i64 := g.fatPtrSetScalarBranch(data, v, "i64", "$go.box.i64", ir.TypeI64, f32)
	i32 := g.fatPtrSetScalarBranch(data, v, "i32", "$go.box.i32", ir.TypeI32, i64)
	body := &ir.Seq{Stmts: []ir.Stmt{
		&ir.If{
			Cond: &ir.Instr{Op: ir.OpRefIsNull, Args: []ir.Expr{&ir.Name{Raw: "data", Var: data}}},
			Then: &ir.Seq{Stmts: []ir.Stmt{&ir.Return{}}},
			Else: i32,
		},
		&ir.Unreachable{},
	}}
	g.replaceBody(name, []*ir.Var{data, v}, nil, body)
}

// ensureBoxString interns the mutable string holder for reflect.New(string)
// / SetString. Kept out of the unconditional prelude so empty_main stays 208.
func (g *gen) ensureBoxString() {
	g.mod.InternType(&ir.TypeDef{
		Name:  "$go.box.string",
		Kind:  ir.TypeStruct,
		Super: "$go.object",
		Fields: []ir.Field{
			{Name: "v", Type: &ir.Ref{Named: "$go.string"}, Mut: true},
		},
	})
}

// ensureBoxExtern interns the externref holder used to box syscall/js.Value.
func (g *gen) ensureBoxExtern() {
	if g.mod.LookupType("$go.box.extern") != nil {
		return
	}
	g.mod.InternType(&ir.TypeDef{
		Name:  "$go.box.extern",
		Kind:  ir.TypeStruct,
		Super: "$go.object",
		Fields: []ir.Field{
			{Name: "v", Type: ir.TypeExtern, Mut: true},
		},
	})
}

// ensureBoxRef interns a mutable anyref holder for reflect.New(map/slice/…).
func (g *gen) ensureBoxRef() {
	anyT := &ir.Ref{Null: true, Heap: ir.HeapAny}
	g.mod.InternType(&ir.TypeDef{
		Name:  "$go.box.ref",
		Kind:  ir.TypeStruct,
		Super: "$go.object",
		Fields: []ir.Field{
			{Name: "v", Type: anyT, Mut: true},
		},
	})
}

func (g *gen) fillReflectSetBox(name, box string, valT ir.Type) {
	f := g.mod.LookupFunc(name)
	if f == nil || !emptyBody(f) {
		return
	}
	anyT := &ir.Ref{Null: true, Heap: ir.HeapAny}
	data := &ir.Var{Name: "data", Typ: anyT}
	v := &ir.Var{Name: "v", Typ: valT}
	boxTy := &ir.Ref{Named: box}
	b := &ir.Var{Name: "b", Typ: boxTy}
	kind := "i32"
	switch box {
	case "$go.box.i64":
		kind = "i64"
	case "$go.box.f32":
		kind = "f32"
	case "$go.box.f64":
		kind = "f64"
	case "$go.box.string", "$go.box.ref":
		kind = "ref"
	}
	g.ensureFatPtrScalarTypes()
	g.ensureFatPtrRefTypes()
	ptrTy := &ir.Ref{Named: "$go.ptr." + kind}
	classTy := &ir.Ref{Named: "$go.class." + kind}
	p := &ir.Var{Name: "p", Typ: ptrTy}
	cl := &ir.Var{Name: "cl", Typ: classTy}
	storeVal := ir.Expr(&ir.Name{Raw: "v", Var: v})
	if kind == "ref" {
		storeVal = &ir.Instr{Op: ir.OpRefCast, Type: anyT, Args: []ir.Expr{&ir.Name{Raw: "v", Var: v}}}
	}
	// New().Elem() mutates $go.box.*; ValueOf(&local).Elem() stores through $go.ptr.*.
	body := &ir.Seq{Stmts: []ir.Stmt{
		&ir.VarDef{Var: b},
		&ir.VarDef{Var: p},
		&ir.VarDef{Var: cl},
		&ir.If{
			Cond: &ir.Instr{Op: ir.OpRefIsNull, Args: []ir.Expr{&ir.Name{Raw: "data", Var: data}}},
			Then: &ir.Seq{Stmts: []ir.Stmt{&ir.Return{}}},
			Else: &ir.Seq{Stmts: []ir.Stmt{
				&ir.If{
					Cond: &ir.Instr{Op: ir.OpRefTest, Type: boxTy, Args: []ir.Expr{&ir.Name{Raw: "data", Var: data}}},
					Then: &ir.Seq{Stmts: []ir.Stmt{
						&ir.Assign{Lhs: []ir.Dest{{Name: "b", Var: b}}, Rhs: &ir.Instr{
							Op: ir.OpRefCast, Type: boxTy, Args: []ir.Expr{&ir.Name{Raw: "data", Var: data}},
						}},
						&ir.ExprStmt{X: &ir.Instr{
							Op: ir.OpStructSet, Type: boxTy, Field: "v",
							Args: []ir.Expr{&ir.Name{Raw: "b", Var: b}, &ir.Name{Raw: "v", Var: v}},
						}},
						&ir.Return{},
					}},
					Else: &ir.Seq{Stmts: []ir.Stmt{
						&ir.If{
							Cond: &ir.Instr{Op: ir.OpRefTest, Type: ptrTy, Args: []ir.Expr{&ir.Name{Raw: "data", Var: data}}},
							Then: &ir.Seq{Stmts: []ir.Stmt{
								&ir.Assign{Lhs: []ir.Dest{{Name: "p", Var: p}}, Rhs: &ir.Instr{
									Op: ir.OpRefCast, Type: ptrTy, Args: []ir.Expr{&ir.Name{Raw: "data", Var: data}},
								}},
								&ir.Assign{Lhs: []ir.Dest{{Name: "cl", Var: cl}}, Rhs: &ir.Instr{
									Op: ir.OpStructGet, Type: ptrTy, Field: "class",
									Args: []ir.Expr{&ir.Name{Raw: "p", Var: p}},
								}},
								&ir.ExprStmt{X: &ir.Instr{
									Op: ir.OpCallRef, Type: &ir.Ref{Named: "$go.set." + kind},
									Args: []ir.Expr{
										&ir.Instr{Op: ir.OpStructGet, Type: ptrTy, Field: "base", Args: []ir.Expr{&ir.Name{Raw: "p", Var: p}}},
										&ir.Instr{Op: ir.OpStructGet, Type: ptrTy, Field: "index", Args: []ir.Expr{&ir.Name{Raw: "p", Var: p}}},
										storeVal,
										&ir.Instr{Op: ir.OpStructGet, Type: classTy, Field: "set", Args: []ir.Expr{&ir.Name{Raw: "cl", Var: cl}}},
									},
								}},
								&ir.Return{},
							}},
							Else: &ir.Seq{Stmts: []ir.Stmt{&ir.Return{}}},
						},
					}},
				},
			}},
		},
	}}
	g.replaceBody(name, []*ir.Var{data, v}, nil, body)
}

// fillReflectNew builds runtime.ReflectNew(t) → zero value of t (as anyref)
// via dense id dispatch. Pointers to structs are the struct itself; scalars
// are mutable $go.box.*; slices/maps may be null.
func (g *gen) fillReflectNew() {
	name := "runtime.ReflectNew"
	f := g.mod.LookupFunc(name)
	if f == nil || !emptyBody(f) {
		return
	}
	typeTy := &ir.Ref{Null: true, Named: "$go.type"}
	anyT := &ir.Ref{Null: true, Heap: ir.HeapAny}
	t := &ir.Var{Name: "t", Typ: typeTy}
	idV := &ir.Var{Name: "id", Typ: ir.TypeI32}
	nullA := &ir.Instr{Op: ir.OpRefNull, Type: anyT}

	type arm struct {
		id   int32
		zero ir.Expr
	}
	var arms []arm
	keys := make([]string, 0, len(g.types))
	for k := range g.types {
		keys = append(keys, k)
	}
	sortStrings(keys)
	for _, k := range keys {
		tr := g.types[k]
		if tr == nil || tr.id < 0 {
			continue
		}
		z := g.zeroValueExpr(tr)
		if z == nil {
			continue
		}
		// Slice/map/pointer/interface zeros are null — same as the default
		// fallback. Emitting hundreds of id→null arms is pure bloat.
		if isRefNullExpr(z) {
			continue
		}
		arms = append(arms, arm{id: tr.id, zero: z})
	}

	ids := make([]int32, len(arms))
	for i, a := range arms {
		ids[i] = a.id
	}
	dispatch := buildIDDispatch(idV, ids, func(id int32) ir.Stmt {
		for _, a := range arms {
			if a.id == id {
				return &ir.Return{Results: []ir.Expr{
					&ir.Instr{Op: ir.OpRefCast, Type: anyT, Args: []ir.Expr{a.zero}},
				}}
			}
		}
		return &ir.Return{Results: []ir.Expr{nullA}}
	}, &ir.Return{Results: []ir.Expr{nullA}})

	body := &ir.Seq{Stmts: []ir.Stmt{
		&ir.VarDef{Var: idV},
		&ir.If{
			Cond: &ir.Instr{Op: ir.OpRefIsNull, Args: []ir.Expr{&ir.Name{Raw: "t", Var: t}}},
			Then: &ir.Seq{Stmts: []ir.Stmt{&ir.Return{Results: []ir.Expr{nullA}}}},
			Else: &ir.Seq{Stmts: []ir.Stmt{
				&ir.Assign{Lhs: []ir.Dest{{Name: "id", Var: idV}}, Rhs: &ir.Instr{
					Op: ir.OpStructGet, Type: &ir.Ref{Named: "$go.type"}, Field: "id",
					Args: []ir.Expr{&ir.Name{Raw: "t", Var: t}},
				}},
				dispatch,
			}},
		},
		&ir.Unreachable{},
	}}
	g.replaceBody(name, []*ir.Var{t}, []ir.Type{anyT}, body)
}

func isRefNullExpr(e ir.Expr) bool {
	in, ok := e.(*ir.Instr)
	return ok && in.Op == ir.OpRefNull
}

// fillReflectBytesFromArray builds runtime.ReflectBytesFromArray(data, n):
// a $go.slice.i8 header whose data field is the $go.bytes array at data.
func (g *gen) fillReflectBytesFromArray() {
	name := "runtime.ReflectBytesFromArray"
	f := g.mod.LookupFunc(name)
	if f == nil || !emptyBody(f) {
		return
	}
	g.mod.InternType(&ir.TypeDef{Name: "$go.bytes", Kind: ir.TypeArray, Elem: ir.TypeI8, ElemMut: true})
	g.mod.InternType(&ir.TypeDef{
		Name:  "$go.slice.i8",
		Kind:  ir.TypeStruct,
		Super: "$go.object",
		Fields: []ir.Field{
			{Name: "data", Type: &ir.Ref{Named: "$go.bytes"}, Mut: true},
			{Name: "off", Type: ir.TypeI32, Mut: true},
			{Name: "len", Type: ir.TypeI32, Mut: true},
			{Name: "cap", Type: ir.TypeI32, Mut: true},
		},
	})
	anyT := &ir.Ref{Null: true, Heap: ir.HeapAny}
	arrTy := &ir.Ref{Named: "$go.bytes"}
	sliceTy := &ir.Ref{Null: true, Named: "$go.slice.i8"}
	sliceNN := &ir.Ref{Named: "$go.slice.i8"}
	data := &ir.Var{Name: "data", Typ: anyT}
	n := &ir.Var{Name: "n", Typ: ir.TypeI32}
	av := &ir.Var{Name: "a", Typ: arrTy}
	body := &ir.Seq{Stmts: []ir.Stmt{
		&ir.VarDef{Var: av},
		&ir.If{
			Cond: &ir.Instr{Op: ir.OpRefIsNull, Args: []ir.Expr{&ir.Name{Raw: "data", Var: data}}},
			Then: &ir.Seq{Stmts: []ir.Stmt{&ir.Return{Results: []ir.Expr{
				&ir.Instr{Op: ir.OpRefNull, Type: sliceTy},
			}}}},
			Else: &ir.Seq{Stmts: []ir.Stmt{
				&ir.Assign{Lhs: []ir.Dest{{Name: "a", Var: av}}, Rhs: &ir.Instr{
					Op: ir.OpRefCast, Type: arrTy, Args: []ir.Expr{&ir.Name{Raw: "data", Var: data}},
				}},
				&ir.Return{Results: []ir.Expr{&ir.Instr{
					Op: ir.OpStructNew, Type: sliceNN,
					Args: []ir.Expr{
						&ir.Instr{Op: ir.OpRefAsNonNull, Args: []ir.Expr{&ir.Name{Raw: "a", Var: av}}},
						&ir.Const{Op: ir.OpI32Const, I64: 0},
						&ir.Name{Raw: "n", Var: n},
						&ir.Name{Raw: "n", Var: n},
					},
				}}},
			}},
		},
		&ir.Unreachable{},
	}}
	g.replaceBody(name, []*ir.Var{data, n}, []ir.Type{sliceTy}, body)
}

// fillReflectBytesFromSlice builds runtime.ReflectBytesFromSlice(data):
// cast the []byte data word to $go.slice.i8.
func (g *gen) fillReflectBytesFromSlice() {
	name := "runtime.ReflectBytesFromSlice"
	f := g.mod.LookupFunc(name)
	if f == nil || !emptyBody(f) {
		return
	}
	g.mod.InternType(&ir.TypeDef{Name: "$go.bytes", Kind: ir.TypeArray, Elem: ir.TypeI8, ElemMut: true})
	g.mod.InternType(&ir.TypeDef{
		Name:  "$go.slice.i8",
		Kind:  ir.TypeStruct,
		Super: "$go.object",
		Fields: []ir.Field{
			{Name: "data", Type: &ir.Ref{Named: "$go.bytes"}, Mut: true},
			{Name: "off", Type: ir.TypeI32, Mut: true},
			{Name: "len", Type: ir.TypeI32, Mut: true},
			{Name: "cap", Type: ir.TypeI32, Mut: true},
		},
	})
	anyT := &ir.Ref{Null: true, Heap: ir.HeapAny}
	sliceTy := &ir.Ref{Null: true, Named: "$go.slice.i8"}
	data := &ir.Var{Name: "data", Typ: anyT}
	body := &ir.Seq{Stmts: []ir.Stmt{
		&ir.If{
			Cond: &ir.Instr{Op: ir.OpRefIsNull, Args: []ir.Expr{&ir.Name{Raw: "data", Var: data}}},
			Then: &ir.Seq{Stmts: []ir.Stmt{&ir.Return{Results: []ir.Expr{
				&ir.Instr{Op: ir.OpRefNull, Type: sliceTy},
			}}}},
			Else: &ir.Seq{Stmts: []ir.Stmt{&ir.Return{Results: []ir.Expr{&ir.Instr{
				Op: ir.OpRefCast, Type: sliceTy, Args: []ir.Expr{&ir.Name{Raw: "data", Var: data}},
			}}}}},
		},
		&ir.Unreachable{},
	}}
	g.replaceBody(name, []*ir.Var{data}, []ir.Type{sliceTy}, body)
}

// fillReflectMakeSlice builds runtime.ReflectMakeSlice(t, len, cap) for slice
// types present in the closed universe.
func (g *gen) fillReflectMakeSlice() {
	name := "runtime.ReflectMakeSlice"
	f := g.mod.LookupFunc(name)
	if f == nil || !emptyBody(f) {
		return
	}
	typeTy := &ir.Ref{Null: true, Named: "$go.type"}
	anyT := &ir.Ref{Null: true, Heap: ir.HeapAny}
	t := &ir.Var{Name: "t", Typ: typeTy}
	ln := &ir.Var{Name: "len", Typ: ir.TypeI32}
	cp := &ir.Var{Name: "cap", Typ: ir.TypeI32}
	idV := &ir.Var{Name: "id", Typ: ir.TypeI32}
	nullA := &ir.Instr{Op: ir.OpRefNull, Type: anyT}

	type arm struct {
		id        int32
		sliceName string
	}
	var arms []arm
	keys := make([]string, 0, len(g.types))
	for k := range g.types {
		keys = append(keys, k)
	}
	sortStrings(keys)
	for _, k := range keys {
		tr := g.types[k]
		if tr == nil || tr.id < 0 || tr.kind != KindSlice {
			continue
		}
		_, sliceName := g.sliceElemIR(tr)
		if sliceName == "" {
			continue
		}
		arms = append(arms, arm{id: tr.id, sliceName: sliceName})
	}

	ids := make([]int32, len(arms))
	for i, a := range arms {
		ids[i] = a.id
	}
	// Shared basic len/cap checks once (not maxMakeElems — zero-size elems may
	// exceed 1<<28). Arms use Field "nocheck" so RuntimeOps skips the basic
	// tests but still enforces the engine limit for non-zero-size elems.
	sharedChecks := makeSliceBasicChecks(ln, cp)
	dispatch := buildIDDispatch(idV, ids, func(id int32) ir.Stmt {
		var sliceName string
		for _, a := range arms {
			if a.id == id {
				sliceName = a.sliceName
				break
			}
		}
		sty := &ir.Ref{Named: sliceName}
		mk := &ir.Instr{
			Op:    ir.OpMakeSlice,
			Type:  sty,
			Field: "nocheck",
			Args: []ir.Expr{
				&ir.Name{Raw: "len", Var: ln},
				&ir.Name{Raw: "cap", Var: cp},
			},
		}
		return &ir.Return{Results: []ir.Expr{
			&ir.Instr{Op: ir.OpRefCast, Type: anyT, Args: []ir.Expr{mk}},
		}}
	}, &ir.Return{Results: []ir.Expr{nullA}})

	elseBody := append([]ir.Stmt{}, sharedChecks...)
	elseBody = append(elseBody,
		&ir.Assign{Lhs: []ir.Dest{{Name: "id", Var: idV}}, Rhs: &ir.Instr{
			Op: ir.OpStructGet, Type: &ir.Ref{Named: "$go.type"}, Field: "id",
			Args: []ir.Expr{&ir.Name{Raw: "t", Var: t}},
		}},
		dispatch,
	)
	body := &ir.Seq{Stmts: []ir.Stmt{
		&ir.VarDef{Var: idV},
		&ir.If{
			Cond: &ir.Instr{Op: ir.OpRefIsNull, Args: []ir.Expr{&ir.Name{Raw: "t", Var: t}}},
			Then: &ir.Seq{Stmts: []ir.Stmt{&ir.Return{Results: []ir.Expr{nullA}}}},
			Else: &ir.Seq{Stmts: elseBody},
		},
		&ir.Unreachable{},
	}}
	g.replaceBody(name, []*ir.Var{t, ln, cp}, []ir.Type{anyT}, body)
}

// fillReflectSlice3 builds runtime.ReflectSlice3(t, data, i, j, k) → s[i:j:k]
// sharing the source backing array. t is the source slice or array descriptor.
func (g *gen) fillReflectSlice3() {
	name := "runtime.ReflectSlice3"
	f := g.mod.LookupFunc(name)
	if f == nil || !emptyBody(f) {
		return
	}
	typeTy := &ir.Ref{Null: true, Named: "$go.type"}
	anyT := &ir.Ref{Null: true, Heap: ir.HeapAny}
	t := &ir.Var{Name: "t", Typ: typeTy}
	data := &ir.Var{Name: "data", Typ: anyT}
	iv := &ir.Var{Name: "i", Typ: ir.TypeI32}
	jv := &ir.Var{Name: "j", Typ: ir.TypeI32}
	kv := &ir.Var{Name: "k", Typ: ir.TypeI32}
	idV := &ir.Var{Name: "id", Typ: ir.TypeI32}
	nullA := &ir.Instr{Op: ir.OpRefNull, Type: anyT}

	type arm struct {
		id        int32
		srcName   string
		sliceName string
	}
	var arms []arm
	keys := make([]string, 0, len(g.types))
	for k := range g.types {
		keys = append(keys, k)
	}
	sortStrings(keys)
	for _, key := range keys {
		tr := g.types[key]
		if tr == nil || tr.id < 0 || tr.goType == nil {
			continue
		}
		switch tr.kind {
		case KindSlice:
			_, sliceName := g.sliceElemIR(tr)
			if sliceName == "" {
				continue
			}
			arms = append(arms, arm{id: tr.id, srcName: sliceName, sliceName: sliceName})
		case KindArray:
			arrName := g.arrayIRName(tr)
			sliceName := g.sliceNameForArray(tr)
			if arrName == "" || sliceName == "" {
				continue
			}
			arms = append(arms, arm{id: tr.id, srcName: arrName, sliceName: sliceName})
		}
	}

	var chain ir.Stmt = &ir.Return{Results: []ir.Expr{nullA}}
	for n := len(arms) - 1; n >= 0; n-- {
		a := arms[n]
		g.ensureSliceHeaderMutable(a.sliceName)
		srcTy := &ir.Ref{Null: true, Named: a.srcName}
		srcNN := &ir.Ref{Named: a.srcName}
		sliceTy := &ir.Ref{Null: true, Named: a.sliceName}
		sliceNN := &ir.Ref{Named: a.sliceName}
		srcName := "src" + strconv.Itoa(n)
		outName := "out" + strconv.Itoa(n)
		src := &ir.Var{Name: srcName, Typ: srcTy}
		out := &ir.Var{Name: outName, Typ: sliceTy}
		chain = &ir.If{
			Cond: &ir.Instr{Op: ir.OpI32Eq, Args: []ir.Expr{
				&ir.Name{Raw: "id", Var: idV},
				&ir.Const{Op: ir.OpI32Const, I64: int64(a.id)},
			}},
			Then: &ir.Seq{Stmts: []ir.Stmt{
				&ir.VarDef{Var: src},
				&ir.VarDef{Var: out},
				&ir.If{
					Cond: &ir.Instr{Op: ir.OpRefIsNull, Args: []ir.Expr{&ir.Name{Raw: "data", Var: data}}},
					Then: &ir.Seq{Stmts: []ir.Stmt{&ir.Return{Results: []ir.Expr{nullA}}}},
					Else: &ir.Seq{Stmts: []ir.Stmt{
						&ir.Assign{Lhs: []ir.Dest{{Name: srcName, Var: src}}, Rhs: &ir.Instr{
							Op: ir.OpRefCast, Type: srcNN, Args: []ir.Expr{&ir.Name{Raw: "data", Var: data}},
						}},
						&ir.Assign{Lhs: []ir.Dest{{Name: outName, Var: out}}, Rhs: &ir.Instr{
							Op:   ir.OpSliceSlice,
							Type: sliceNN,
							Args: []ir.Expr{
								&ir.Name{Raw: srcName, Var: src},
								&ir.Name{Raw: "i", Var: iv},
								&ir.Name{Raw: "j", Var: jv},
								&ir.Name{Raw: "k", Var: kv},
							},
						}},
						&ir.Return{Results: []ir.Expr{&ir.Instr{
							Op: ir.OpRefCast, Type: anyT, Args: []ir.Expr{&ir.Name{Raw: outName, Var: out}},
						}}},
					}},
				},
			}},
			Else: &ir.Seq{Stmts: []ir.Stmt{chain}},
		}
	}

	body := &ir.Seq{Stmts: []ir.Stmt{
		&ir.VarDef{Var: idV},
		&ir.If{
			Cond: &ir.Instr{Op: ir.OpRefIsNull, Args: []ir.Expr{&ir.Name{Raw: "t", Var: t}}},
			Then: &ir.Seq{Stmts: []ir.Stmt{&ir.Return{Results: []ir.Expr{nullA}}}},
			Else: &ir.Seq{Stmts: []ir.Stmt{
				&ir.Assign{Lhs: []ir.Dest{{Name: "id", Var: idV}}, Rhs: &ir.Instr{
					Op: ir.OpStructGet, Type: &ir.Ref{Named: "$go.type"}, Field: "id",
					Args: []ir.Expr{&ir.Name{Raw: "t", Var: t}},
				}},
				chain,
			}},
		},
		&ir.Unreachable{},
	}}
	g.replaceBody(name, []*ir.Var{t, data, iv, jv, kv}, []ir.Type{anyT}, body)
}

// sliceNameForArray returns the slice header type for []Elem of array tr.
func (g *gen) sliceNameForArray(tr *typeRec) string {
	if tr == nil || tr.goType == nil {
		return ""
	}
	a, ok := tr.goType.Underlying().(*types.Array)
	if !ok {
		return ""
	}
	if st := g.types[TypeKey(types.NewSlice(a.Elem()))]; st != nil {
		if _, sliceName := g.sliceElemIR(st); sliceName != "" {
			return sliceName
		}
	}
	arrName := g.arrayIRName(tr)
	if arrName == "" {
		return ""
	}
	sliceName := sliceNameFor(arrName)
	if g.mod.LookupType(sliceName) == nil {
		g.mod.InternType(&ir.TypeDef{
			Name:  sliceName,
			Kind:  ir.TypeStruct,
			Super: "$go.object",
			Fields: []ir.Field{
				{Name: "data", Type: &ir.Ref{Named: arrName}, Mut: true},
				{Name: "off", Type: ir.TypeI32, Mut: true},
				{Name: "len", Type: ir.TypeI32, Mut: true},
				{Name: "cap", Type: ir.TypeI32, Mut: true},
			},
		})
	}
	g.ensureSliceHeaderMutable(sliceName)
	return sliceName
}

// zeroValueExpr returns an IR expression for the zero value of tr suitable as
// the data word of reflect.New(t) / New().Elem().
func (g *gen) zeroValueExpr(tr *typeRec) ir.Expr {
	if tr == nil {
		return nil
	}
	anyT := &ir.Ref{Null: true, Heap: ir.HeapAny}
	switch tr.kind {
	case KindBool, KindInt, KindInt8, KindInt16, KindInt32,
		KindUint, KindUint8, KindUint16, KindUint32, KindUintptr:
		return &ir.Instr{
			Op: ir.OpStructNew, Type: &ir.Ref{Named: "$go.box.i32"},
			Args: []ir.Expr{&ir.Const{Op: ir.OpI32Const, I64: 0}},
		}
	case KindInt64, KindUint64:
		return &ir.Instr{
			Op: ir.OpStructNew, Type: &ir.Ref{Named: "$go.box.i64"},
			Args: []ir.Expr{&ir.Const{Op: ir.OpI64Const, I64: 0}},
		}
	case KindFloat32:
		return &ir.Instr{
			Op: ir.OpStructNew, Type: &ir.Ref{Named: "$go.box.f32"},
			Args: []ir.Expr{&ir.Const{Op: ir.OpF32Const, F64: 0}},
		}
	case KindFloat64:
		return &ir.Instr{
			Op: ir.OpStructNew, Type: &ir.Ref{Named: "$go.box.f64"},
			Args: []ir.Expr{&ir.Const{Op: ir.OpF64Const, F64: 0}},
		}
	case KindComplex64:
		// Mutable $go.complex64 so New(complex64).Elem().SetComplex works.
		g.ensureComplexTypes()
		return &ir.Instr{
			Op: ir.OpStructNew, Type: &ir.Ref{Named: "$go.complex64"},
			Args: []ir.Expr{
				&ir.Const{Op: ir.OpF32Const, F64: 0},
				&ir.Const{Op: ir.OpF32Const, F64: 0},
			},
		}
	case KindComplex128:
		g.ensureComplexTypes()
		return &ir.Instr{
			Op: ir.OpStructNew, Type: &ir.Ref{Named: "$go.complex128"},
			Args: []ir.Expr{
				&ir.Const{Op: ir.OpF64Const, F64: 0},
				&ir.Const{Op: ir.OpF64Const, F64: 0},
			},
		}
	case KindString:
		// Mutable holder so New(string).Elem().SetString works.
		g.ensureBoxString()
		return &ir.Instr{
			Op: ir.OpStructNew, Type: &ir.Ref{Named: "$go.box.string"},
			Args: []ir.Expr{g.stringConstExpr("")},
		}
	case KindStruct:
		st, wasmName := g.structShape(tr)
		if st == nil || wasmName == "" {
			return nil
		}
		g.ensureStructWasmType(wasmName, st)
		td := g.mod.LookupType(wasmName)
		if td == nil {
			return &ir.Instr{Op: ir.OpStructNewDefault, Type: &ir.Ref{Named: wasmName}}
		}
		return g.structZeroIR(td, &ir.Ref{Named: wasmName}, map[string]bool{})
	case KindArray:
		// Arrays are never nil in Go; SetZero/json-null must allocate a real
		// zero array (MergeNull / ReflectNew), not leave a null ref.
		arrName := g.arrayIRName(tr)
		if arrName == "" || tr.goType == nil {
			return nil
		}
		a, ok := tr.goType.Underlying().(*types.Array)
		if !ok {
			return nil
		}
		n := a.Len()
		if n < 0 {
			n = 0
		}
		aty := &ir.Ref{Named: arrName}
		if arrName == "$go.array.go.string" {
			return &ir.Instr{
				Op:   ir.OpArrayNew,
				Type: aty,
				Args: []ir.Expr{
					g.stringConstExpr(""),
					&ir.Const{Op: ir.OpI32Const, I64: n},
				},
			}
		}
		// array.new_default fills ref slots with null. Nested arrays/structs
		// need a fresh Go-zero per index (reflect.New([3][2]int) + Set).
		// Do not use isStruct here: it unwraps *T and would wrongly fill
		// [N]*Struct arrays (null elems are correct for pointers).
		elem := types.Unalias(a.Elem())
		_, elemIsStruct := elem.Underlying().(*types.Struct)
		if isArray(elem) || elemIsStruct {
			elemIR, err := mapTypeApprox(elem)
			if err == nil {
				fn := g.ensureZeroArrayFunc(arrName, elem, elemIR)
				return &ir.Instr{
					Op:   ir.OpCall,
					Func: fn,
					Args: []ir.Expr{&ir.Const{Op: ir.OpI32Const, I64: n}},
					Type: aty,
				}
			}
		}
		return &ir.Instr{
			Op:   ir.OpArrayNewDefault,
			Type: aty,
			Args: []ir.Expr{&ir.Const{Op: ir.OpI32Const, I64: n}},
		}
	case KindSlice:
		// Nil slice.
		_, sliceName := g.sliceElemIR(tr)
		if sliceName == "" {
			return &ir.Instr{Op: ir.OpRefNull, Type: anyT}
		}
		return &ir.Instr{Op: ir.OpRefNull, Type: &ir.Ref{Null: true, Named: sliceName}}
	case KindMap:
		return &ir.Instr{Op: ir.OpRefNull, Type: anyT}
	case KindPointer:
		return &ir.Instr{Op: ir.OpRefNull, Type: anyT}
	case KindInterface:
		return &ir.Instr{Op: ir.OpRefNull, Type: &ir.Ref{Null: true, Named: "$go.iface"}}
	}
	if tr.goType != nil {
		if _, ok := tr.goType.Underlying().(*types.Basic); ok {
			return nil
		}
	}
	return nil
}

// ensureZeroArrayFunc builds [n]T with a fresh Go-zero element in every slot.
// array.new(z, n) would alias one mutable nested array/struct across indices.
func (g *gen) ensureZeroArrayFunc(arrName string, elemGo types.Type, elemIR ir.Type) string {
	name := "$go.zeroArray." + strings.TrimPrefix(arrName, "$")
	if g.mod.LookupFunc(name) != nil {
		return name
	}
	aty := &ir.Ref{Named: arrName}
	nVar := &ir.Var{Name: "n", Typ: ir.TypeI32}
	aVar := &ir.Var{Name: "a", Typ: aty}
	iVar := &ir.Var{Name: "i", Typ: ir.TypeI32}
	mkZero := func() ir.Expr {
		if tr := g.types[TypeKey(elemGo)]; tr != nil {
			if z := g.zeroValueExpr(tr); z != nil {
				return z
			}
		}
		// Nested array without a typeRec yet: recurse via arrayIRName.
		if isArray(elemGo) {
			elemArrName := g.arrayIRName(&typeRec{goType: elemGo, kind: KindArray})
			if elemArrName != "" {
				if a, ok := elemGo.Underlying().(*types.Array); ok {
					en := a.Len()
					if en < 0 {
						en = 0
					}
					ie := types.Unalias(a.Elem())
					_, ieStruct := ie.Underlying().(*types.Struct)
					if isArray(ie) || ieStruct {
						innerIR, err := mapTypeApprox(ie)
						if err == nil {
							fn := g.ensureZeroArrayFunc(elemArrName, ie, innerIR)
							return &ir.Instr{
								Op:   ir.OpCall,
								Func: fn,
								Args: []ir.Expr{&ir.Const{Op: ir.OpI32Const, I64: en}},
								Type: &ir.Ref{Named: elemArrName},
							}
						}
					}
					return &ir.Instr{
						Op:   ir.OpArrayNewDefault,
						Type: &ir.Ref{Named: elemArrName},
						Args: []ir.Expr{&ir.Const{Op: ir.OpI32Const, I64: en}},
					}
				}
			}
		}
		if _, ok := types.Unalias(elemGo).Underlying().(*types.Struct); ok {
			if r, ok := elemIR.(*ir.Ref); ok && r.Named != "" {
				if td := g.mod.LookupType(r.Named); td != nil && td.Kind == ir.TypeStruct {
					return g.structZeroIR(td, r, map[string]bool{})
				}
			}
		}
		// Pointers / interfaces: typed null matching the array element type.
		if r, ok := elemIR.(*ir.Ref); ok {
			return &ir.Instr{Op: ir.OpRefNull, Type: r}
		}
		return &ir.Instr{Op: ir.OpRefNull, Type: elemIR}
	}
	loopL := "zeroArrL." + strings.TrimPrefix(arrName, "$")
	breakL := "zeroArrB." + strings.TrimPrefix(arrName, "$")
	body := &ir.Seq{Stmts: []ir.Stmt{
		&ir.VarDef{Var: aVar},
		&ir.VarDef{Var: iVar},
		&ir.Assign{Lhs: []ir.Dest{{Name: "a", Var: aVar}}, Rhs: &ir.Instr{
			Op:   ir.OpArrayNewDefault,
			Type: aty,
			Args: []ir.Expr{&ir.Name{Raw: "n", Var: nVar}},
		}},
		&ir.Assign{Lhs: []ir.Dest{{Name: "i", Var: iVar}}, Rhs: &ir.Const{Op: ir.OpI32Const, I64: 0}},
		&ir.Block{Name: breakL, Body: &ir.Loop{
			Name: loopL,
			Body: &ir.Seq{Stmts: []ir.Stmt{
				&ir.If{
					Cond: &ir.Instr{Op: ir.OpI32GeU, Args: []ir.Expr{
						&ir.Name{Raw: "i", Var: iVar},
						&ir.Name{Raw: "n", Var: nVar},
					}},
					Then: &ir.Seq{Stmts: []ir.Stmt{&ir.Br{Label: breakL}}},
				},
				&ir.ExprStmt{X: &ir.Instr{
					Op:   ir.OpArraySet,
					Type: aty,
					Args: []ir.Expr{
						&ir.Name{Raw: "a", Var: aVar},
						&ir.Name{Raw: "i", Var: iVar},
						mkZero(),
					},
				}},
				&ir.Assign{Lhs: []ir.Dest{{Name: "i", Var: iVar}}, Rhs: &ir.Instr{
					Op: ir.OpI32Add, Args: []ir.Expr{
						&ir.Name{Raw: "i", Var: iVar},
						&ir.Const{Op: ir.OpI32Const, I64: 1},
					},
				}},
				&ir.Br{Label: loopL},
			}},
		}},
		&ir.Return{Results: []ir.Expr{&ir.Name{Raw: "a", Var: aVar}}},
	}}
	g.mod.Funcs = append(g.mod.Funcs, &ir.Func{
		Name:    name,
		Params:  []*ir.Var{nVar},
		Results: []ir.Type{aty},
		Body:    body,
	})
	return name
}

func (g *gen) structZeroIR(td *ir.TypeDef, t ir.Type, seen map[string]bool) ir.Expr {
	if td == nil {
		// Prefer null over struct.new_default: many structs have non-defaultable
		// (ref $go.string) fields that Wasm rejects for new_default.
		return &ir.Instr{Op: ir.OpRefNull, Type: t}
	}
	if seen[td.Name] {
		// Cycle / self-pointer: null (same as lower.structZeroExpr).
		return &ir.Instr{Op: ir.OpRefNull, Type: t}
	}
	seen[td.Name] = true
	args := make([]ir.Expr, len(td.Fields))
	for i, f := range td.Fields {
		switch ft := f.Type.(type) {
		case *ir.NumType:
			switch ft {
			case ir.TypeI32:
				args[i] = &ir.Const{Op: ir.OpI32Const, I64: 0}
			case ir.TypeI64:
				args[i] = &ir.Const{Op: ir.OpI64Const, I64: 0}
			case ir.TypeF32:
				args[i] = &ir.Const{Op: ir.OpF32Const, F64: 0}
			case ir.TypeF64:
				args[i] = &ir.Const{Op: ir.OpF64Const, F64: 0}
			default:
				args[i] = &ir.Const{Op: ir.OpI32Const, I64: 0}
			}
		case *ir.Ref:
			if ft.Named == "$go.string" {
				args[i] = g.stringConstExpr("")
				continue
			}
			// Pointer fields and same-type fields are *T (null).
			if f.Ptr || (ft.Named != "" && ft.Named == td.Name) {
				args[i] = &ir.Instr{Op: ir.OpRefNull, Type: ft}
				continue
			}
			// Nested program structs only (not $go.string / boxes / runtime).
			if ntd := g.mod.LookupType(ft.Named); ntd != nil && ntd.Kind == ir.TypeStruct &&
				len(ft.Named) >= 11 && ft.Named[:11] == "$go.struct." {
				args[i] = g.structZeroIR(ntd, ft, seen)
				continue
			}
			// Fixed arrays ($go.bytes / $go.array.*): allocate empty/zero when Len set.
			if f.Len > 0 && (ft.Named == "$go.bytes" || ft.Named == "$go.i16s" ||
				(len(ft.Named) > 10 && ft.Named[:10] == "$go.array.")) {
				if ft.Named == "$go.array.go.string" {
					args[i] = &ir.Instr{
						Op:   ir.OpArrayNew,
						Type: &ir.Ref{Named: ft.Named},
						Args: []ir.Expr{
							g.stringConstExpr(""),
							&ir.Const{Op: ir.OpI32Const, I64: f.Len},
						},
					}
				} else {
					args[i] = &ir.Instr{
						Op:   ir.OpArrayNewDefault,
						Type: &ir.Ref{Named: ft.Named},
						Args: []ir.Expr{&ir.Const{Op: ir.OpI32Const, I64: f.Len}},
					}
				}
				continue
			}
			args[i] = &ir.Instr{Op: ir.OpRefNull, Type: ft}
		default:
			args[i] = &ir.Instr{Op: ir.OpRefNull, Type: f.Type}
		}
	}
	delete(seen, td.Name)
	return &ir.Instr{Op: ir.OpStructNew, Type: t, Args: args}
}
