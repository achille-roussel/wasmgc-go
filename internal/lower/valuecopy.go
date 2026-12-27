package lower

import (
	"fmt"
	"go/ast"
	"go/types"
	"strings"

	"github.com/achille-roussel/wasmgc-go/internal/ir"
)

// cloneForParallel snapshots a struct or array RHS before any parallel write.
// Otherwise `x, y = y, x` would copy y into x and then copy the updated x back.
func (fl *funcLower) cloneForParallel(rhs ir.Expr, goTy types.Type) (ir.Expr, []ir.Stmt, error) {
	if goTy == nil || isJSValueType(goTy) || (!isStruct(goTy) && !isArray(goTy)) {
		return rhs, nil, nil
	}
	return fl.cloneValue(rhs, goTy)
}

// valueCopyDest reports an assignment destination that holds a struct or array
// object whose identity must survive the assignment. Map elements are excluded:
// they are not addressable, so reseating a fresh object is enough.
func (fl *funcLower) valueCopyDest(lhs ast.Expr, ty types.Type) bool {
	if ty == nil || isJSValueType(ty) {
		return false
	}
	if !isStruct(ty) && !isArray(ty) {
		return false
	}
	for {
		switch e := lhs.(type) {
		case *ast.ParenExpr:
			lhs = e.X
		case *ast.IndexExpr:
			return !isMap(fl.typeOf(e.X))
		case *ast.StarExpr, *ast.Ident, *ast.SelectorExpr:
			return true
		default:
			return false
		}
	}
}

// assignValueCopy stores rhs into the struct or array object already named by
// lhs. The destination reference is left unchanged so pointers to it stay valid.
func (fl *funcLower) assignValueCopy(lhs ast.Expr, rhs ir.Expr, goTy types.Type) ([]ir.Stmt, error) {
	irTy, err := fl.mapType(goTy)
	if err != nil {
		return nil, err
	}
	copyName, err := fl.ensureValueCopy(goTy)
	if err != nil {
		return nil, err
	}
	var stmts []ir.Stmt
	rhsV := fl.newScratch("vcr", irTy)
	stmts = append(stmts, fl.assignVar(rhsV, rhs))

	// Function locals of struct/array type are usually prologue-zeroed so
	// assignment can copy in place. Round 7 DA may skip that alloc when the
	// local is wholly assigned before any read — then reseat a fresh object
	// (same as the null-destination path below).
	if id, ok := lhs.(*ast.Ident); ok && id.Name != "_" {
		obj := fl.info.Uses[id]
		if obj == nil {
			obj = fl.info.Defs[id]
		}
		if obj != nil {
			_, captured := fl.cells[obj]
			if v := fl.vars[obj]; v != nil && !captured {
				cloned, cloneStmts, err := fl.cloneValue(fl.useVar(rhsV), goTy)
				if err != nil {
					return nil, err
				}
				reseat := append(cloneStmts, fl.assignVar(v, cloned))
				reseat = append(reseat, fl.maybeSetRootAfterAssign(obj, fl.useVar(v))...)
				stmts = append(stmts, &ir.If{
					Cond: &ir.Instr{Op: ir.OpRefIsNull, Args: []ir.Expr{fl.useVar(v)}},
					Then: &ir.Seq{Stmts: reseat},
					Else: &ir.Seq{Stmts: append([]ir.Stmt{
						fl.callValueCopy(copyName, fl.useVar(v), fl.useVar(rhsV)),
					}, fl.maybeSetRootAfterAssign(obj, fl.useVar(v))...)},
				})
				fl.markPlainDirty(obj)
				return stmts, nil
			}
		}
	}

	if star, ok := lhs.(*ast.StarExpr); ok {
		ptr, pst, err := fl.expr(star.X, nil)
		if err != nil {
			return nil, err
		}
		stmts = append(stmts, pst...)
		pv := fl.newScratch("vcp", irTy)
		stmts = append(stmts, fl.assignVar(pv, ptr))
		stmts = append(stmts, fl.panicIfNilRef(fl.useVar(pv)))
		stmts = append(stmts, fl.callValueCopy(copyName, fl.useVar(pv), fl.useVar(rhsV)))
		return stmts, nil
	}

	dst, dstStmts, err := fl.expr(lhs, irTy)
	if err != nil {
		return nil, err
	}
	stmts = append(stmts, dstStmts...)
	dstV := fl.newScratch("vcd", irTy)
	stmts = append(stmts, fl.assignVar(dstV, dst))

	// A null destination has no object to preserve (uninitialized slot).
	// Store a fresh copy, matching the previous reseat path.
	cloned, cloneStmts, err := fl.cloneValue(fl.useVar(rhsV), goTy)
	if err != nil {
		return nil, err
	}
	var reseat []ir.Stmt
	reseat = append(reseat, cloneStmts...)
	stored, err := fl.assignToCloned(lhs, cloned)
	if err != nil {
		return nil, err
	}
	reseat = append(reseat, stored...)

	stmts = append(stmts, &ir.If{
		Cond: &ir.Instr{Op: ir.OpRefIsNull, Args: []ir.Expr{fl.useVar(dstV)}},
		Then: &ir.Seq{Stmts: reseat},
		Else: &ir.Seq{Stmts: []ir.Stmt{fl.callValueCopy(copyName, fl.useVar(dstV), fl.useVar(rhsV))}},
	})
	return stmts, nil
}

func (fl *funcLower) callValueCopy(name string, dst, src ir.Expr) ir.Stmt {
	return &ir.ExprStmt{X: &ir.Instr{
		Op:   ir.OpCall,
		Func: name,
		Args: []ir.Expr{dst, src},
	}}
}

// ensureValueCopy emits one helper per struct or array type. Call sites stay
// small so fmt hello does not pay an inlined field copy on every assignment.
func (fl *funcLower) ensureValueCopy(goTy types.Type) (string, error) {
	irTy, err := fl.mapType(goTy)
	if err != nil {
		return "", err
	}
	typeName := refTypeName(irTy)
	if typeName == "" {
		return "", fmt.Errorf("value copy: no IR type for %s", goTy)
	}
	name := valueCopyFuncName(typeName)
	if fl.mod.LookupFunc(name) != nil {
		return name, nil
	}
	// Reserve the name before building the body so a nested type cannot
	// recurse into the same helper.
	fl.mod.Funcs = append(fl.mod.Funcs, &ir.Func{Name: name})

	hl := &funcLower{
		pkg:    fl.pkg,
		fset:   fl.fset,
		info:   fl.info,
		mod:    fl.mod,
		irName: name,
		vars:   map[types.Object]*ir.Var{},
		labels: map[string]*labelTargets{},
	}
	dst := &ir.Var{Name: "dst", Typ: irTy}
	src := &ir.Var{Name: "src", Typ: irTy}
	hl.params = []*ir.Var{dst, src}

	var body []ir.Stmt
	for _, v := range []*ir.Var{dst, src} {
		_ = v
	}
	srcV := hl.newVar("srcv", irTy)
	body = append(body, hl.assignVar(srcV, hl.useVar(src)))
	// Array IR types are shared across lengths ($go.bytes backs every [N]byte).
	// A null source is handled inside the array copy from the destination
	// length. Struct types are unique, so a null source becomes that zero.
	if _, isArr := types.Unalias(goTy).Underlying().(*types.Array); !isArr {
		zero, zok := hl.goZeroValue(goTy, irTy)
		if !zok {
			zero, err = hl.zeroValue(irTy)
			if err != nil {
				return "", err
			}
		}
		body = append(body, &ir.If{
			Cond: &ir.Instr{Op: ir.OpRefIsNull, Args: []ir.Expr{hl.useVar(srcV)}},
			Then: &ir.Seq{Stmts: []ir.Stmt{hl.assignVar(srcV, zero)}},
			Else: &ir.Seq{},
		})
	}
	copied, err := hl.copyValueInto(hl.useVar(dst), hl.useVar(srcV), goTy)
	if err != nil {
		return "", err
	}
	body = append(body, copied...)
	body = append(body, &ir.Return{})

	var preamble []ir.Stmt
	for _, v := range hl.extraLocals {
		preamble = append(preamble, &ir.VarDef{Var: v})
	}
	fn := &ir.Func{
		Name:   name,
		Params: hl.params,
		Locals: hl.extraLocals,
		Body:   &ir.Seq{Stmts: append(preamble, body...)},
	}
	for i, f := range fl.mod.Funcs {
		if f.Name == name {
			fl.mod.Funcs[i] = fn
			break
		}
	}
	return name, nil
}

// ensureValueClone emits a helper that returns a fresh copy of a struct or array.
func (fl *funcLower) ensureValueClone(goTy types.Type) (string, ir.Type, error) {
	irTy, err := fl.mapType(goTy)
	if err != nil {
		return "", nil, err
	}
	typeName := refTypeName(irTy)
	if typeName == "" {
		return "", nil, fmt.Errorf("value clone: no IR type for %s", goTy)
	}
	name := valueCloneFuncName(typeName)
	if fl.mod.LookupFunc(name) != nil {
		return name, irTy, nil
	}
	fl.mod.Funcs = append(fl.mod.Funcs, &ir.Func{Name: name})

	hl := &funcLower{
		pkg:         fl.pkg,
		fset:        fl.fset,
		info:        fl.info,
		mod:         fl.mod,
		irName:      name,
		inlineClone: true,
		vars:        map[types.Object]*ir.Var{},
		labels:      map[string]*labelTargets{},
	}
	src := &ir.Var{Name: "src", Typ: irTy}
	hl.params = []*ir.Var{src}
	hl.results = []ir.Type{irTy}
	cloned, cloneStmts, err := hl.cloneValueInline(hl.useVar(src), goTy)
	if err != nil {
		return "", nil, err
	}
	var body []ir.Stmt
	for _, v := range hl.extraLocals {
		body = append(body, &ir.VarDef{Var: v})
	}
	body = append(body, cloneStmts...)
	body = append(body, &ir.Return{Results: []ir.Expr{cloned}})
	fn := &ir.Func{
		Name:    name,
		Params:  hl.params,
		Results: hl.results,
		Locals:  hl.extraLocals,
		Body:    &ir.Seq{Stmts: body},
	}
	for i, f := range fl.mod.Funcs {
		if f.Name == name {
			fl.mod.Funcs[i] = fn
			break
		}
	}
	return name, irTy, nil
}

// cloneIfValue returns a fresh struct/array object when goTy is a value type
// that must not alias its source. Other types are returned unchanged.
func (fl *funcLower) cloneIfValue(src ir.Expr, goTy types.Type) (ir.Expr, []ir.Stmt, error) {
	if !needsValueClone(goTy) || isFreshValueAlloc(src) {
		return src, nil, nil
	}
	name, irTy, err := fl.ensureValueClone(goTy)
	if err != nil {
		return nil, nil, err
	}
	return &ir.Instr{Op: ir.OpCall, Func: name, Type: irTy, Args: []ir.Expr{src}}, nil, nil
}

// cloneCompositeValue copies a struct or array stored into a composite
// literal. The outer object is fresh, but a nested value field or element
// must still be independent of its source: assignment copies in place, so
// aliasing would let a later write rewrite every stored copy. That showed
// up when the compiler itself ran as Wasm and emitGlobals reused one
// ValType local across AddGlobal(GlobalType{Type: vt}).
func (fl *funcLower) cloneCompositeValue(src ir.Expr, goTy types.Type) (ir.Expr, []ir.Stmt, error) {
	return fl.cloneIfValue(src, goTy)
}

func valueCloneFuncName(typeName string) string {
	return "$go.vclone." + valueCopyFuncName(typeName)[len("$go.vcopy."):]
}

func valueCopyFuncName(typeName string) string {
	var b strings.Builder
	b.WriteString("$go.vcopy.")
	for _, r := range typeName {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '_', r == '.':
			b.WriteRune(r)
		default:
			b.WriteByte('_')
		}
	}
	return b.String()
}

// copyValueInto deep-copies src into the existing dst object. Both refs are
// non-null; the helper replaces a null source with the zero value first.
func (fl *funcLower) copyValueInto(dst, src ir.Expr, goTy types.Type) ([]ir.Stmt, error) {
	goTy = types.Unalias(goTy)
	switch u := goTy.Underlying().(type) {
	case *types.Struct:
		return fl.copyStructInto(dst, src, goTy)
	case *types.Array:
		return fl.copyArrayInto(dst, src, goTy, u)
	default:
		return nil, fmt.Errorf("copy into non-value type %s", goTy)
	}
}

func (fl *funcLower) copyStructInto(dst, src ir.Expr, goTy types.Type) ([]ir.Stmt, error) {
	irTy, err := fl.mapType(goTy)
	if err != nil {
		return nil, err
	}
	name := refTypeName(irTy)
	td := fl.mod.LookupType(name)
	if td == nil {
		return nil, fmt.Errorf("copy: unknown type %s", name)
	}
	st, _ := goTy.Underlying().(*types.Struct)
	var goFields []*types.Var
	if st != nil {
		for i := 0; i < st.NumFields(); i++ {
			f := st.Field(i)
			if isZeroSize(f.Type()) {
				continue
			}
			goFields = append(goFields, f)
		}
	}
	if len(goFields) != len(td.Fields) {
		return nil, fmt.Errorf("copy: field count mismatch for %s (go=%d ir=%d)", name, len(goFields), len(td.Fields))
	}
	dstV := fl.newScratch("vsd", irTy)
	srcV := fl.newScratch("vss", irTy)
	stmts := []ir.Stmt{
		fl.assignVar(dstV, dst),
		fl.assignVar(srcV, src),
	}
	for i, f := range td.Fields {
		getDst := &ir.Instr{Op: ir.OpStructGet, Type: &ir.Ref{Named: name}, Field: f.Name, Args: []ir.Expr{fl.useVar(dstV)}}
		getSrc := &ir.Instr{Op: ir.OpStructGet, Type: &ir.Ref{Named: name}, Field: f.Name, Args: []ir.Expr{fl.useVar(srcV)}}
		if fl.nestedValue(goFields[i].Type()) {
			nested, err := fl.copyNestedField(getDst, getSrc, goFields[i].Type(), func(v ir.Expr) ir.Stmt {
				return &ir.ExprStmt{X: &ir.Instr{
					Op: ir.OpStructSet, Type: &ir.Ref{Named: name}, Field: f.Name,
					Args: []ir.Expr{fl.useVar(dstV), v},
				}}
			})
			if err != nil {
				return nil, err
			}
			stmts = append(stmts, nested...)
			continue
		}
		stmts = append(stmts, &ir.ExprStmt{X: &ir.Instr{
			Op: ir.OpStructSet, Type: &ir.Ref{Named: name}, Field: f.Name,
			Args: []ir.Expr{fl.useVar(dstV), getSrc},
		}})
	}
	return stmts, nil
}

func (fl *funcLower) copyArrayInto(dst, src ir.Expr, goTy types.Type, arr *types.Array) ([]ir.Stmt, error) {
	arrIR, err := fl.mapType(goTy)
	if err != nil {
		return nil, err
	}
	r, ok := arrIR.(*ir.Ref)
	if !ok || r.Named == "" {
		return nil, fmt.Errorf("copy: bad array type for %s", goTy)
	}
	if _, _, err := fl.pkg.ensureArrayType(arr.Elem()); err != nil {
		return nil, err
	}
	dstV := fl.newScratch("vad", arrIR)
	srcV := fl.newScratch("vas", arrIR)
	lenV := fl.newScratch("valn", ir.TypeI32)
	stmts := []ir.Stmt{
		fl.assignVar(dstV, dst),
		fl.assignVar(srcV, src),
	}
	// Length comes from the object, not the Go type: one helper serves every
	// [N]T that shares this wasm array type.
	var copyStmts []ir.Stmt
	copyStmts = append(copyStmts, fl.assignVar(lenV, &ir.Instr{
		Op: ir.OpArrayLen, Type: arrIR, Args: []ir.Expr{fl.useVar(srcV)},
	}))
	// Packed and scalar arrays copy in one array.copy. Element-wise get
	// would need array.get_u on $go.bytes / $go.i16s.
	if !fl.nestedValue(arr.Elem()) {
		copyStmts = append(copyStmts, &ir.ExprStmt{X: &ir.Instr{
			Op: ir.OpArrayCopy, Type: arrIR, Type2: arrIR,
			Args: []ir.Expr{
				fl.useVar(dstV), fl.i32const(0),
				fl.useVar(srcV), fl.i32const(0),
				fl.useVar(lenV),
			},
		}})
	} else {
		idx := fl.newScratch("vai", ir.TypeI32)
		copyStmts = append(copyStmts, fl.assignVar(idx, fl.i32const(0)))
		fl.labSeq++
		loopL := fmt.Sprintf("$vcopyloop%d", fl.labSeq)
		breakL := fmt.Sprintf("$vcopybrk%d", fl.labSeq)
		getDst := &ir.Instr{Op: ir.OpArrayGet, Type: &ir.Ref{Named: r.Named}, Args: []ir.Expr{fl.useVar(dstV), fl.useVar(idx)}}
		getSrc := &ir.Instr{Op: ir.OpArrayGet, Type: &ir.Ref{Named: r.Named}, Args: []ir.Expr{fl.useVar(srcV), fl.useVar(idx)}}
		nested, err := fl.copyNestedField(getDst, getSrc, arr.Elem(), func(v ir.Expr) ir.Stmt {
			return &ir.ExprStmt{X: &ir.Instr{
				Op: ir.OpArraySet, Type: &ir.Ref{Named: r.Named},
				Args: []ir.Expr{fl.useVar(dstV), fl.useVar(idx), v},
			}}
		})
		if err != nil {
			return nil, err
		}
		body := &ir.Seq{Stmts: []ir.Stmt{
			&ir.Br{
				Label: breakL,
				Cond:  &ir.Instr{Op: ir.OpI32GeS, Args: []ir.Expr{fl.useVar(idx), fl.useVar(lenV)}},
			},
		}}
		body.Stmts = append(body.Stmts, nested...)
		body.Stmts = append(body.Stmts,
			fl.assignVar(idx, &ir.Instr{Op: ir.OpI32Add, Args: []ir.Expr{fl.useVar(idx), fl.i32const(1)}}),
			&ir.Br{Label: loopL},
		)
		copyStmts = append(copyStmts, &ir.Block{Name: breakL, Body: &ir.Seq{Stmts: []ir.Stmt{
			&ir.Loop{Name: loopL, Body: body},
		}}})
	}
	// A null source means the Go zero value. Clear the destination using its
	// own length so a helper built for a different [N]T cannot overrun it.
	zeroStmts, err := fl.zeroArrayInto(fl.useVar(dstV), arrIR, r.Named, arr.Elem())
	if err != nil {
		return nil, err
	}
	stmts = append(stmts, &ir.If{
		Cond: &ir.Instr{Op: ir.OpRefIsNull, Args: []ir.Expr{fl.useVar(srcV)}},
		Then: &ir.Seq{Stmts: zeroStmts},
		Else: &ir.Seq{Stmts: copyStmts},
	})
	return stmts, nil
}

// zeroArrayInto stores the Go zero value into every element of dst.
// Nested elements are cleared in place when the slot is already allocated.
func (fl *funcLower) zeroArrayInto(dst ir.Expr, arrIR ir.Type, arrName string, elem types.Type) ([]ir.Stmt, error) {
	lenV := fl.newScratch("vzln", ir.TypeI32)
	idx := fl.newScratch("vzi", ir.TypeI32)
	stmts := []ir.Stmt{
		fl.assignVar(lenV, &ir.Instr{Op: ir.OpArrayLen, Type: arrIR, Args: []ir.Expr{dst}}),
		fl.assignVar(idx, fl.i32const(0)),
	}
	fl.labSeq++
	loopL := fmt.Sprintf("$vzeroloop%d", fl.labSeq)
	breakL := fmt.Sprintf("$vzerobrk%d", fl.labSeq)
	var step []ir.Stmt
	if fl.nestedValue(elem) {
		elemIR, err := fl.mapType(elem)
		if err != nil {
			return nil, err
		}
		get := &ir.Instr{Op: ir.OpArrayGet, Type: &ir.Ref{Named: arrName}, Args: []ir.Expr{dst, fl.useVar(idx)}}
		slot := fl.newScratch("vzslot", elemIR)
		step = append(step, fl.assignVar(slot, get))
		if isArray(elem) {
			inner, ok := types.Unalias(elem).Underlying().(*types.Array)
			if !ok {
				return nil, fmt.Errorf("zero array: element %s", elem)
			}
			innerIR, err := fl.mapType(elem)
			if err != nil {
				return nil, err
			}
			innerName := refTypeName(innerIR)
			cleared, err := fl.zeroArrayInto(fl.useVar(slot), innerIR, innerName, inner.Elem())
			if err != nil {
				return nil, err
			}
			step = append(step, &ir.If{
				Cond: &ir.Instr{Op: ir.OpRefIsNull, Args: []ir.Expr{fl.useVar(slot)}},
				Then: &ir.Seq{},
				Else: &ir.Seq{Stmts: cleared},
			})
		} else {
			copyName, err := fl.ensureValueCopy(elem)
			if err != nil {
				return nil, err
			}
			zero, zok := fl.goZeroValue(elem, elemIR)
			if !zok {
				zero, err = fl.zeroValue(elemIR)
				if err != nil {
					return nil, err
				}
			}
			// Bind the zero once. goZeroValue can introduce temps (an empty
			// string), and those temps must not be defined in only one arm.
			zeroV := fl.newScratch("vzz", elemIR)
			step = append(step, fl.assignVar(zeroV, zero))
			step = append(step, &ir.If{
				Cond: &ir.Instr{Op: ir.OpRefIsNull, Args: []ir.Expr{fl.useVar(slot)}},
				Then: &ir.Seq{Stmts: []ir.Stmt{&ir.ExprStmt{X: &ir.Instr{
					Op: ir.OpArraySet, Type: &ir.Ref{Named: arrName},
					Args: []ir.Expr{dst, fl.useVar(idx), fl.useVar(zeroV)},
				}}}},
				Else: &ir.Seq{Stmts: []ir.Stmt{fl.callValueCopy(copyName, fl.useVar(slot), fl.useVar(zeroV))}},
			})
		}
	} else {
		elemIR, err := fl.mapType(elem)
		if err != nil {
			return nil, err
		}
		zero, zok := fl.goZeroValue(elem, elemIR)
		if !zok {
			zero, err = fl.zeroValue(elemIR)
			if err != nil {
				return nil, err
			}
		}
		// Packed i8/i16 arrays store the zero with array.fill semantics via
		// array.set only when the element is not packed. Use array.fill.
		if arrName == "$go.bytes" || arrName == "$go.i16s" {
			step = append(step, &ir.ExprStmt{X: &ir.Instr{
				Op: ir.OpArrayFill, Type: arrIR,
				Args: []ir.Expr{dst, fl.i32const(0), zero, fl.useVar(lenV)},
			}})
			// One fill covers the whole array.
			stmts = append(stmts, step...)
			return stmts, nil
		}
		step = append(step, &ir.ExprStmt{X: &ir.Instr{
			Op: ir.OpArraySet, Type: &ir.Ref{Named: arrName},
			Args: []ir.Expr{dst, fl.useVar(idx), zero},
		}})
	}
	body := &ir.Seq{Stmts: []ir.Stmt{
		&ir.Br{Label: breakL, Cond: &ir.Instr{Op: ir.OpI32GeS, Args: []ir.Expr{fl.useVar(idx), fl.useVar(lenV)}}},
	}}
	body.Stmts = append(body.Stmts, step...)
	body.Stmts = append(body.Stmts,
		fl.assignVar(idx, &ir.Instr{Op: ir.OpI32Add, Args: []ir.Expr{fl.useVar(idx), fl.i32const(1)}}),
		&ir.Br{Label: loopL},
	)
	stmts = append(stmts, &ir.Block{Name: breakL, Body: &ir.Seq{Stmts: []ir.Stmt{
		&ir.Loop{Name: loopL, Body: body},
	}}})
	return stmts, nil
}

func (fl *funcLower) nestedValue(t types.Type) bool {
	if t == nil || isJSValueType(t) || isZeroSize(t) {
		return false
	}
	return isStruct(t) || isArray(t)
}

// copyNestedField copies a nested struct/array field or element. If the
// destination slot is null, a fresh clone is stored; otherwise the existing
// nested object is updated in place.
func (fl *funcLower) copyNestedField(dst, src ir.Expr, goTy types.Type, set func(ir.Expr) ir.Stmt) ([]ir.Stmt, error) {
	irTy, err := fl.mapType(goTy)
	if err != nil {
		return nil, err
	}
	copyName, err := fl.ensureValueCopy(goTy)
	if err != nil {
		return nil, err
	}
	dstV := fl.newScratch("vnd", irTy)
	srcV := fl.newScratch("vns", irTy)
	stmts := []ir.Stmt{
		fl.assignVar(dstV, dst),
		fl.assignVar(srcV, src),
	}
	cloned, cloneStmts, err := fl.cloneValue(fl.useVar(srcV), goTy)
	if err != nil {
		return nil, err
	}
	var reseat []ir.Stmt
	reseat = append(reseat, cloneStmts...)
	reseat = append(reseat, set(cloned))
	stmts = append(stmts, &ir.If{
		Cond: &ir.Instr{Op: ir.OpRefIsNull, Args: []ir.Expr{fl.useVar(dstV)}},
		Then: &ir.Seq{Stmts: reseat},
		Else: &ir.Seq{Stmts: []ir.Stmt{fl.callValueCopy(copyName, fl.useVar(dstV), fl.useVar(srcV))}},
	})
	return stmts, nil
}

// copyValueElems copies n struct/array elements from src to dst. Source
// elements are cloned before any destination write so overlapping slices stay
// correct, and each clone is copied into the existing destination object so
// pointers to destination elements stay valid.
func (fl *funcLower) copyValueElems(dstIR, srcIR ir.Type, dstArr, srcArr string, dstV, srcV, nV *ir.Var, elemGo types.Type) (*ir.Seq, error) {
	cloneName, elemIR, err := fl.ensureValueClone(elemGo)
	if err != nil {
		return nil, err
	}
	copyName, err := fl.ensureValueCopy(elemGo)
	if err != nil {
		return nil, err
	}
	tmp := fl.newScratch("cctmp", &ir.Ref{Null: true, Named: dstArr})
	iv := fl.newScratch("cci", ir.TypeI32)
	dstData := &ir.Instr{Op: ir.OpStructGet, Type: dstIR, Field: "data", Args: []ir.Expr{fl.useVar(dstV)}}
	srcData := &ir.Instr{Op: ir.OpStructGet, Type: srcIR, Field: "data", Args: []ir.Expr{fl.useVar(srcV)}}
	dstOff := &ir.Instr{Op: ir.OpStructGet, Type: dstIR, Field: "off", Args: []ir.Expr{fl.useVar(dstV)}}
	srcOff := &ir.Instr{Op: ir.OpStructGet, Type: srcIR, Field: "off", Args: []ir.Expr{fl.useVar(srcV)}}

	body := &ir.Seq{}
	// First loop fills a temporary backing with clones of the source elements.
	// String slots are non-defaultable, so the backing is allocated with the
	// element zero rather than array.new_default.
	fresh, err := fl.allocArrayLen(dstArr, elemGo, fl.useVar(nV))
	if err != nil {
		return nil, err
	}
	body.Stmts = append(body.Stmts,
		fl.assignVar(tmp, fresh),
		fl.assignVar(iv, fl.i32const(0)),
	)
	loop1 := fmt.Sprintf("$ccopy1_%d", fl.labSeq)
	brk1 := fmt.Sprintf("$ccopy1b_%d", fl.labSeq)
	fl.labSeq++
	getSrc := &ir.Instr{Op: ir.OpArrayGet, Type: &ir.Ref{Named: srcArr}, Args: []ir.Expr{
		srcData,
		&ir.Instr{Op: ir.OpI32Add, Args: []ir.Expr{srcOff, fl.useVar(iv)}},
	}}
	loopBody1 := &ir.Seq{Stmts: []ir.Stmt{
		&ir.Br{Label: brk1, Cond: &ir.Instr{Op: ir.OpI32GeS, Args: []ir.Expr{fl.useVar(iv), fl.useVar(nV)}}},
		&ir.ExprStmt{X: &ir.Instr{Op: ir.OpArraySet, Type: &ir.Ref{Named: dstArr}, Args: []ir.Expr{
			fl.useVar(tmp), fl.useVar(iv),
			&ir.Instr{Op: ir.OpCall, Func: cloneName, Type: elemIR, Args: []ir.Expr{getSrc}},
		}}},
		fl.assignVar(iv, &ir.Instr{Op: ir.OpI32Add, Args: []ir.Expr{fl.useVar(iv), fl.i32const(1)}}),
		&ir.Br{Label: loop1},
	}}
	body.Stmts = append(body.Stmts, &ir.Block{Name: brk1, Body: &ir.Seq{Stmts: []ir.Stmt{&ir.Loop{Name: loop1, Body: loopBody1}}}})

	body.Stmts = append(body.Stmts, fl.assignVar(iv, fl.i32const(0)))
	loop2 := fmt.Sprintf("$ccopy2_%d", fl.labSeq)
	brk2 := fmt.Sprintf("$ccopy2b_%d", fl.labSeq)
	fl.labSeq++
	dstIdx := &ir.Instr{Op: ir.OpI32Add, Args: []ir.Expr{dstOff, fl.useVar(iv)}}
	getDst := &ir.Instr{Op: ir.OpArrayGet, Type: &ir.Ref{Named: dstArr}, Args: []ir.Expr{dstData, dstIdx}}
	getTmp := &ir.Instr{Op: ir.OpArrayGet, Type: &ir.Ref{Named: dstArr}, Args: []ir.Expr{fl.useVar(tmp), fl.useVar(iv)}}
	dstElem := fl.newScratch("ccdst", elemIR)
	loopBody2 := &ir.Seq{Stmts: []ir.Stmt{
		&ir.Br{Label: brk2, Cond: &ir.Instr{Op: ir.OpI32GeS, Args: []ir.Expr{fl.useVar(iv), fl.useVar(nV)}}},
		fl.assignVar(dstElem, getDst),
		&ir.If{
			Cond: &ir.Instr{Op: ir.OpRefIsNull, Args: []ir.Expr{fl.useVar(dstElem)}},
			Then: &ir.Seq{Stmts: []ir.Stmt{&ir.ExprStmt{X: &ir.Instr{
				Op: ir.OpArraySet, Type: &ir.Ref{Named: dstArr},
				Args: []ir.Expr{dstData, dstIdx, getTmp},
			}}}},
			Else: &ir.Seq{Stmts: []ir.Stmt{fl.callValueCopy(copyName, fl.useVar(dstElem), getTmp)}},
		},
		fl.assignVar(iv, &ir.Instr{Op: ir.OpI32Add, Args: []ir.Expr{fl.useVar(iv), fl.i32const(1)}}),
		&ir.Br{Label: loop2},
	}}
	body.Stmts = append(body.Stmts, &ir.Block{Name: brk2, Body: &ir.Seq{Stmts: []ir.Stmt{&ir.Loop{Name: loop2, Body: loopBody2}}}})
	return body, nil
}

// assignSavedIndexCopy copies rhs into a slice or array element whose base and
// index were already evaluated. Used by parallel and range assignment.
func (fl *funcLower) assignSavedIndexCopy(xt types.Type, base, idx, rhs ir.Expr, arrTy ir.Type) ([]ir.Stmt, error) {
	elemGo := fl.indexElemGo(xt)
	if elemGo == nil || !fl.nestedValue(elemGo) {
		return nil, nil
	}
	elemIR, err := fl.mapType(elemGo)
	if err != nil {
		return nil, err
	}
	copyName, err := fl.ensureValueCopy(elemGo)
	if err != nil {
		return nil, err
	}
	var get ir.Expr
	if isSlice(xt) {
		get = &ir.Instr{Op: ir.OpSliceGet, Type: elemIR, Args: []ir.Expr{base, idx}}
	} else {
		at := arrTy
		if r, ok := arrTy.(*ir.Ref); !ok || r.Named == "" {
			elemT := xt
			if isPtrToArray(xt) {
				if p, ok := types.Unalias(xt).Underlying().(*types.Pointer); ok {
					elemT = p.Elem()
				}
			}
			if irt, err := fl.mapType(elemT); err == nil {
				at = irt
			}
		}
		get = &ir.Instr{Op: ir.OpArrayGet, Type: at, Args: []ir.Expr{base, idx}}
	}
	dstV := fl.newScratch("vid", elemIR)
	stmts := []ir.Stmt{fl.assignVar(dstV, get)}
	cloned, cloneStmts, err := fl.cloneValue(rhs, elemGo)
	if err != nil {
		return nil, err
	}
	var reseat []ir.Stmt
	reseat = append(reseat, cloneStmts...)
	if isSlice(xt) {
		st, err := fl.mapType(xt)
		if err != nil {
			return nil, err
		}
		reseat = append(reseat, &ir.ExprStmt{X: &ir.Instr{Op: ir.OpSliceSet, Type: st, Args: []ir.Expr{base, idx, cloned}}})
	} else {
		reseat = append(reseat, &ir.ExprStmt{X: &ir.Instr{Op: ir.OpArraySet, Type: arrTy, Args: []ir.Expr{base, idx, cloned}}})
	}
	stmts = append(stmts, &ir.If{
		Cond: &ir.Instr{Op: ir.OpRefIsNull, Args: []ir.Expr{fl.useVar(dstV)}},
		Then: &ir.Seq{Stmts: reseat},
		Else: &ir.Seq{Stmts: []ir.Stmt{fl.callValueCopy(copyName, fl.useVar(dstV), rhs)}},
	})
	return stmts, nil
}

// assignSavedFieldCopy copies rhs into the struct/array object stored in a field.
func (fl *funcLower) assignSavedFieldCopy(base ir.Expr, baseTy types.Type, sel *types.Selection, rhs ir.Expr) ([]ir.Stmt, error) {
	if sel == nil {
		return nil, fmt.Errorf("field copy: nil selection")
	}
	idx := sel.Index()
	cur := base
	ty := baseTy
	for i := 0; i < len(idx)-1; i++ {
		st := structOf(ty)
		if st == nil || idx[i] < 0 || idx[i] >= st.NumFields() {
			return nil, fmt.Errorf("field copy: bad embed index")
		}
		fld := st.Field(idx[i])
		stName := ""
		if irt, err := fl.mapType(ty); err == nil {
			stName = refTypeName(irt)
		}
		if stName == "" {
			return nil, fmt.Errorf("field copy: no IR type for %s", ty)
		}
		cur = &ir.Instr{
			Op:    ir.OpStructGet,
			Type:  &ir.Ref{Named: stName},
			Field: fld.Name(),
			Args:  []ir.Expr{cur},
		}
		ty = fld.Type()
		if p, ok := types.Unalias(ty).(*types.Pointer); ok {
			ty = p.Elem()
		}
	}
	if len(idx) == 0 {
		return nil, fmt.Errorf("field copy: empty selection")
	}
	st := structOf(ty)
	fi := idx[len(idx)-1]
	if st == nil || fi < 0 || fi >= st.NumFields() {
		return nil, fmt.Errorf("field copy: bad field index")
	}
	fld := st.Field(fi)
	stName := ""
	if irt, err := fl.mapType(ty); err == nil {
		stName = refTypeName(irt)
	}
	if stName == "" {
		return nil, fmt.Errorf("field copy: no IR type for %s", ty)
	}
	get := &ir.Instr{
		Op:    ir.OpStructGet,
		Type:  &ir.Ref{Named: stName},
		Field: fld.Name(),
		Args:  []ir.Expr{cur},
	}
	goTy := fld.Type()
	irTy, err := fl.mapType(goTy)
	if err != nil {
		return nil, err
	}
	copyName, err := fl.ensureValueCopy(goTy)
	if err != nil {
		return nil, err
	}
	dstV := fl.newScratch("vfd", irTy)
	stmts := []ir.Stmt{fl.assignVar(dstV, get)}
	cloned, cloneStmts, err := fl.cloneValue(rhs, goTy)
	if err != nil {
		return nil, err
	}
	reseat := append(cloneStmts, &ir.ExprStmt{X: &ir.Instr{
		Op:    ir.OpStructSet,
		Type:  &ir.Ref{Named: stName},
		Field: fld.Name(),
		Args:  []ir.Expr{cur, cloned},
	}})
	stmts = append(stmts, &ir.If{
		Cond: &ir.Instr{Op: ir.OpRefIsNull, Args: []ir.Expr{fl.useVar(dstV)}},
		Then: &ir.Seq{Stmts: reseat},
		Else: &ir.Seq{Stmts: []ir.Stmt{fl.callValueCopy(copyName, fl.useVar(dstV), rhs)}},
	})
	return stmts, nil
}

func (fl *funcLower) indexElemGo(xt types.Type) types.Type {
	if xt == nil {
		return nil
	}
	u := types.Unalias(xt).Underlying()
	switch u := u.(type) {
	case *types.Slice:
		return u.Elem()
	case *types.Array:
		return u.Elem()
	case *types.Pointer:
		if a, ok := types.Unalias(u.Elem()).Underlying().(*types.Array); ok {
			return a.Elem()
		}
	}
	return nil
}
