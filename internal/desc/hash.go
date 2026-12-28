package desc

import (
	"go/types"

	"github.com/achille-roussel/wasmgc-go/internal/ir"
)

// emitHashFuncs emits $go.hash.* for live struct/array map-key types and
// $go.dispatchHash(id, data, seed), then fills runtime.hashTypeValue.
// Mirrors emitEqualFunc / emitDispatchEq so $go.type stays at 4 fields.
func (g *gen) emitHashFuncs() error {
	need := g.structArrayHashNeeded()
	keys := make([]string, 0, len(need))
	for k := range need {
		keys = append(keys, k)
	}
	sortStrings(keys)
	for _, k := range keys {
		tr := g.types[k]
		if tr == nil {
			continue
		}
		if err := g.emitHashFunc(tr); err != nil {
			return err
		}
	}
	if err := g.emitDispatchHash(need); err != nil {
		return err
	}
	g.fillHashTypeValue()
	return nil
}

// structArrayHashNeeded returns type keys whose $go.hash.* must stay live for
// map-key hashing. Same seeds as structArrayEqNeeded (map keys + nested fields).
func (g *gen) structArrayHashNeeded() map[string]bool {
	need := map[string]bool{}
	var mark func(string)
	mark = func(key string) {
		if key == "" || need[key] {
			return
		}
		tr := g.types[key]
		if tr == nil || (tr.kind != KindStruct && tr.kind != KindArray) {
			return
		}
		// js.Value / js.Func are externref-backed; cannot cast to anyref for
		// $go.hash.* (see containsJSExtern). They are not practical map keys.
		if tr.goType != nil && containsJSExtern(tr.goType) {
			return
		}
		need[key] = true
		if tr.goType == nil {
			return
		}
		switch u := tr.goType.Underlying().(type) {
		case *types.Struct:
			for i := 0; i < u.NumFields(); i++ {
				f := u.Field(i)
				if f.Name() == "_" || isZeroSizeType(f.Type()) {
					continue
				}
				mark(TypeKey(f.Type()))
			}
		case *types.Array:
			mark(TypeKey(u.Elem()))
		}
	}
	for _, tr := range g.types {
		if tr == nil || tr.kind != KindMap || tr.goType == nil {
			continue
		}
		if m, ok := tr.goType.Underlying().(*types.Map); ok {
			mark(TypeKey(m.Key()))
		}
	}
	// Nested struct/array fields of live boxed concretes may appear as map keys
	// via interface dynamic types.
	for key := range g.liveAnyConcretes {
		mark(key)
	}
	return need
}

func (g *gen) emitHashFunc(tr *typeRec) error {
	if tr.goType != nil && containsJSExtern(tr.goType) {
		return nil
	}
	name := "$go.hash." + sanitize(tr.key)
	if g.mod.LookupFunc(name) != nil {
		return nil
	}
	data := &ir.Var{Name: "data", Typ: &ir.Ref{Null: true, Heap: ir.HeapAny}}
	seed := &ir.Var{Name: "seed", Typ: ir.TypeI32}
	var body ir.Region
	if !tr.comparable {
		body = &ir.Seq{Stmts: []ir.Stmt{
			&ir.ExprStmt{X: &ir.Instr{Op: ir.OpCall, Func: "runtime.panicUncomparable"}},
			&ir.Unreachable{},
		}}
	} else {
		switch tr.kind {
		case KindStruct:
			body = g.structHashBody(tr, data, seed)
		case KindArray:
			body = g.arrayHashBody(tr, data, seed)
		default:
			// Should not be emitted for non-struct/array.
			body = &ir.Seq{Stmts: []ir.Stmt{
				&ir.Return{Results: []ir.Expr{&ir.Name{Raw: "seed", Var: seed}}},
			}}
		}
	}
	g.mod.Funcs = append(g.mod.Funcs, &ir.Func{
		Name:    name,
		Params:  []*ir.Var{data, seed},
		Results: []ir.Type{ir.TypeI32},
		Body:    body,
	})
	return nil
}

func (g *gen) emitDispatchHash(need map[string]bool) error {
	if g.mod.LookupFunc("$go.dispatchHash") != nil {
		return nil
	}
	id := &ir.Var{Name: "id", Typ: ir.TypeI32}
	data := &ir.Var{Name: "data", Typ: &ir.Ref{Null: true, Heap: ir.HeapAny}}
	seed := &ir.Var{Name: "seed", Typ: ir.TypeI32}
	if len(need) == 0 {
		// Stub so fillHashTypeValue always has a callee; int-only maps DCE it.
		g.mod.Funcs = append(g.mod.Funcs, &ir.Func{
			Name:    "$go.dispatchHash",
			Params:  []*ir.Var{id, data, seed},
			Results: []ir.Type{ir.TypeI32},
			Body: &ir.Seq{Stmts: []ir.Stmt{
				&ir.Return{Results: []ir.Expr{&ir.Name{Raw: "seed", Var: seed}}},
			}},
		})
		return nil
	}
	keys := make([]string, 0, len(need))
	for k := range need {
		keys = append(keys, k)
	}
	sortStrings(keys)
	var chain ir.Stmt = &ir.Return{Results: []ir.Expr{&ir.Name{Raw: "seed", Var: seed}}}
	for i := len(keys) - 1; i >= 0; i-- {
		tr := g.types[keys[i]]
		if tr == nil || (tr.kind != KindStruct && tr.kind != KindArray) {
			continue
		}
		hashName := "$go.hash." + sanitize(tr.key)
		if g.mod.LookupFunc(hashName) == nil {
			if err := g.emitHashFunc(tr); err != nil {
				return err
			}
		}
		call := &ir.Instr{Op: ir.OpCall, Func: hashName, Args: []ir.Expr{
			&ir.Name{Raw: "data", Var: data},
			&ir.Name{Raw: "seed", Var: seed},
		}}
		chain = &ir.If{
			Cond: &ir.Instr{Op: ir.OpI32Eq, Args: []ir.Expr{
				&ir.Name{Raw: "id", Var: id},
				&ir.Const{Op: ir.OpI32Const, I64: int64(tr.id)},
			}},
			Then: &ir.Seq{Stmts: []ir.Stmt{&ir.Return{Results: []ir.Expr{call}}}},
			Else: &ir.Seq{Stmts: []ir.Stmt{chain}},
		}
	}
	g.mod.Funcs = append(g.mod.Funcs, &ir.Func{
		Name:    "$go.dispatchHash",
		Params:  []*ir.Var{id, data, seed},
		Results: []ir.Type{ir.TypeI32},
		Body:    &ir.Seq{Stmts: []ir.Stmt{chain, &ir.Unreachable{}}},
	})
	return nil
}

// fillHashTypeValue points runtime.hashTypeValue at $go.dispatchHash.
func (g *gen) fillHashTypeValue() {
	name := "runtime.hashTypeValue"
	f := g.mod.LookupFunc(name)
	if f == nil || !emptyBody(f) {
		return
	}
	if g.mod.LookupFunc("$go.dispatchHash") == nil {
		return
	}
	id := &ir.Var{Name: "id", Typ: ir.TypeI32}
	data := &ir.Var{Name: "data", Typ: &ir.Ref{Null: true, Heap: ir.HeapAny}}
	seed := &ir.Var{Name: "seed", Typ: ir.TypeI32}
	body := &ir.Seq{Stmts: []ir.Stmt{
		&ir.Return{Results: []ir.Expr{&ir.Instr{
			Op:   ir.OpCall,
			Func: "$go.dispatchHash",
			Args: []ir.Expr{
				&ir.Name{Raw: "id", Var: id},
				&ir.Name{Raw: "data", Var: data},
				&ir.Name{Raw: "seed", Var: seed},
			},
		}}},
	}}
	g.replaceBody(name, []*ir.Var{id, data, seed}, []ir.Type{ir.TypeI32}, body)
}

// structHashBody combines field hashes left-to-right, skipping blank / zero-size
// fields (same as Go == / structEqualBody).
func (g *gen) structHashBody(tr *typeRec, data, seed *ir.Var) ir.Region {
	wasmName := ""
	var st *types.Struct
	if tr.goType != nil {
		t := types.Unalias(tr.goType)
		if n, ok := t.(*types.Named); ok {
			wasmName = structName(n)
			st, _ = n.Underlying().(*types.Struct)
		} else if s, ok := t.(*types.Struct); ok {
			st = s
			wasmName = anonStructWasmName(s)
		}
	}
	if tr.goType != nil {
		if n, ok := types.Unalias(tr.goType).(*types.Named); ok {
			if runtimeStructAliasName(n) != "" {
				st = nil
				wasmName = ""
			}
		}
	}
	if st == nil || wasmName == "" || g.mod.LookupType(wasmName) == nil {
		// Identity fallback (should not happen for real map-key structs).
		return &ir.Seq{Stmts: []ir.Stmt{
			&ir.Return{Results: []ir.Expr{&ir.Instr{
				Op:   ir.OpCall,
				Func: "runtime.hashObjIdentity",
				Args: []ir.Expr{
					&ir.Name{Raw: "data", Var: data},
					&ir.Name{Raw: "seed", Var: seed},
				},
			}}},
		}}
	}
	sty := &ir.Ref{Named: wasmName}
	sv := &ir.Var{Name: "sv", Typ: sty}
	hv := &ir.Var{Name: "h", Typ: ir.TypeI32}
	seq := &ir.Seq{Stmts: []ir.Stmt{
		&ir.VarDef{Var: sv}, &ir.VarDef{Var: hv},
		&ir.Assign{Lhs: []ir.Dest{{Name: "sv", Var: sv}}, Rhs: &ir.Instr{
			Op: ir.OpRefCast, Type: sty, Args: []ir.Expr{&ir.Name{Raw: "data", Var: data}},
		}},
		&ir.Assign{Lhs: []ir.Dest{{Name: "h", Var: hv}}, Rhs: &ir.Name{Raw: "seed", Var: seed}},
	}}
	for i := 0; i < st.NumFields(); i++ {
		f := st.Field(i)
		if f.Name() == "_" || isZeroSizeType(f.Type()) {
			continue
		}
		fa := &ir.Instr{Op: ir.OpStructGet, Type: sty, Field: f.Name(), Args: []ir.Expr{&ir.Name{Raw: "sv", Var: sv}}}
		fieldH := g.fieldHashExpr(f.Type(), fa, &ir.Name{Raw: "h", Var: hv})
		seq.Stmts = append(seq.Stmts, &ir.Assign{
			Lhs: []ir.Dest{{Name: "h", Var: hv}},
			Rhs: fieldH,
		})
	}
	seq.Stmts = append(seq.Stmts, &ir.Return{Results: []ir.Expr{&ir.Name{Raw: "h", Var: hv}}})
	return seq
}

// arrayHashBody combines element hashes (Go [N]T hash).
func (g *gen) arrayHashBody(tr *typeRec, data, seed *ir.Var) ir.Region {
	arrName := g.arrayIRName(tr)
	var arr *types.Array
	if tr.goType != nil {
		arr, _ = tr.goType.Underlying().(*types.Array)
	}
	if arr == nil || arrName == "" {
		return &ir.Seq{Stmts: []ir.Stmt{
			&ir.Return{Results: []ir.Expr{&ir.Instr{
				Op:   ir.OpCall,
				Func: "runtime.hashObjIdentity",
				Args: []ir.Expr{
					&ir.Name{Raw: "data", Var: data},
					&ir.Name{Raw: "seed", Var: seed},
				},
			}}},
		}}
	}
	if arr.Len() == 0 {
		return &ir.Seq{Stmts: []ir.Stmt{
			&ir.Return{Results: []ir.Expr{&ir.Name{Raw: "seed", Var: seed}}},
		}}
	}
	aty := &ir.Ref{Named: arrName}
	atyNull := &ir.Ref{Named: arrName, Null: true}
	sv := &ir.Var{Name: "sv", Typ: atyNull}
	hv := &ir.Var{Name: "h", Typ: ir.TypeI32}
	iv := &ir.Var{Name: "i", Typ: ir.TypeI32}
	getOp := ir.OpArrayGet
	switch arrName {
	case "$go.bytes", "$go.i16s":
		getOp = ir.OpArrayGetU
	}
	suf := sanitize(tr.key)
	doneL := "hasharr_" + suf + "_done"
	contL := "hasharr_" + suf + "_cont"
	n := arr.Len()
	elem := arr.Elem()
	ea := &ir.Instr{Op: getOp, Type: aty, Args: []ir.Expr{
		&ir.Name{Raw: "sv", Var: sv}, &ir.Name{Raw: "i", Var: iv},
	}}
	elemH := g.fieldHashExpr(elem, ea, &ir.Name{Raw: "h", Var: hv})
	mkZeroArr := func() ir.Expr {
		if z := g.zeroValueExpr(tr); z != nil {
			return z
		}
		return &ir.Instr{
			Op:   ir.OpArrayNewDefault,
			Type: aty,
			Args: []ir.Expr{&ir.Const{Op: ir.OpI32Const, I64: n}},
		}
	}
	return &ir.Seq{Stmts: []ir.Stmt{
		&ir.VarDef{Var: sv}, &ir.VarDef{Var: hv}, &ir.VarDef{Var: iv},
		&ir.Assign{Lhs: []ir.Dest{{Name: "sv", Var: sv}}, Rhs: &ir.Instr{
			Op: ir.OpRefCast, Type: atyNull, Args: []ir.Expr{&ir.Name{Raw: "data", Var: data}},
		}},
		&ir.Assign{Lhs: []ir.Dest{{Name: "h", Var: hv}}, Rhs: &ir.Name{Raw: "seed", Var: seed}},
		&ir.If{
			Cond: &ir.Instr{Op: ir.OpRefIsNull, Args: []ir.Expr{&ir.Name{Raw: "sv", Var: sv}}},
			Then: &ir.Seq{Stmts: []ir.Stmt{
				&ir.Assign{Lhs: []ir.Dest{{Name: "sv", Var: sv}}, Rhs: mkZeroArr()},
			}},
		},
		&ir.Assign{Lhs: []ir.Dest{{Name: "i", Var: iv}}, Rhs: &ir.Const{Op: ir.OpI32Const, I64: 0}},
		&ir.Block{
			Name: doneL,
			Body: &ir.Loop{
				Name: contL,
				Body: &ir.Seq{Stmts: []ir.Stmt{
					&ir.If{
						Cond: &ir.Instr{Op: ir.OpI32GeU, Args: []ir.Expr{
							&ir.Name{Raw: "i", Var: iv},
							&ir.Const{Op: ir.OpI32Const, I64: n},
						}},
						Then: &ir.Seq{Stmts: []ir.Stmt{
							&ir.Return{Results: []ir.Expr{&ir.Name{Raw: "h", Var: hv}}},
						}},
					},
					&ir.Assign{Lhs: []ir.Dest{{Name: "h", Var: hv}}, Rhs: elemH},
					&ir.Assign{Lhs: []ir.Dest{{Name: "i", Var: iv}}, Rhs: &ir.Instr{
						Op: ir.OpI32Add, Args: []ir.Expr{
							&ir.Name{Raw: "i", Var: iv},
							&ir.Const{Op: ir.OpI32Const, I64: 1},
						},
					}},
					&ir.Br{Label: contL},
				}},
			},
		},
		&ir.Unreachable{},
	}}
}

// fieldHashExpr returns an i32 expression hashing field value `a` mixed into seed `h`.
func (g *gen) fieldHashExpr(ft types.Type, a, h ir.Expr) ir.Expr {
	ft = types.Unalias(ft)
	mix := func(x ir.Expr) ir.Expr {
		return &ir.Instr{Op: ir.OpCall, Func: "runtime.mix32", Args: []ir.Expr{h, x}}
	}
	switch u := ft.(type) {
	case *types.Basic:
		switch u.Kind() {
		case types.Bool, types.Int, types.Int8, types.Int16, types.Int32,
			types.Uint, types.Uint8, types.Uint16, types.Uint32, types.Uintptr,
			types.UntypedBool, types.UntypedInt, types.UntypedRune:
			return mix(a)
		case types.Int64, types.Uint64:
			lo := &ir.Instr{Op: ir.OpI32WrapI64, Args: []ir.Expr{a}}
			hi := &ir.Instr{Op: ir.OpI32WrapI64, Args: []ir.Expr{
				&ir.Instr{Op: ir.OpI64ShrU, Args: []ir.Expr{
					a, &ir.Const{Op: ir.OpI64Const, I64: 32},
				}},
			}}
			return &ir.Instr{Op: ir.OpCall, Func: "runtime.mix32", Args: []ir.Expr{
				&ir.Instr{Op: ir.OpCall, Func: "runtime.mix32", Args: []ir.Expr{h, lo}},
				hi,
			}}
		case types.Float32:
			return mix(&ir.Instr{Op: ir.OpCall, Func: "runtime.f32hash", Args: []ir.Expr{a}})
		case types.Float64:
			return mix(&ir.Instr{Op: ir.OpCall, Func: "runtime.f64hash", Args: []ir.Expr{a}})
		case types.String:
			return &ir.Instr{Op: ir.OpCall, Func: "runtime.strhash", Args: []ir.Expr{a, h}}
		case types.Complex64, types.Complex128, types.UntypedComplex:
			name := "$go.complex128"
			fhash := "runtime.f64hash"
			if u.Kind() == types.Complex64 {
				name, fhash = "$go.complex64", "runtime.f32hash"
			}
			box := &ir.Ref{Named: name}
			re := &ir.Instr{Op: ir.OpStructGet, Type: box, Field: "real", Args: []ir.Expr{a}}
			im := &ir.Instr{Op: ir.OpStructGet, Type: box, Field: "imag", Args: []ir.Expr{a}}
			rh := &ir.Instr{Op: ir.OpCall, Func: fhash, Args: []ir.Expr{re}}
			ih := &ir.Instr{Op: ir.OpCall, Func: fhash, Args: []ir.Expr{im}}
			return &ir.Instr{Op: ir.OpI32Xor, Args: []ir.Expr{
				mix(rh),
				&ir.Instr{Op: ir.OpI32Mul, Args: []ir.Expr{
					ih, &ir.Const{Op: ir.OpI32Const, I64: 0x01000193},
				}},
			}}
		case types.UnsafePointer:
			anyT := &ir.Ref{Null: true, Heap: ir.HeapAny}
			return &ir.Instr{Op: ir.OpCall, Func: "runtime.hashObjIdentity", Args: []ir.Expr{
				&ir.Instr{Op: ir.OpRefCast, Type: anyT, Args: []ir.Expr{a}},
				h,
			}}
		default:
			return mix(a)
		}
	case *types.Named:
		// syscall/js.Value is externref — not in the anyref hierarchy.
		if u.Obj() != nil && u.Obj().Pkg() != nil &&
			u.Obj().Pkg().Path() == "syscall/js" && u.Obj().Name() == "Value" {
			return &ir.Instr{Op: ir.OpCall, Func: "runtime.mix32", Args: []ir.Expr{
				h, &ir.Const{Op: ir.OpI32Const, I64: 0},
			}}
		}
		switch u.Underlying().(type) {
		case *types.Struct, *types.Array:
			if containsJSExtern(u) {
				return &ir.Instr{Op: ir.OpCall, Func: "runtime.mix32", Args: []ir.Expr{
					h, &ir.Const{Op: ir.OpI32Const, I64: 0},
				}}
			}
			hashName := "$go.hash." + sanitize(TypeKey(u))
			anyT := &ir.Ref{Null: true, Heap: ir.HeapAny}
			return &ir.Instr{Op: ir.OpCall, Func: hashName, Args: []ir.Expr{
				&ir.Instr{Op: ir.OpRefCast, Type: anyT, Args: []ir.Expr{a}},
				h,
			}}
		}
		return g.fieldHashExpr(u.Underlying(), a, h)
	case *types.Array:
		hashName := "$go.hash." + sanitize(TypeKey(u))
		anyT := &ir.Ref{Null: true, Heap: ir.HeapAny}
		return &ir.Instr{Op: ir.OpCall, Func: hashName, Args: []ir.Expr{
			&ir.Instr{Op: ir.OpRefCast, Type: anyT, Args: []ir.Expr{a}},
			h,
		}}
	case *types.Interface:
		// Interface field: hash via runtime.hashIfaceData (dynamic type + value).
		anyT := &ir.Ref{Null: true, Heap: ir.HeapAny}
		return &ir.Instr{Op: ir.OpCall, Func: "runtime.hashIfaceData", Args: []ir.Expr{
			&ir.Instr{Op: ir.OpRefCast, Type: anyT, Args: []ir.Expr{a}},
			h,
		}}
	case *types.Pointer:
		anyT := &ir.Ref{Null: true, Heap: ir.HeapAny}
		cast := &ir.Instr{Op: ir.OpRefCast, Type: anyT, Args: []ir.Expr{a}}
		if isObjectPointerApprox(u) {
			return &ir.Instr{Op: ir.OpCall, Func: "runtime.hashObjIdentity", Args: []ir.Expr{cast, h}}
		}
		return &ir.Instr{Op: ir.OpCall, Func: "runtime.hashPtrIdentity", Args: []ir.Expr{cast, h}}
	case *types.Chan:
		anyT := &ir.Ref{Null: true, Heap: ir.HeapAny}
		return &ir.Instr{Op: ir.OpCall, Func: "runtime.hashObjIdentity", Args: []ir.Expr{
			&ir.Instr{Op: ir.OpRefCast, Type: anyT, Args: []ir.Expr{a}},
			h,
		}}
	default:
		// Uncomparable nested types should not appear in comparable structs.
		anyT := &ir.Ref{Null: true, Heap: ir.HeapAny}
		return &ir.Instr{Op: ir.OpCall, Func: "runtime.hashObjIdentity", Args: []ir.Expr{
			&ir.Instr{Op: ir.OpRefCast, Type: anyT, Args: []ir.Expr{a}},
			h,
		}}
	}
}
