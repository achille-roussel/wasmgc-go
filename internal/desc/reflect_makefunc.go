package desc

import (
	"go/types"

	"github.com/achille-roussel/wasmgc-go/internal/ir"
)

const (
	makeFuncClosVoid   = "$go.clos.makefunc.void"
	makeFuncWrapVoid   = "$go.makefunc.void"
	makeFuncClosUF0    = "$go.clos.makefunc.ufunc0"
	makeFuncWrapUF0    = "$go.makefunc.ufunc0"
	makeFuncClosBool0  = "$go.clos.makefunc.bool0"
	makeFuncWrapBool0  = "$go.makefunc.bool0"
	makeFuncClosIIB    = "$go.clos.makefunc.iintbool"
	makeFuncWrapIIB    = "$go.makefunc.iintbool"
	makeFuncClosPtrI   = "$go.clos.makefunc.ptrint"
	makeFuncWrapPtrI   = "$go.makefunc.ptrint"
	makeFuncClosAny0   = "$go.clos.makefunc.any0"
	makeFuncWrapAny0   = "$go.makefunc.any0"
	makeFuncImplTy     = "$go.struct.reflect.makeFuncImpl"
	makeFuncValueSlice = "$go.slice.go.struct.reflect.Value"
	makeFuncValueArr   = "$go.array.go.struct.reflect.Value"
	makeFuncValueTy    = "$go.struct.reflect.Value"
	makeFuncCbFuncTy   = "$go.func.makefunc.cb" // (clos, []Value) []Value
)

const closNamedTy = "$go.clos.named"

// fillFatPtrBaseIndex implements runtime.FatPtrBaseIndex: ref.test each
// $go.ptr.* shape and return (base, index, true). Used by reflect.Value.Pointer
// for synthetic %p addresses (fixedbugs/bug260).
func (g *gen) fillFatPtrBaseIndex() {
	name := "runtime.FatPtrBaseIndex"
	f := g.mod.LookupFunc(name)
	if f == nil || !emptyBody(f) {
		return
	}
	g.ensureFatPtrRefTypes()
	g.ensureFatPtrScalarTypes()
	anyT := &ir.Ref{Null: true, Heap: ir.HeapAny}
	data := &ir.Var{Name: "data", Typ: anyT}
	nullA := &ir.Instr{Op: ir.OpRefNull, Type: anyT}
	zero := &ir.Const{Op: ir.OpI32Const, I64: 0}
	one := &ir.Const{Op: ir.OpI32Const, I64: 1}
	fail := &ir.Seq{Stmts: []ir.Stmt{&ir.Return{Results: []ir.Expr{nullA, zero, zero}}}}

	var chain ir.Region = fail
	for _, kind := range []string{"ref", "f64", "f32", "i64", "i32"} {
		ptrTy := &ir.Ref{Named: "$go.ptr." + kind}
		p := &ir.Var{Name: "p_" + kind, Typ: ptrTy}
		chain = &ir.Seq{Stmts: []ir.Stmt{
			&ir.VarDef{Var: p},
			&ir.If{
				Cond: &ir.Instr{Op: ir.OpRefTest, Type: ptrTy, Args: []ir.Expr{&ir.Name{Raw: "data", Var: data}}},
				Then: &ir.Seq{Stmts: []ir.Stmt{
					&ir.Assign{Lhs: []ir.Dest{{Name: p.Name, Var: p}}, Rhs: &ir.Instr{
						Op: ir.OpRefCast, Type: ptrTy, Args: []ir.Expr{&ir.Name{Raw: "data", Var: data}},
					}},
					&ir.Return{Results: []ir.Expr{
						&ir.Instr{Op: ir.OpStructGet, Type: ptrTy, Field: "base", Args: []ir.Expr{&ir.Name{Raw: p.Name, Var: p}}},
						&ir.Instr{Op: ir.OpStructGet, Type: ptrTy, Field: "index", Args: []ir.Expr{&ir.Name{Raw: p.Name, Var: p}}},
						one,
					}},
				}},
				Else: chain,
			},
		}}
	}

	body := &ir.Seq{Stmts: []ir.Stmt{
		&ir.If{
			Cond: &ir.Instr{Op: ir.OpRefIsNull, Args: []ir.Expr{&ir.Name{Raw: "data", Var: data}}},
			Then: fail,
			Else: chain,
		},
		&ir.Unreachable{},
	}}
	g.replaceBody(name, []*ir.Var{data}, []ir.Type{anyT, ir.TypeI32, ir.TypeI32}, body)
}

// ensureFatPtrEqForMapKeys emits $go.fatPtrEq when a live map key type is a
// fat pointer or a struct/array that embeds one (map access uses iface.eq).
func (g *gen) ensureFatPtrEqForMapKeys() {
	for _, tr := range g.types {
		if tr == nil || tr.goType == nil {
			continue
		}
		m, ok := types.Unalias(tr.goType).Underlying().(*types.Map)
		if !ok {
			continue
		}
		if typeNeedsFatPtrEq(m.Key()) {
			g.ensureFatPtrEqFunc()
			return
		}
	}
}

func typeNeedsFatPtrEq(t types.Type) bool {
	t = types.Unalias(t)
	switch u := t.(type) {
	case *types.Pointer:
		return !isObjectPointerApprox(u)
	case *types.Struct:
		for i := 0; i < u.NumFields(); i++ {
			if u.Field(i).Name() == "_" {
				continue
			}
			if typeNeedsFatPtrEq(u.Field(i).Type()) {
				return true
			}
		}
	case *types.Array:
		return typeNeedsFatPtrEq(u.Elem())
	case *types.Named:
		return typeNeedsFatPtrEq(u.Underlying())
	}
	return false
}

// ensureFatPtrEqFunc emits $go.fatPtrEq(a, b) → i32. Fat $go.ptr.* values
// compare by base ref.eq ∧ index i32.eq (with both-null → 1); plain object
// pointers fall back to ref.eq. Used by iface.eq / map keys / struct fields.
func (g *gen) ensureFatPtrEqFunc() string {
	const name = "$go.fatPtrEq"
	if g.mod.LookupFunc(name) != nil {
		return name
	}
	g.ensureFatPtrRefTypes()
	g.ensureFatPtrScalarTypes()
	anyT := &ir.Ref{Null: true, Heap: ir.HeapAny}
	eqT := &ir.Ref{Null: true, Heap: ir.HeapEq}
	a := &ir.Var{Name: "a", Typ: anyT}
	b := &ir.Var{Name: "b", Typ: anyT}
	zero := &ir.Const{Op: ir.OpI32Const, I64: 0}
	one := &ir.Const{Op: ir.OpI32Const, I64: 1}
	refEq := &ir.Seq{Stmts: []ir.Stmt{
		&ir.Return{Results: []ir.Expr{&ir.Instr{Op: ir.OpRefEq, Args: []ir.Expr{
			&ir.Instr{Op: ir.OpRefCast, Type: eqT, Args: []ir.Expr{&ir.Name{Raw: "a", Var: a}}},
			&ir.Instr{Op: ir.OpRefCast, Type: eqT, Args: []ir.Expr{&ir.Name{Raw: "b", Var: b}}},
		}}}},
	}}
	// Both null → equal; either null → unequal; else try fat shapes then ref.eq.
	var chain ir.Region = refEq
	for _, kind := range []string{"ref", "f64", "f32", "i64", "i32"} {
		ptrTy := &ir.Ref{Named: "$go.ptr." + kind}
		pa := &ir.Var{Name: "pa_" + kind, Typ: ptrTy}
		pb := &ir.Var{Name: "pb_" + kind, Typ: ptrTy}
		fieldsEq := &ir.Instr{Op: ir.OpI32And, Args: []ir.Expr{
			&ir.Instr{Op: ir.OpRefEq, Args: []ir.Expr{
				&ir.Instr{Op: ir.OpRefCast, Type: eqT, Args: []ir.Expr{
					&ir.Instr{Op: ir.OpStructGet, Type: ptrTy, Field: "base", Args: []ir.Expr{&ir.Name{Raw: pa.Name, Var: pa}}},
				}},
				&ir.Instr{Op: ir.OpRefCast, Type: eqT, Args: []ir.Expr{
					&ir.Instr{Op: ir.OpStructGet, Type: ptrTy, Field: "base", Args: []ir.Expr{&ir.Name{Raw: pb.Name, Var: pb}}},
				}},
			}},
			&ir.Instr{Op: ir.OpI32Eq, Args: []ir.Expr{
				&ir.Instr{Op: ir.OpStructGet, Type: ptrTy, Field: "index", Args: []ir.Expr{&ir.Name{Raw: pa.Name, Var: pa}}},
				&ir.Instr{Op: ir.OpStructGet, Type: ptrTy, Field: "index", Args: []ir.Expr{&ir.Name{Raw: pb.Name, Var: pb}}},
			}},
		}}
		chain = &ir.Seq{Stmts: []ir.Stmt{
			&ir.VarDef{Var: pa},
			&ir.VarDef{Var: pb},
			&ir.If{
				Cond: &ir.Instr{Op: ir.OpRefTest, Type: ptrTy, Args: []ir.Expr{&ir.Name{Raw: "a", Var: a}}},
				Then: &ir.Seq{Stmts: []ir.Stmt{
					&ir.If{
						Cond: &ir.Instr{Op: ir.OpRefTest, Type: ptrTy, Args: []ir.Expr{&ir.Name{Raw: "b", Var: b}}},
						Then: &ir.Seq{Stmts: []ir.Stmt{
							&ir.Assign{Lhs: []ir.Dest{{Name: pa.Name, Var: pa}}, Rhs: &ir.Instr{
								Op: ir.OpRefCast, Type: ptrTy, Args: []ir.Expr{&ir.Name{Raw: "a", Var: a}},
							}},
							&ir.Assign{Lhs: []ir.Dest{{Name: pb.Name, Var: pb}}, Rhs: &ir.Instr{
								Op: ir.OpRefCast, Type: ptrTy, Args: []ir.Expr{&ir.Name{Raw: "b", Var: b}},
							}},
							&ir.Return{Results: []ir.Expr{fieldsEq}},
						}},
						Else: &ir.Seq{Stmts: []ir.Stmt{
							&ir.Return{Results: []ir.Expr{zero}},
						}},
					},
				}},
				Else: chain,
			},
		}}
	}
	body := &ir.Seq{Stmts: []ir.Stmt{
		&ir.If{
			Cond: &ir.Instr{Op: ir.OpRefIsNull, Args: []ir.Expr{&ir.Name{Raw: "a", Var: a}}},
			Then: &ir.Seq{Stmts: []ir.Stmt{
				&ir.Return{Results: []ir.Expr{&ir.Instr{Op: ir.OpRefIsNull, Args: []ir.Expr{&ir.Name{Raw: "b", Var: b}}}}},
			}},
			Else: &ir.Seq{Stmts: []ir.Stmt{
				&ir.If{
					Cond: &ir.Instr{Op: ir.OpRefIsNull, Args: []ir.Expr{&ir.Name{Raw: "b", Var: b}}},
					Then: &ir.Seq{Stmts: []ir.Stmt{&ir.Return{Results: []ir.Expr{zero}}}},
					Else: chain,
				},
			}},
		},
		&ir.Return{Results: []ir.Expr{one}}, // unreachable; keeps validate happy
	}}
	g.mod.Funcs = append(g.mod.Funcs, &ir.Func{
		Name:    name,
		Params:  []*ir.Var{a, b},
		Results: []ir.Type{ir.TypeI32},
		Body:    body,
	})
	return name
}

// fillClosFuncPC implements runtime.ClosFuncPC: cast clos to $go.clos.named
// and return its pc field (issue58300). Returns 0 when the named type is
// absent or the value is not a named top-level func clos.
func (g *gen) fillClosFuncPC() {
	name := "runtime.ClosFuncPC"
	if g.mod.LookupFunc(name) == nil {
		return
	}
	anyT := &ir.Ref{Null: true, Heap: ir.HeapAny}
	clos := &ir.Var{Name: "clos", Typ: anyT}
	zero := &ir.Const{Op: ir.OpI32Const, I64: 0}
	if g.mod.LookupType(closNamedTy) == nil {
		g.replaceBody(name, []*ir.Var{clos}, []ir.Type{ir.TypeI32}, &ir.Seq{Stmts: []ir.Stmt{
			&ir.Return{Results: []ir.Expr{zero}},
		}})
		return
	}
	namedT := &ir.Ref{Null: true, Named: closNamedTy}
	n := &ir.Var{Name: "n", Typ: namedT}
	body := &ir.Seq{Stmts: []ir.Stmt{
		&ir.VarDef{Var: n},
		&ir.If{
			Cond: &ir.Instr{Op: ir.OpRefIsNull, Args: []ir.Expr{&ir.Name{Raw: "clos", Var: clos}}},
			Then: &ir.Seq{Stmts: []ir.Stmt{&ir.Return{Results: []ir.Expr{zero}}}},
		},
		// ref.test / cast: if not named clos, return 0.
		&ir.If{
			Cond: &ir.Instr{Op: ir.OpRefTest, Type: namedT, Args: []ir.Expr{&ir.Name{Raw: "clos", Var: clos}}},
			Then: &ir.Seq{Stmts: []ir.Stmt{
				&ir.Assign{Lhs: []ir.Dest{{Name: "n", Var: n}}, Rhs: &ir.Instr{
					Op: ir.OpRefCast, Type: namedT,
					Args: []ir.Expr{&ir.Name{Raw: "clos", Var: clos}},
				}},
				&ir.Return{Results: []ir.Expr{&ir.Instr{
					Op: ir.OpStructGet, Type: namedT, Field: "pc",
					Args: []ir.Expr{&ir.Name{Raw: "n", Var: n}},
				}}},
			}},
			Else: &ir.Seq{Stmts: []ir.Stmt{&ir.Return{Results: []ir.Expr{zero}}}},
		},
	}}
	g.replaceBody(name, []*ir.Var{clos}, []ir.Type{ir.TypeI32}, body)
}

// fillReflectMakeFuncHelpers implements runtime.ReflectMakeFuncClos so
// MakeFunc(...).Interface().(func…) yields a real $go.clos trampoline.
// Trampolines are raw IR (no clearRecoverOk) so deferred MakeFunc values
// preserve recoverOk for the user callback (recover.go test15).
func (g *gen) fillReflectMakeFuncHelpers() error {
	name := "runtime.ReflectMakeFuncClos"
	if g.mod.LookupFunc(name) == nil {
		return nil
	}
	if g.mod.LookupType(makeFuncImplTy) == nil {
		// reflect.MakeFunc not linked into this module.
		g.replaceBody(name, []*ir.Var{
			{Name: "t", Typ: &ir.Ref{Null: true, Named: "$go.type"}},
			{Name: "impl", Typ: &ir.Ref{Null: true, Heap: ir.HeapAny}},
		}, []ir.Type{&ir.Ref{Null: true, Heap: ir.HeapAny}}, &ir.Seq{Stmts: []ir.Stmt{
			&ir.Return{Results: []ir.Expr{&ir.Instr{Op: ir.OpRefNull, Type: &ir.Ref{Null: true, Heap: ir.HeapAny}}}},
		}})
		return nil
	}
	g.ensureClosBase()
	g.ensureMakeFuncCbFuncType()
	g.ensureMakeFuncVoidTrampoline()
	g.ensureMakeFuncUFunc0Trampoline()
	g.ensureMakeFuncBool0Trampoline()
	g.ensureMakeFuncIIBTrampoline()
	g.ensureMakeFuncPtrIntTrampoline()
	g.ensureMakeFuncAny0Trampoline()

	typeTy := &ir.Ref{Null: true, Named: "$go.type"}
	anyT := &ir.Ref{Null: true, Heap: ir.HeapAny}
	t := &ir.Var{Name: "t", Typ: typeTy}
	impl := &ir.Var{Name: "impl", Typ: anyT}
	idV := &ir.Var{Name: "id", Typ: ir.TypeI32}
	nullA := &ir.Instr{Op: ir.OpRefNull, Type: anyT}

	var voidIDs, uf0IDs, bool0IDs, iibIDs, ptrIntIDs, any0IDs []int32
	for _, tr := range g.types {
		if tr == nil || tr.id < 0 || tr.kind != KindFunc || tr.goType == nil {
			continue
		}
		sig, ok := tr.goType.Underlying().(*types.Signature)
		if !ok {
			continue
		}
		switch {
		case sig.Params().Len() == 0 && sig.Results().Len() == 0:
			voidIDs = append(voidIDs, tr.id)
		case sig.Params().Len() == 0 && sig.Results().Len() == 1 && isBasicKind(sig.Results().At(0).Type(), types.Bool):
			bool0IDs = append(bool0IDs, tr.id)
		case sig.Params().Len() == 0 && sig.Results().Len() == 1 && isIfaceResult(sig.Results().At(0).Type()):
			// func() interface{} (issue39541) and func() error (issue28748)
			any0IDs = append(any0IDs, tr.id)
		case sig.Params().Len() == 1 && sig.Results().Len() == 0:
			p0t := sig.Params().At(0).Type().Underlying()
			if p0, ok := p0t.(*types.Signature); ok && p0.Params().Len() == 0 && p0.Results().Len() == 0 {
				uf0IDs = append(uf0IDs, tr.id)
			} else if pt, ok := p0t.(*types.Pointer); ok && isBasicKind(pt.Elem(), types.Int) {
				// issue25897a: MakeFunc(func(*int)).Interface().(func(*int))
				ptrIntIDs = append(ptrIntIDs, tr.id)
			}
		case sig.Params().Len() == 2 && sig.Results().Len() == 1 &&
			isBasicKind(sig.Params().At(0).Type(), types.Int) &&
			isBasicKind(sig.Params().At(1).Type(), types.Int) &&
			isBasicKind(sig.Results().At(0).Type(), types.Bool):
			iibIDs = append(iibIDs, tr.id)
		}
	}

	retClos := func(closName, wrap string) ir.Stmt {
		clos := &ir.Instr{
			Op:   ir.OpStructNew,
			Type: &ir.Ref{Named: closName},
			Args: []ir.Expr{
				&ir.Instr{Op: ir.OpRefFunc, Func: wrap},
				&ir.Instr{Op: ir.OpRefCast, Type: &ir.Ref{Null: true, Named: makeFuncImplTy}, Args: []ir.Expr{
					&ir.Name{Raw: "impl", Var: impl},
				}},
			},
		}
		cast := &ir.Instr{Op: ir.OpRefCast, Type: &ir.Ref{Named: "$go.clos"}, Args: []ir.Expr{clos}}
		return &ir.Return{Results: []ir.Expr{
			&ir.Instr{Op: ir.OpRefCast, Type: anyT, Args: []ir.Expr{cast}},
		}}
	}

	chain := ir.Stmt(&ir.Return{Results: []ir.Expr{nullA}})
	prependIDs := func(ids []int32, closName, wrap string) {
		for i := len(ids) - 1; i >= 0; i-- {
			id := ids[i]
			chain = &ir.If{
				Cond: &ir.Instr{Op: ir.OpI32Eq, Args: []ir.Expr{
					&ir.Name{Raw: "id", Var: idV},
					&ir.Const{Op: ir.OpI32Const, I64: int64(id)},
				}},
				Then: &ir.Seq{Stmts: []ir.Stmt{retClos(closName, wrap)}},
				Else: &ir.Seq{Stmts: []ir.Stmt{chain}},
			}
		}
	}
	prependIDs(iibIDs, makeFuncClosIIB, makeFuncWrapIIB)
	prependIDs(bool0IDs, makeFuncClosBool0, makeFuncWrapBool0)
	prependIDs(any0IDs, makeFuncClosAny0, makeFuncWrapAny0)
	prependIDs(ptrIntIDs, makeFuncClosPtrI, makeFuncWrapPtrI)
	prependIDs(uf0IDs, makeFuncClosUF0, makeFuncWrapUF0)
	prependIDs(voidIDs, makeFuncClosVoid, makeFuncWrapVoid)

	body := &ir.Seq{Stmts: []ir.Stmt{
		&ir.VarDef{Var: idV},
		&ir.If{
			Cond: &ir.Instr{Op: ir.OpRefIsNull, Args: []ir.Expr{&ir.Name{Raw: "t", Var: t}}},
			Then: &ir.Seq{Stmts: []ir.Stmt{&ir.Return{Results: []ir.Expr{nullA}}}},
			Else: &ir.Seq{Stmts: []ir.Stmt{
				&ir.If{
					Cond: &ir.Instr{Op: ir.OpRefIsNull, Args: []ir.Expr{&ir.Name{Raw: "impl", Var: impl}}},
					Then: &ir.Seq{Stmts: []ir.Stmt{&ir.Return{Results: []ir.Expr{nullA}}}},
					Else: &ir.Seq{Stmts: []ir.Stmt{
						&ir.Assign{Lhs: []ir.Dest{{Name: "id", Var: idV}}, Rhs: &ir.Instr{
							Op: ir.OpStructGet, Type: &ir.Ref{Named: "$go.type"}, Field: "id",
							Args: []ir.Expr{&ir.Name{Raw: "t", Var: t}},
						}},
						chain,
					}},
				},
			}},
		},
		&ir.Unreachable{},
	}}
	g.replaceBody(name, []*ir.Var{t, impl}, []ir.Type{anyT}, body)
	return nil
}

func (g *gen) ensureMakeFuncCbFuncType() {
	if g.mod.LookupType(makeFuncCbFuncTy) != nil {
		return
	}
	// Ensure []Value exists (reflect is linked if MakeFunc is).
	sliceTy := &ir.Ref{Null: true, Named: makeFuncValueSlice}
	g.mod.InternType(&ir.TypeDef{
		Name: makeFuncCbFuncTy,
		Kind: ir.TypeFunc,
		Params: []ir.Type{
			&ir.Ref{Named: "$go.clos"},
			sliceTy,
		},
		Results: []ir.Type{sliceTy},
	})
}

func (g *gen) ensureMakeFuncVoidTrampoline() {
	g.ensureClosBase()
	if g.mod.LookupType(makeFuncClosVoid) == nil {
		g.mod.InternType(&ir.TypeDef{
			Name:  makeFuncClosVoid,
			Kind:  ir.TypeStruct,
			Super: "$go.clos",
			Fields: []ir.Field{
				{Name: "fn", Type: &ir.Ref{Null: true, Heap: ir.HeapFunc}},
				{Name: "impl", Type: &ir.Ref{Null: true, Named: makeFuncImplTy}},
			},
		})
	}
	if g.mod.LookupFunc(makeFuncWrapVoid) != nil {
		return
	}
	closParam := &ir.Var{Name: "clos", Typ: &ir.Ref{Named: "$go.clos"}}
	body := g.makeFuncCallBody(closParam, nil)
	g.mod.Funcs = append(g.mod.Funcs, &ir.Func{
		Name:    makeFuncWrapVoid,
		Params:  []*ir.Var{closParam},
		Results: nil,
		Body:    body,
	})
}

func (g *gen) ensureMakeFuncUFunc0Trampoline() {
	g.ensureClosBase()
	if g.mod.LookupType(makeFuncClosUF0) == nil {
		g.mod.InternType(&ir.TypeDef{
			Name:  makeFuncClosUF0,
			Kind:  ir.TypeStruct,
			Super: "$go.clos",
			Fields: []ir.Field{
				{Name: "fn", Type: &ir.Ref{Null: true, Heap: ir.HeapFunc}},
				{Name: "impl", Type: &ir.Ref{Null: true, Named: makeFuncImplTy}},
			},
		})
	}
	if g.mod.LookupFunc(makeFuncWrapUF0) != nil {
		return
	}
	closParam := &ir.Var{Name: "clos", Typ: &ir.Ref{Named: "$go.clos"}}
	argParam := &ir.Var{Name: "arg", Typ: &ir.Ref{Null: true, Named: "$go.clos"}}
	body := g.makeFuncCallBody(closParam, argParam)
	g.mod.Funcs = append(g.mod.Funcs, &ir.Func{
		Name:    makeFuncWrapUF0,
		Params:  []*ir.Var{closParam, argParam},
		Results: nil,
		Body:    body,
	})
}

func isBasicKind(t types.Type, k types.BasicKind) bool {
	b, ok := t.Underlying().(*types.Basic)
	return ok && b.Kind() == k
}

func isIfaceResult(t types.Type) bool {
	_, ok := t.Underlying().(*types.Interface)
	return ok
}

func (g *gen) ensureMakeFuncAny0Trampoline() {
	g.ensureClosBase()
	if g.mod.LookupType(makeFuncClosAny0) == nil {
		g.mod.InternType(&ir.TypeDef{
			Name:  makeFuncClosAny0,
			Kind:  ir.TypeStruct,
			Super: "$go.clos",
			Fields: []ir.Field{
				{Name: "fn", Type: &ir.Ref{Null: true, Heap: ir.HeapFunc}},
				{Name: "impl", Type: &ir.Ref{Null: true, Named: makeFuncImplTy}},
			},
		})
	}
	if g.mod.LookupFunc(makeFuncWrapAny0) != nil {
		return
	}
	// Delegate to reflect.makeFuncCallAny so we reuse Value.Interface.
	closParam := &ir.Var{Name: "clos", Typ: &ir.Ref{Named: "$go.clos"}}
	typed := &ir.Var{Name: "typed", Typ: &ir.Ref{Named: makeFuncClosAny0}}
	implV := &ir.Var{Name: "impl", Typ: &ir.Ref{Null: true, Named: makeFuncImplTy}}
	ifaceTy := &ir.Ref{Null: true, Named: "$go.iface"}
	body := &ir.Seq{Stmts: []ir.Stmt{
		&ir.VarDef{Var: typed},
		&ir.VarDef{Var: implV},
		&ir.Assign{Lhs: []ir.Dest{{Name: "typed", Var: typed}}, Rhs: &ir.Instr{
			Op: ir.OpRefCast, Type: &ir.Ref{Named: makeFuncClosAny0},
			Args: []ir.Expr{&ir.Name{Raw: closParam.Name, Var: closParam}},
		}},
		&ir.Assign{Lhs: []ir.Dest{{Name: "impl", Var: implV}}, Rhs: &ir.Instr{
			Op: ir.OpStructGet, Type: &ir.Ref{Named: makeFuncClosAny0}, Field: "impl",
			Args: []ir.Expr{&ir.Name{Raw: "typed", Var: typed}},
		}},
		&ir.Return{Results: []ir.Expr{&ir.Instr{
			Op: ir.OpCall, Func: "reflect.makeFuncCallAny",
			Args: []ir.Expr{&ir.Name{Raw: "impl", Var: implV}},
		}}},
	}}
	g.mod.Funcs = append(g.mod.Funcs, &ir.Func{
		Name:    makeFuncWrapAny0,
		Params:  []*ir.Var{closParam},
		Results: []ir.Type{ifaceTy},
		Body:    body,
	})
}

func (g *gen) ensureMakeFuncBool0Trampoline() {
	g.ensureClosBase()
	if g.mod.LookupType(makeFuncClosBool0) == nil {
		g.mod.InternType(&ir.TypeDef{
			Name:  makeFuncClosBool0,
			Kind:  ir.TypeStruct,
			Super: "$go.clos",
			Fields: []ir.Field{
				{Name: "fn", Type: &ir.Ref{Null: true, Heap: ir.HeapFunc}},
				{Name: "impl", Type: &ir.Ref{Null: true, Named: makeFuncImplTy}},
			},
		})
	}
	if g.mod.LookupFunc(makeFuncWrapBool0) != nil {
		return
	}
	closParam := &ir.Var{Name: "clos", Typ: &ir.Ref{Named: "$go.clos"}}
	body := g.makeFuncCallBodyBool(closParam, nil, nil)
	g.mod.Funcs = append(g.mod.Funcs, &ir.Func{
		Name:    makeFuncWrapBool0,
		Params:  []*ir.Var{closParam},
		Results: []ir.Type{ir.TypeI32},
		Body:    body,
	})
}

func (g *gen) ensureMakeFuncIIBTrampoline() {
	g.ensureClosBase()
	if g.mod.LookupType(makeFuncClosIIB) == nil {
		g.mod.InternType(&ir.TypeDef{
			Name:  makeFuncClosIIB,
			Kind:  ir.TypeStruct,
			Super: "$go.clos",
			Fields: []ir.Field{
				{Name: "fn", Type: &ir.Ref{Null: true, Heap: ir.HeapFunc}},
				{Name: "impl", Type: &ir.Ref{Null: true, Named: makeFuncImplTy}},
			},
		})
	}
	if g.mod.LookupFunc(makeFuncWrapIIB) != nil {
		return
	}
	closParam := &ir.Var{Name: "clos", Typ: &ir.Ref{Named: "$go.clos"}}
	iParam := &ir.Var{Name: "i", Typ: ir.TypeI32}
	jParam := &ir.Var{Name: "j", Typ: ir.TypeI32}
	body := g.makeFuncCallBodyBool(closParam, iParam, jParam)
	g.mod.Funcs = append(g.mod.Funcs, &ir.Func{
		Name:    makeFuncWrapIIB,
		Params:  []*ir.Var{closParam, iParam, jParam},
		Results: []ir.Type{ir.TypeI32},
		Body:    body,
	})
}

func (g *gen) ensureMakeFuncPtrIntTrampoline() {
	g.ensureClosBase()
	ptrTy := &ir.Ref{Null: true, Named: "$go.ptr.i32"}
	if g.mod.LookupType("$go.ptr.i32") == nil {
		g.mod.InternType(&ir.TypeDef{
			Name:   "$go.ptr.i32",
			Kind:   ir.TypeStruct,
			Super:  "$go.object",
			Fields: []ir.Field{{Name: "val", Type: ir.TypeI32, Mut: true}},
		})
	}
	if g.mod.LookupType(makeFuncClosPtrI) == nil {
		g.mod.InternType(&ir.TypeDef{
			Name:  makeFuncClosPtrI,
			Kind:  ir.TypeStruct,
			Super: "$go.clos",
			Fields: []ir.Field{
				{Name: "fn", Type: &ir.Ref{Null: true, Heap: ir.HeapFunc}},
				{Name: "impl", Type: &ir.Ref{Null: true, Named: makeFuncImplTy}},
			},
		})
	}
	if g.mod.LookupFunc(makeFuncWrapPtrI) != nil {
		return
	}
	closParam := &ir.Var{Name: "clos", Typ: &ir.Ref{Named: "$go.clos"}}
	argParam := &ir.Var{Name: "arg", Typ: ptrTy}
	body := g.makeFuncCallBody(closParam, argParam)
	g.mod.Funcs = append(g.mod.Funcs, &ir.Func{
		Name:    makeFuncWrapPtrI,
		Params:  []*ir.Var{closParam, argParam},
		Results: nil,
		Body:    body,
	})
}

// makeFuncCallBodyBool invokes impl.fn with 0 or 2 int args and returns
// results[0] as i32 bool (issue52788a / issue57184).
func (g *gen) makeFuncCallBodyBool(closParam, iParam, jParam *ir.Var) ir.Region {
	implTy := &ir.Ref{Null: true, Named: makeFuncImplTy}
	sliceTy := &ir.Ref{Null: true, Named: makeFuncValueSlice}
	closBase := &ir.Ref{Named: "$go.clos"}
	typed := &ir.Var{Name: "typed", Typ: &ir.Ref{Named: makeFuncClosVoid}}
	implV := &ir.Var{Name: "impl", Typ: implTy}
	fnV := &ir.Var{Name: "fn", Typ: &ir.Ref{Null: true, Named: "$go.clos"}}
	argsV := &ir.Var{Name: "args", Typ: sliceTy}
	outsV := &ir.Var{Name: "outs", Typ: sliceTy}

	stmts := []ir.Stmt{
		&ir.VarDef{Var: typed},
		&ir.VarDef{Var: implV},
		&ir.VarDef{Var: fnV},
		&ir.VarDef{Var: argsV},
		&ir.VarDef{Var: outsV},
		&ir.Assign{Lhs: []ir.Dest{{Name: "typed", Var: typed}}, Rhs: &ir.Instr{
			Op: ir.OpRefCast, Type: &ir.Ref{Named: makeFuncClosVoid},
			Args: []ir.Expr{&ir.Name{Raw: closParam.Name, Var: closParam}},
		}},
		&ir.Assign{Lhs: []ir.Dest{{Name: "impl", Var: implV}}, Rhs: &ir.Instr{
			Op: ir.OpStructGet, Type: &ir.Ref{Named: makeFuncClosVoid}, Field: "impl",
			Args: []ir.Expr{&ir.Name{Raw: "typed", Var: typed}},
		}},
		&ir.Assign{Lhs: []ir.Dest{{Name: "fn", Var: fnV}}, Rhs: &ir.Instr{
			Op: ir.OpStructGet, Type: implTy, Field: "fn",
			Args: []ir.Expr{&ir.Instr{Op: ir.OpRefAsNonNull, Args: []ir.Expr{&ir.Name{Raw: "impl", Var: implV}}}},
		}},
	}
	if iParam == nil {
		stmts = append(stmts, &ir.Assign{Lhs: []ir.Dest{{Name: "args", Var: argsV}}, Rhs: g.nilValueSlice()})
	} else {
		stmts = append(stmts, g.twoIntValueSlice(iParam, jParam, argsV)...)
	}

	fnNN := &ir.Instr{Op: ir.OpRefAsNonNull, Args: []ir.Expr{&ir.Name{Raw: "fn", Var: fnV}}}
	fnField := &ir.Instr{
		Op: ir.OpStructGet, Type: closBase, Field: "fn",
		Args: []ir.Expr{fnNN},
	}
	castFn := &ir.Instr{Op: ir.OpRefCast, Type: &ir.Ref{Named: makeFuncCbFuncTy}, Args: []ir.Expr{fnField}}
	call := &ir.Instr{
		Op:   ir.OpCallRef,
		Type: &ir.Ref{Named: makeFuncCbFuncTy},
		Args: []ir.Expr{
			fnNN,
			&ir.Name{Raw: "args", Var: argsV},
			castFn,
		},
	}
	stmts = append(stmts,
		&ir.Assign{Lhs: []ir.Dest{{Name: "outs", Var: outsV}}, Rhs: call},
	)
	stmts = append(stmts, g.boolFromValueSlice(outsV)...)
	return &ir.Seq{Stmts: stmts}
}

// makeFuncCallBody loads impl.fn and call_refs it with []Value{arg?} (nil if arg is nil).
func (g *gen) makeFuncCallBody(closParam, argParam *ir.Var) ir.Region {
	implTy := &ir.Ref{Null: true, Named: makeFuncImplTy}
	sliceTy := &ir.Ref{Null: true, Named: makeFuncValueSlice}
	closBase := &ir.Ref{Named: "$go.clos"}
	typed := &ir.Var{Name: "typed", Typ: &ir.Ref{Named: makeFuncClosVoid}}
	// Use void clos layout for both (same fields); cast from $go.clos.
	implV := &ir.Var{Name: "impl", Typ: implTy}
	fnV := &ir.Var{Name: "fn", Typ: &ir.Ref{Null: true, Named: "$go.clos"}}
	argsV := &ir.Var{Name: "args", Typ: sliceTy}

	stmts := []ir.Stmt{
		&ir.VarDef{Var: typed},
		&ir.VarDef{Var: implV},
		&ir.VarDef{Var: fnV},
		&ir.VarDef{Var: argsV},
		&ir.Assign{Lhs: []ir.Dest{{Name: "typed", Var: typed}}, Rhs: &ir.Instr{
			Op: ir.OpRefCast, Type: &ir.Ref{Named: makeFuncClosVoid},
			Args: []ir.Expr{&ir.Name{Raw: closParam.Name, Var: closParam}},
		}},
		&ir.Assign{Lhs: []ir.Dest{{Name: "impl", Var: implV}}, Rhs: &ir.Instr{
			Op: ir.OpStructGet, Type: &ir.Ref{Named: makeFuncClosVoid}, Field: "impl",
			Args: []ir.Expr{&ir.Name{Raw: "typed", Var: typed}},
		}},
		&ir.Assign{Lhs: []ir.Dest{{Name: "fn", Var: fnV}}, Rhs: &ir.Instr{
			Op: ir.OpStructGet, Type: implTy, Field: "fn",
			Args: []ir.Expr{&ir.Instr{Op: ir.OpRefAsNonNull, Args: []ir.Expr{&ir.Name{Raw: "impl", Var: implV}}}},
		}},
	}

	// args = nil slice or one-element slice of Value{data: arg}.
	if argParam == nil {
		stmts = append(stmts, &ir.Assign{Lhs: []ir.Dest{{Name: "args", Var: argsV}}, Rhs: g.nilValueSlice()})
	} else {
		stmts = append(stmts, g.oneValueSlice(argParam, argsV)...)
	}

	fnNN := &ir.Instr{Op: ir.OpRefAsNonNull, Args: []ir.Expr{&ir.Name{Raw: "fn", Var: fnV}}}
	fnField := &ir.Instr{
		Op: ir.OpStructGet, Type: closBase, Field: "fn",
		Args: []ir.Expr{fnNN},
	}
	castFn := &ir.Instr{Op: ir.OpRefCast, Type: &ir.Ref{Named: makeFuncCbFuncTy}, Args: []ir.Expr{fnField}}
	call := &ir.Instr{
		Op:   ir.OpCallRef,
		Type: &ir.Ref{Named: makeFuncCbFuncTy},
		Args: []ir.Expr{
			fnNN,
			&ir.Name{Raw: "args", Var: argsV},
			castFn,
		},
	}
	stmts = append(stmts,
		&ir.ExprStmt{X: &ir.Instr{Op: ir.OpDrop, Args: []ir.Expr{call}}},
		&ir.Return{},
	)
	return &ir.Seq{Stmts: stmts}
}

func (g *gen) nilValueSlice() ir.Expr {
	sliceTy := &ir.Ref{Null: true, Named: makeFuncValueSlice}
	arrTy := &ir.Ref{Named: makeFuncValueArr}
	// Ensure array type exists.
	if g.mod.LookupType(makeFuncValueArr) == nil {
		g.mod.InternType(&ir.TypeDef{
			Name: makeFuncValueArr,
			Kind: ir.TypeArray,
			Elem: &ir.Ref{Null: true, Named: makeFuncValueTy},
		})
	}
	if g.mod.LookupType(makeFuncValueSlice) == nil {
		g.mod.InternType(&ir.TypeDef{
			Name:  makeFuncValueSlice,
			Kind:  ir.TypeStruct,
			Super: "$go.object",
			Fields: []ir.Field{
				{Name: "data", Type: &ir.Ref{Named: makeFuncValueArr}, Mut: true},
				{Name: "off", Type: ir.TypeI32, Mut: true},
				{Name: "len", Type: ir.TypeI32, Mut: true},
				{Name: "cap", Type: ir.TypeI32, Mut: true},
			},
		})
	}
	empty := &ir.Instr{
		Op: ir.OpRefAsNonNull,
		Args: []ir.Expr{
			&ir.Instr{Op: ir.OpArrayNewDefault, Type: arrTy, Args: []ir.Expr{
				&ir.Const{Op: ir.OpI32Const, I64: 0},
			}},
		},
	}
	return &ir.Instr{
		Op: ir.OpStructNew, Type: sliceTy,
		Args: []ir.Expr{
			empty,
			&ir.Const{Op: ir.OpI32Const, I64: 0},
			&ir.Const{Op: ir.OpI32Const, I64: 0},
			&ir.Const{Op: ir.OpI32Const, I64: 0},
		},
	}
}

func (g *gen) twoIntValueSlice(iParam, jParam, dst *ir.Var) []ir.Stmt {
	_ = g.nilValueSlice()
	sliceTy := &ir.Ref{Null: true, Named: makeFuncValueSlice}
	arrTy := &ir.Ref{Named: makeFuncValueArr}
	valTy := &ir.Ref{Null: true, Named: makeFuncValueTy}
	rtypeTy := &ir.Ref{Null: true, Named: "$go.struct.reflect.rtype"}
	arrV := &ir.Var{Name: "arr", Typ: arrTy}
	rtV := &ir.Var{Name: "rt", Typ: rtypeTy}
	val0 := &ir.Var{Name: "val0", Typ: valTy}
	val1 := &ir.Var{Name: "val1", Typ: valTy}
	goTyName := "$go.type.int"
	var goTy ir.Expr = &ir.Instr{Op: ir.OpRefNull, Type: &ir.Ref{Null: true, Named: "$go.type"}}
	if g.mod.LookupGlobal(goTyName) != nil {
		goTy = &ir.Instr{Op: ir.OpGlobalGet, Global: goTyName}
	}
	rtypeNew := &ir.Instr{
		Op: ir.OpStructNew, Type: rtypeTy,
		Args: []ir.Expr{
			goTy,
			&ir.Const{Op: ir.OpI32Const, I64: 2}, // reflect.Int
			g.emptyString(),
		},
	}
	boxI := func(p *ir.Var) ir.Expr {
		return &ir.Instr{Op: ir.OpRefCast, Type: &ir.Ref{Null: true, Heap: ir.HeapAny}, Args: []ir.Expr{
			&ir.Instr{Op: ir.OpStructNew, Type: &ir.Ref{Named: "$go.box.i32"}, Args: []ir.Expr{
				&ir.Name{Raw: p.Name, Var: p},
			}},
		}}
	}
	return []ir.Stmt{
		&ir.VarDef{Var: arrV},
		&ir.VarDef{Var: rtV},
		&ir.VarDef{Var: val0},
		&ir.VarDef{Var: val1},
		&ir.Assign{Lhs: []ir.Dest{{Name: "rt", Var: rtV}}, Rhs: rtypeNew},
		&ir.Assign{Lhs: []ir.Dest{{Name: "arr", Var: arrV}}, Rhs: &ir.Instr{
			Op: ir.OpArrayNewDefault, Type: arrTy, Args: []ir.Expr{&ir.Const{Op: ir.OpI32Const, I64: 2}},
		}},
		&ir.Assign{Lhs: []ir.Dest{{Name: "val0", Var: val0}}, Rhs: &ir.Instr{
			Op: ir.OpStructNew, Type: valTy, Args: g.makeFuncValueFields(&ir.Name{Raw: "rt", Var: rtV}, boxI(iParam)),
		}},
		&ir.Assign{Lhs: []ir.Dest{{Name: "val1", Var: val1}}, Rhs: &ir.Instr{
			Op: ir.OpStructNew, Type: valTy, Args: g.makeFuncValueFields(&ir.Name{Raw: "rt", Var: rtV}, boxI(jParam)),
		}},
		&ir.ExprStmt{X: &ir.Instr{
			Op: ir.OpArraySet, Type: arrTy,
			Args: []ir.Expr{
				&ir.Name{Raw: "arr", Var: arrV},
				&ir.Const{Op: ir.OpI32Const, I64: 0},
				&ir.Name{Raw: "val0", Var: val0},
			},
		}},
		&ir.ExprStmt{X: &ir.Instr{
			Op: ir.OpArraySet, Type: arrTy,
			Args: []ir.Expr{
				&ir.Name{Raw: "arr", Var: arrV},
				&ir.Const{Op: ir.OpI32Const, I64: 1},
				&ir.Name{Raw: "val1", Var: val1},
			},
		}},
		&ir.Assign{Lhs: []ir.Dest{{Name: dst.Name, Var: dst}}, Rhs: &ir.Instr{
			Op: ir.OpStructNew, Type: sliceTy,
			Args: []ir.Expr{
				&ir.Instr{Op: ir.OpRefAsNonNull, Args: []ir.Expr{&ir.Name{Raw: "arr", Var: arrV}}},
				&ir.Const{Op: ir.OpI32Const, I64: 0},
				&ir.Const{Op: ir.OpI32Const, I64: 2},
				&ir.Const{Op: ir.OpI32Const, I64: 2},
			},
		}},
	}
}

// boolFromValueSlice returns results[0].Bool() as i32 (0 if empty/nil).
func (g *gen) boolFromValueSlice(outs *ir.Var) []ir.Stmt {
	_ = g.nilValueSlice()
	sliceTy := &ir.Ref{Null: true, Named: makeFuncValueSlice}
	arrTy := &ir.Ref{Named: makeFuncValueArr}
	valTy := &ir.Ref{Null: true, Named: makeFuncValueTy}
	lenV := &ir.Var{Name: "olen", Typ: ir.TypeI32}
	offV := &ir.Var{Name: "ooff", Typ: ir.TypeI32}
	dataV := &ir.Var{Name: "odata", Typ: arrTy}
	valV := &ir.Var{Name: "oval", Typ: valTy}
	ptrV := &ir.Var{Name: "optr", Typ: &ir.Ref{Null: true, Heap: ir.HeapAny}}
	zero := &ir.Const{Op: ir.OpI32Const, I64: 0}
	// Value.data field name may be "data" or "ptr".
	dataField := "data"
	if td := g.mod.LookupType(makeFuncValueTy); td != nil {
		for _, f := range td.Fields {
			if f.Name == "ptr" || f.Name == "data" {
				dataField = f.Name
				break
			}
		}
	}
	getLen := &ir.Instr{Op: ir.OpStructGet, Type: sliceTy, Field: "len", Args: []ir.Expr{&ir.Name{Raw: outs.Name, Var: outs}}}
	getOff := &ir.Instr{Op: ir.OpStructGet, Type: sliceTy, Field: "off", Args: []ir.Expr{&ir.Name{Raw: outs.Name, Var: outs}}}
	getData := &ir.Instr{Op: ir.OpStructGet, Type: sliceTy, Field: "data", Args: []ir.Expr{&ir.Name{Raw: outs.Name, Var: outs}}}
	unbox := &ir.Instr{
		Op: ir.OpCall, Func: "runtime.ReflectUnboxI32",
		Args: []ir.Expr{&ir.Name{Raw: "optr", Var: ptrV}},
	}
	// nonzero → 1
	asBool := &ir.Instr{Op: ir.OpI32Ne, Args: []ir.Expr{unbox, zero}}
	return []ir.Stmt{
		&ir.VarDef{Var: lenV},
		&ir.VarDef{Var: offV},
		&ir.VarDef{Var: dataV},
		&ir.VarDef{Var: valV},
		&ir.VarDef{Var: ptrV},
		&ir.If{
			Cond: &ir.Instr{Op: ir.OpRefIsNull, Args: []ir.Expr{&ir.Name{Raw: outs.Name, Var: outs}}},
			Then: &ir.Seq{Stmts: []ir.Stmt{&ir.Return{Results: []ir.Expr{zero}}}},
		},
		&ir.Assign{Lhs: []ir.Dest{{Name: "olen", Var: lenV}}, Rhs: getLen},
		&ir.If{
			Cond: &ir.Instr{Op: ir.OpI32Eq, Args: []ir.Expr{&ir.Name{Raw: "olen", Var: lenV}, zero}},
			Then: &ir.Seq{Stmts: []ir.Stmt{&ir.Return{Results: []ir.Expr{zero}}}},
		},
		&ir.Assign{Lhs: []ir.Dest{{Name: "ooff", Var: offV}}, Rhs: getOff},
		&ir.Assign{Lhs: []ir.Dest{{Name: "odata", Var: dataV}}, Rhs: getData},
		&ir.Assign{Lhs: []ir.Dest{{Name: "oval", Var: valV}}, Rhs: &ir.Instr{
			Op: ir.OpArrayGet, Type: arrTy,
			Args: []ir.Expr{
				&ir.Name{Raw: "odata", Var: dataV},
				&ir.Name{Raw: "ooff", Var: offV},
			},
		}},
		&ir.Assign{Lhs: []ir.Dest{{Name: "optr", Var: ptrV}}, Rhs: &ir.Instr{
			Op: ir.OpStructGet, Type: valTy, Field: dataField,
			Args: []ir.Expr{&ir.Name{Raw: "oval", Var: valV}},
		}},
		&ir.If{
			Cond: &ir.Instr{Op: ir.OpRefIsNull, Args: []ir.Expr{&ir.Name{Raw: "optr", Var: ptrV}}},
			Then: &ir.Seq{Stmts: []ir.Stmt{&ir.Return{Results: []ir.Expr{zero}}}},
			Else: &ir.Seq{Stmts: []ir.Stmt{&ir.Return{Results: []ir.Expr{asBool}}}},
		},
	}
}

func (g *gen) oneValueSlice(arg *ir.Var, dst *ir.Var) []ir.Stmt {
	_ = g.nilValueSlice() // ensure types
	sliceTy := &ir.Ref{Null: true, Named: makeFuncValueSlice}
	arrTy := &ir.Ref{Named: makeFuncValueArr}
	valTy := &ir.Ref{Null: true, Named: makeFuncValueTy}
	rtypeTy := &ir.Ref{Null: true, Named: "$go.struct.reflect.rtype"}
	arrV := &ir.Var{Name: "arr", Typ: arrTy}
	valV := &ir.Var{Name: "val", Typ: valTy}
	rtV := &ir.Var{Name: "rt", Typ: rtypeTy}
	goTyName := "$go.type.func()"
	var goTy ir.Expr = &ir.Instr{Op: ir.OpRefNull, Type: &ir.Ref{Null: true, Named: "$go.type"}}
	if g.mod.LookupGlobal(goTyName) != nil {
		goTy = &ir.Instr{Op: ir.OpGlobalGet, Global: goTyName}
	}
	rtypeNew := &ir.Instr{
		Op: ir.OpStructNew, Type: rtypeTy,
		Args: []ir.Expr{
			goTy,
			&ir.Const{Op: ir.OpI32Const, I64: 19}, // reflect.Func
			g.emptyString(),
		},
	}
	dataAny := &ir.Instr{Op: ir.OpRefCast, Type: &ir.Ref{Null: true, Heap: ir.HeapAny}, Args: []ir.Expr{
		&ir.Name{Raw: arg.Name, Var: arg},
	}}
	valFields := g.makeFuncValueFields(&ir.Name{Raw: "rt", Var: rtV}, dataAny)
	return []ir.Stmt{
		&ir.VarDef{Var: arrV},
		&ir.VarDef{Var: valV},
		&ir.VarDef{Var: rtV},
		&ir.Assign{Lhs: []ir.Dest{{Name: "rt", Var: rtV}}, Rhs: rtypeNew},
		&ir.Assign{Lhs: []ir.Dest{{Name: "arr", Var: arrV}}, Rhs: &ir.Instr{
			Op: ir.OpArrayNewDefault, Type: arrTy, Args: []ir.Expr{&ir.Const{Op: ir.OpI32Const, I64: 1}},
		}},
		&ir.Assign{Lhs: []ir.Dest{{Name: "val", Var: valV}}, Rhs: &ir.Instr{
			Op: ir.OpStructNew, Type: valTy, Args: valFields,
		}},
		&ir.ExprStmt{X: &ir.Instr{
			Op: ir.OpArraySet, Type: arrTy,
			Args: []ir.Expr{
				&ir.Name{Raw: "arr", Var: arrV},
				&ir.Const{Op: ir.OpI32Const, I64: 0},
				&ir.Name{Raw: "val", Var: valV},
			},
		}},
		&ir.Assign{Lhs: []ir.Dest{{Name: dst.Name, Var: dst}}, Rhs: &ir.Instr{
			Op: ir.OpStructNew, Type: sliceTy,
			Args: []ir.Expr{
				&ir.Instr{Op: ir.OpRefAsNonNull, Args: []ir.Expr{&ir.Name{Raw: "arr", Var: arrV}}},
				&ir.Const{Op: ir.OpI32Const, I64: 0},
				&ir.Const{Op: ir.OpI32Const, I64: 1},
				&ir.Const{Op: ir.OpI32Const, I64: 1},
			},
		}},
	}
}

func (g *gen) emptyString() ir.Expr {
	strTy := &ir.Ref{Named: "$go.string"}
	bytesTy := &ir.Ref{Named: "$go.bytes"}
	return &ir.Instr{
		Op: ir.OpStructNew, Type: strTy,
		Args: []ir.Expr{
			&ir.Instr{Op: ir.OpRefAsNonNull, Args: []ir.Expr{
				&ir.Instr{Op: ir.OpArrayNewDefault, Type: bytesTy, Args: []ir.Expr{
					&ir.Const{Op: ir.OpI32Const, I64: 0},
				}},
			}},
			&ir.Const{Op: ir.OpI32Const, I64: 0},
			&ir.Const{Op: ir.OpI32Const, I64: 0},
		},
	}
}

func (g *gen) makeFuncValueFields(typ, data ir.Expr) []ir.Expr {
	td := g.mod.LookupType(makeFuncValueTy)
	zeroI := &ir.Const{Op: ir.OpI32Const, I64: 0}
	if td == nil || len(td.Fields) == 0 {
		// typ, ptr-ish data, flag — common shape.
		return []ir.Expr{typ, data, zeroI}
	}
	args := make([]ir.Expr, len(td.Fields))
	for i, f := range td.Fields {
		switch f.Name {
		case "typ", "Type":
			args[i] = typ
		case "data", "ptr":
			args[i] = data
		default:
			args[i] = zeroOfIR(f.Type)
		}
	}
	return args
}

func zeroOfIR(t ir.Type) ir.Expr {
	if r, ok := t.(*ir.Ref); ok {
		return &ir.Instr{Op: ir.OpRefNull, Type: r}
	}
	if n, ok := t.(*ir.NumType); ok {
		switch n.Kind {
		case ir.I64:
			return &ir.Const{Op: ir.OpI64Const, I64: 0}
		case ir.F32:
			return &ir.Const{Op: ir.OpF32Const, F64: 0}
		case ir.F64:
			return &ir.Const{Op: ir.OpF64Const, F64: 0}
		}
	}
	return &ir.Const{Op: ir.OpI32Const, I64: 0}
}
