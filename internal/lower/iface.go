package lower

import (
	"fmt"
	"go/ast"
	"go/token"
	"go/types"
	"strings"

	"github.com/achille-roussel/wasmgc-go/internal/desc"
	"github.com/achille-roussel/wasmgc-go/internal/ir"
)

// boxIRToIface wraps an already-lowered concrete value as dst interface.
func (fl *funcLower) boxIRToIface(x ir.Expr, src, dst types.Type) ir.Expr {
	_ = fl.ensureIfaceMethodInstances(src, dst)
	box := boxKind(src)
	itab := desc.ItabGlobal(dst, src)
	return &ir.Instr{
		Op:     ir.OpIfaceMake,
		Type:   typeIface,
		Global: itab,
		Str:    "type:" + desc.TypeKey(src),
		Field:  box,
		Args:   []ir.Expr{x},
	}
}

// assignToMaybeBox assigns rhs to lhs, boxing into an interface when lhs is
// interface-typed and srcGo is concrete (comma-ok / select / map paths that
// materialize concrete temps before assignTo).
func (fl *funcLower) assignToMaybeBox(lhs ast.Expr, rhs ir.Expr, srcGo types.Type) ([]ir.Stmt, error) {
	ex, err := fl.maybeBoxExpr(rhs, srcGo, lhs)
	if err != nil {
		return nil, err
	}
	return fl.assignTo(lhs, ex)
}

// maybeBoxExpr boxes rhs when lhs is an interface destination (no assign).
func (fl *funcLower) maybeBoxExpr(rhs ir.Expr, srcGo types.Type, lhs ast.Expr) (ir.Expr, error) {
	dstGo := fl.typeOf(lhs)
	if dstGo == nil {
		if id, ok := lhs.(*ast.Ident); ok {
			if obj := fl.info.Defs[id]; obj != nil {
				dstGo = obj.Type()
			} else if obj := fl.info.Uses[id]; obj != nil {
				dstGo = obj.Type()
			}
		}
	}
	if fl.pkg != nil && len(fl.pkg.subst) > 0 {
		if dstGo != nil {
			dstGo = fl.pkg.subst.Apply(dstGo)
		}
		if srcGo != nil {
			srcGo = fl.pkg.subst.Apply(srcGo)
		}
	}
	if dstGo != nil && isIface(dstGo) && !isTypeParam(dstGo) &&
		srcGo != nil && !isIface(srcGo) && !isTypeParam(srcGo) {
		return fl.boxIRToIface(rhs, srcGo, dstGo), nil
	}
	return rhs, nil
}

// callResultTuple returns the *types.Tuple when e is a multi-result call.
func (fl *funcLower) callResultTuple(e *ast.CallExpr) *types.Tuple {
	if tv, ok := fl.info.Types[e]; ok {
		if tup, ok := tv.Type.(*types.Tuple); ok {
			return tup
		}
	}
	if sig := fl.funcValueSig(e.Fun); sig != nil && sig.Results().Len() > 1 {
		return sig.Results()
	}
	gos := fl.callResultGoTypes(e)
	if len(gos) > 1 {
		vars := make([]*types.Var, len(gos))
		for i, t := range gos {
			vars[i] = types.NewVar(token.NoPos, nil, "", t)
		}
		return types.NewTuple(vars...)
	}
	return nil
}

// callResultGoTypes returns the Go result types of a call expression.
func (fl *funcLower) callResultGoTypes(e *ast.CallExpr) []types.Type {
	if tv, ok := fl.info.Types[e]; ok {
		if tup, ok := tv.Type.(*types.Tuple); ok {
			out := make([]types.Type, tup.Len())
			for i := 0; i < tup.Len(); i++ {
				out[i] = tup.At(i).Type()
			}
			return out
		}
		if tv.Type != nil {
			return []types.Type{tv.Type}
		}
	}
	if sig := fl.funcValueSig(e.Fun); sig != nil {
		out := make([]types.Type, sig.Results().Len())
		for i := 0; i < sig.Results().Len(); i++ {
			out[i] = sig.Results().At(i).Type()
		}
		return out
	}
	if id := identOf(e.Fun); id != nil {
		if obj, _ := fl.info.Uses[id].(*types.Func); obj != nil {
			sig, _ := obj.Type().(*types.Signature)
			if sig != nil {
				if len(fl.pkg.subst) > 0 {
					if s, ok := fl.pkg.subst.Apply(sig).(*types.Signature); ok {
						sig = s
					}
				}
				out := make([]types.Type, sig.Results().Len())
				for i := 0; i < sig.Results().Len(); i++ {
					out[i] = sig.Results().At(i).Type()
				}
				return out
			}
		}
	}
	if sel, ok := e.Fun.(*ast.SelectorExpr); ok {
		if s := fl.info.Selections[sel]; s != nil {
			if fn, ok := s.Obj().(*types.Func); ok {
				sig := fn.Type().(*types.Signature)
				out := make([]types.Type, sig.Results().Len())
				for i := 0; i < sig.Results().Len(); i++ {
					out[i] = sig.Results().At(i).Type()
				}
				return out
			}
		}
		if id, ok := sel.X.(*ast.Ident); ok {
			if _, ok := fl.info.Uses[id].(*types.PkgName); ok {
				if fn, ok := fl.info.Uses[sel.Sel].(*types.Func); ok {
					sig := fn.Type().(*types.Signature)
					out := make([]types.Type, sig.Results().Len())
					for i := 0; i < sig.Results().Len(); i++ {
						out[i] = sig.Results().At(i).Type()
					}
					return out
				}
			}
		}
	}
	return nil
}

// convertToIface boxes a concrete (or interface) value into wantIface.
func (fl *funcLower) convertToIface(e ast.Expr, src types.Type, dst types.Type, want ir.Type) (ir.Expr, []ir.Stmt, error) {
	if src == nil || isUntypedNil(src) || isNilIdent(e) {
		return &ir.Instr{Op: ir.OpRefNull, Type: typeIface}, nil, nil
	}
	if isIface(src) {
		// Interface → interface: assert / re-wrap via descriptor itable vector.
		// For M4: if identical underlying, pass through; else assert to target.
		x, stmts, err := fl.expr(e, typeIface)
		if err != nil {
			return nil, nil, err
		}
		if types.Identical(src.Underlying(), dst.Underlying()) {
			return x, stmts, nil
		}
		// Named empty iface (e.g. type E[T any] interface{}): same as any —
		// keep the dynamic type/itab so a later concrete assert works
		// (typeparam/issue47925b). Do not cascade over empty itabs.
		if dstIface, ok := types.Unalias(dst).Underlying().(*types.Interface); ok && dstIface.Empty() {
			return x, stmts, nil
		}
		// iface→iface conversion (assignment), not a type assertion: a nil
		// source becomes a nil destination without panicking (convert1/2).
		return &ir.Instr{
			Op:     ir.OpIfaceAssert,
			Type:   typeIface,
			Global: desc.TypeKey(dst),
			Str:    "iface.conv",
			Args:   []ir.Expr{x},
		}, stmts, nil
	}

	srcIR, err := fl.mapType(src)
	if err != nil {
		return nil, nil, fl.errorf(e, "%v", err)
	}
	x, stmts, err := fl.expr(e, srcIR)
	if err != nil {
		return nil, nil, err
	}
	// Boxing a struct or array must not alias the source. A later assignment
	// copies in place, and the interface would otherwise observe that write.
	if needsValueClone(src) {
		cloned, cst, cerr := fl.cloneIfValue(x, src)
		if cerr != nil {
			return nil, nil, cerr
		}
		stmts = append(stmts, cst...)
		x = cloned
	}

	// Ensure mono instances for methods of a generic concrete type so itab
	// wrappers have a real call target (IteratorFunc[T].Iterate, etc.).
	if err := fl.ensureIfaceMethodInstances(src, dst); err != nil {
		return nil, nil, err
	}

	// Untyped nil / typed nil pointer → may still build non-nil iface with null data.
	box := boxKind(src)
	itab := desc.ItabGlobal(dst, src)
	return &ir.Instr{
		Op:     ir.OpIfaceMake,
		Type:   typeIface,
		Global: itab,
		Str:    "type:" + desc.TypeKey(src),
		Field:  box,
		Args:   []ir.Expr{x},
	}, stmts, nil
}

// ensureIfaceMethodInstances records mono specializations for methods of a
// generic concrete src so itab wrappers have real call targets. When dst is a
// non-empty interface, only those methods are ensured; for empty interface
// (or unknown dst), ensure every method in src's method set that needs mono —
// later type-asserts rebuild itabs that call those methods (genembed).
func (fl *funcLower) ensureIfaceMethodInstances(src, dst types.Type) error {
	if fl.pkg == nil || fl.pkg.mono == nil {
		return nil
	}
	concrete := src
	if p, ok := types.Unalias(src).(*types.Pointer); ok {
		concrete = p.Elem()
	}
	named, _ := types.Unalias(concrete).(*types.Named)
	if named == nil || named.TypeArgs().Len() == 0 {
		return nil
	}
	if named.Origin().TypeParams().Len() == 0 {
		return nil
	}
	ms := types.NewMethodSet(src)
	iface, _ := types.Unalias(dst).Underlying().(*types.Interface)
	ensureSel := func(sel *types.Selection) error {
		if sel == nil {
			return nil
		}
		fn, ok := sel.Obj().(*types.Func)
		if !ok {
			return nil
		}
		if origin := fn.Origin(); origin != nil {
			fn = origin
		}
		if !methodNeedsMono(fn) {
			return nil
		}
		recv := methodDeclaringRecv(src, sel)
		if recv == nil {
			recv = fn.Type().(*types.Signature).Recv().Type()
		}
		if _, err := fl.pkg.mono.EnsureMethod(fn, recv); err != nil {
			return fmt.Errorf("mono method %s: %w", fn.Name(), err)
		}
		return nil
	}
	if iface != nil && !iface.Empty() {
		for i := 0; i < iface.NumMethods(); i++ {
			m := iface.Method(i)
			sel := ms.Lookup(m.Pkg(), m.Name())
			if sel == nil {
				sel = types.NewMethodSet(types.NewPointer(concrete)).Lookup(m.Pkg(), m.Name())
			}
			if err := ensureSel(sel); err != nil {
				return err
			}
		}
		return nil
	}
	for i := 0; i < ms.Len(); i++ {
		if err := ensureSel(ms.At(i)); err != nil {
			return err
		}
	}
	return nil
}

// methodDeclaringRecv returns the receiver type to pass to EnsureMethod: the
// (possibly embedded) declaring type with concrete type args. For promoted
// methods (A embeds B), this is *B[T] / B[T], not A.
func methodDeclaringRecv(src types.Type, sel *types.Selection) types.Type {
	if sel == nil {
		return src
	}
	idx := sel.Index()
	ty := src
	if len(idx) > 1 {
		for _, fi := range idx[:len(idx)-1] {
			if p, ok := types.Unalias(ty).(*types.Pointer); ok {
				ty = p.Elem()
			}
			st, ok := types.Unalias(ty).Underlying().(*types.Struct)
			if !ok || fi < 0 || fi >= st.NumFields() {
				return src
			}
			ty = st.Field(fi).Type()
		}
	}
	fn, ok := sel.Obj().(*types.Func)
	if !ok {
		return ty
	}
	origin := fn.Origin()
	if origin == nil {
		origin = fn
	}
	origRecv := origin.Type().(*types.Signature).Recv().Type()
	if _, wantPtr := types.Unalias(origRecv).(*types.Pointer); wantPtr {
		if _, isPtr := types.Unalias(ty).(*types.Pointer); !isPtr {
			ty = types.NewPointer(ty)
		}
	}
	return ty
}

func boxKind(t types.Type) string {
	t = types.Unalias(t)
	if isIface(t) {
		return "iface"
	}
	// js.Value is externref: it is not in the anyref hierarchy, so box it
	// in $go.box.extern rather than ref.cast anyref.
	if isJSValueType(t) {
		return "extern"
	}
	switch u := t.Underlying().(type) {
	case *types.Basic:
		switch u.Kind() {
		case types.Bool, types.Int, types.Int8, types.Int16, types.Int32,
			types.Uint, types.Uint8, types.Uint16, types.Uint32, types.Uintptr:
			return "i32"
		case types.Int64, types.Uint64:
			return "i64"
		case types.Float32:
			return "f32"
		case types.Float64:
			return "f64"
		case types.String:
			return "ref"
		case types.UntypedNil:
			return "nil"
		}
	case *types.Pointer, *types.Slice, *types.Map, *types.Chan, *types.Signature:
		return "ref"
	case *types.Struct:
		return "ref"
	case *types.Array:
		return "ref"
	}
	if _, ok := t.(*types.Named); ok {
		return boxKind(t.Underlying())
	}
	return "ref"
}

func isIface(t types.Type) bool {
	if t == nil {
		return false
	}
	_, ok := types.Unalias(t).Underlying().(*types.Interface)
	return ok
}

func isTypeParam(t types.Type) bool {
	if t == nil {
		return false
	}
	_, ok := types.Unalias(t).(*types.TypeParam)
	return ok
}

func (fl *funcLower) maybeBox(e ast.Expr, src types.Type, want ir.Type, x ir.Expr, stmts []ir.Stmt) (ir.Expr, []ir.Stmt, error) {
	if want == nil || src == nil {
		return x, stmts, nil
	}
	wantIface := false
	if r, ok := want.(*ir.Ref); ok && r.Named == "$go.iface" {
		wantIface = true
	}
	if !wantIface {
		return x, stmts, nil
	}
	if isIface(src) {
		return x, stmts, nil
	}
	// Need destination interface type — recover from want context via go type of e's assign.
	// Caller should use convertToIface with explicit dst. Here we cannot know which iface.
	return x, stmts, nil
}

func (fl *funcLower) typeAssert(e *ast.TypeAssertExpr, want ir.Type, commaOk bool) (ir.Expr, []ir.Stmt, error) {
	x, stmts, err := fl.expr(e.X, typeIface)
	if err != nil {
		return nil, nil, err
	}
	assertTo := fl.typeOf(e.Type)
	if assertTo == nil {
		return nil, nil, fl.errorf(e.Type, "no type for assertion")
	}
	// Named empty iface (type E[T] interface{}): keep dynamic type like any.
	if dstIface, ok := types.Unalias(assertTo).Underlying().(*types.Interface); ok && dstIface.Empty() {
		if !commaOk {
			return x, stmts, nil
		}
		// comma-ok: reuse iface assert path with any key so expand short-circuits.
		assertTo = types.Universe.Lookup("any").Type()
	}
	dstIR, err := fl.mapType(assertTo)
	if err != nil {
		return nil, nil, fl.errorf(e.Type, "%v", err)
	}
	str := "concrete"
	if isIface(assertTo) {
		str = "iface"
	}
	if commaOk {
		str += ",ok"
	}
	in := &ir.Instr{
		Op:     ir.OpIfaceAssert,
		Type:   dstIR,
		Global: desc.TypeKey(assertTo),
		Str:    str,
		Args:   []ir.Expr{x},
	}
	// Source iface display for nil-assert panics (mdempsky/16).
	if src := fl.typeOf(e.X); src != nil && isIface(src) {
		in.Field = typeAssertDisplaySubst(src, fl.pkg)
	}
	if commaOk {
		in.I32 = 1
	}
	return in, stmts, nil
}

// typeAssertDisplay formats t like gc panic text: "interface { M() main.T }",
// "main.T". Qualifier uses package Name (not Path) to match gotestcase→main.
func typeAssertDisplay(t types.Type) string {
	return typeAssertDisplaySubst(t, nil)
}

func typeAssertDisplaySubst(t types.Type, pkg *pkgLower) string {
	if t == nil {
		return ""
	}
	q := func(p *types.Package) string {
		if p == nil {
			return ""
		}
		return p.Name()
	}
	// Substitute type params in the printed form without rebuilding the
	// go/types.Interface (Complete can recurse via Apply elsewhere).
	s := types.TypeString(t, func(p *types.Package) string {
		return q(p)
	})
	if pkg != nil && len(pkg.subst) > 0 {
		for tp, conc := range pkg.subst {
			if tp == nil || conc == nil {
				continue
			}
			from := tp.String() // e.g. "T"
			to := types.TypeString(conc, q)
			if from != "" && to != "" && from != to {
				s = replaceTypeParamName(s, from, to)
			}
		}
	}
	if strings.HasPrefix(s, "interface{") {
		s = "interface { " + strings.TrimPrefix(s, "interface{")
		s = strings.TrimSuffix(s, "}") + " }"
	}
	return s
}

// replaceTypeParamName replaces standalone type-param identifiers in a
// TypeString (word boundaries) so T → main.T without touching main.T itself.
// Skips method names (identifier followed by '('), e.g. interface{T() T}.
func replaceTypeParamName(s, from, to string) string {
	if from == "" || from == to {
		return s
	}
	var b strings.Builder
	for i := 0; i < len(s); {
		if strings.HasPrefix(s[i:], from) {
			beforeOK := i == 0 || !isTypeNameByte(s[i-1])
			after := i + len(from)
			afterOK := after >= len(s) || !isTypeNameByte(s[after])
			// Method name in interface{M() …}: do not rewrite M.
			notMethod := after >= len(s) || s[after] != '('
			if beforeOK && afterOK && notMethod {
				b.WriteString(to)
				i = after
				continue
			}
		}
		b.WriteByte(s[i])
		i++
	}
	return b.String()
}

func isTypeNameByte(c byte) bool {
	return c == '_' || c == '.' ||
		(c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9')
}

func (fl *funcLower) ifaceCall(e *ast.CallExpr, fun *ast.SelectorExpr, sel *types.Selection) (ir.Expr, []ir.Stmt, error) {
	ex, stmts, err := fl.ifaceCallLower(e, fun, sel)
	if err == nil {
		p := fl.goPos(callAttrPos(e))
		attachPosExpr(ex, p)
		attachPosStmts(stmts, p)
	}
	return ex, stmts, err
}

func (fl *funcLower) ifaceCallLower(e *ast.CallExpr, fun *ast.SelectorExpr, sel *types.Selection) (ir.Expr, []ir.Stmt, error) {
	fn := sel.Obj().(*types.Func)
	exprTy := fl.typeOf(fun.X)
	ifaceType := selectionRecvType(exprTy, sel)
	if !isIface(ifaceType) {
		// Direct interface value (no embedding path).
		ifaceType = exprTy
	}
	if !isIface(ifaceType) {
		// Concrete receiver with promoted iface method (e.g. mono of
		// conn.Hello where T became *PoolConn{Conn}): use the method's
		// declared interface type and extract the embedded field.
		if r := fn.Type().(*types.Signature).Recv(); r != nil && isIface(r.Type()) {
			ifaceType = r.Type()
		}
	}
	if fl.pkg != nil && len(fl.pkg.subst) > 0 && ifaceType != nil {
		ifaceType = fl.pkg.subst.Apply(ifaceType)
	}
	if !isIface(ifaceType) {
		return nil, nil, fl.errorf(fun, "internal: ifaceCall on non-interface")
	}
	recv, stmts, err := fl.ifaceMethodRecv(fun.X, sel, fn, exprTy, ifaceType)
	if err != nil {
		return nil, nil, err
	}
	sig := fn.Type().(*types.Signature)
	// After mono, origin methods on B[T] still mention type params whose
	// Underlying is the constraint iface — Apply so Work(T) becomes
	// Work(string) and we do not box the arg as any (typeparam/issue48047).
	if fl.pkg != nil && len(fl.pkg.subst) > 0 {
		if s, ok := fl.pkg.subst.Apply(sig).(*types.Signature); ok {
			sig = s
		}
	}
	// Pack variadic args into the ... slice the same way as direct calls
	// (ddd.go: i.Sum(2,3,5,7) → Sum(...int) takes one []int, not N i32s).
	callArgs, astmts, err := fl.lowerArgsWithSig(e, sig)
	if err != nil {
		return nil, nil, err
	}
	stmts = append(stmts, astmts...)
	args := append([]ir.Expr{recv}, callArgs...)
	var res ir.Type
	if sig.Results().Len() > 0 {
		var err error
		res, err = fl.mapType(sig.Results().At(0).Type())
		if err != nil {
			return nil, nil, fl.errorf(e, "iface call result: %v", err)
		}
	}
	// Prefer the type-checked call expression type when present.
	if ct := fl.typeOf(e); ct != nil && !isIface(ct) {
		if mapped, err := fl.mapType(ct); err == nil {
			res = mapped
		}
	}
	return makeIfaceCall(fn, ifaceType, args, res), stmts, nil
}

// makeIfaceCall builds an OpIfaceCall through the itable for ifaceType.
func makeIfaceCall(fn *types.Func, ifaceType types.Type, args []ir.Expr, res ir.Type) ir.Expr {
	ifaceKey := desc.TypeKey(ifaceType)
	iface, _ := types.Unalias(ifaceType).Underlying().(*types.Interface)
	san := desc.Sanitize(ifaceKey)
	idx := 0
	if iface != nil {
		idx = methodIndex(iface, fn)
	}
	return &ir.Instr{
		Op:     ir.OpIfaceCall,
		Type:   res,
		Type2:  &ir.Ref{Named: "$go.itabtype." + san},
		Global: ifaceKey, // so desc emits itabtype even without a concrete itab
		Func:   fn.Name(),
		Field:  itoa(idx),
		Str:    "$go.ifacefn." + san + "." + fn.Name(),
		Args:   args,
	}
}

// selectionRecvType walks Selection.Index embedding fields on base and returns
// the type that holds the method (the last type before the method index).
func selectionRecvType(base types.Type, sel *types.Selection) types.Type {
	if base == nil || sel == nil {
		return base
	}
	ty := base
	idx := sel.Index()
	if len(idx) <= 1 {
		return ty
	}
	for _, fi := range idx[:len(idx)-1] {
		if p, ok := types.Unalias(ty).(*types.Pointer); ok {
			ty = p.Elem()
		}
		st := structOf(ty)
		if st == nil || fi < 0 || fi >= st.NumFields() {
			return base
		}
		ty = st.Field(fi).Type()
	}
	return ty
}

// ifaceMethodRecv lowers the interface receiver for an iface call, following
// Selection.Index when it encodes embedding, or LookupFieldOrMethod when mono
// left a type-param Index on a concrete type that embeds the interface.
func (fl *funcLower) ifaceMethodRecv(x ast.Expr, sel *types.Selection, fn *types.Func, exprTy, ifaceType types.Type) (ir.Expr, []ir.Stmt, error) {
	if landed := selectionRecvType(exprTy, sel); isIface(landed) || isIface(exprTy) {
		return fl.methodRecvSel(x, sel, ifaceType, typeIface)
	}
	// Rebuild embedding path from the concrete type.
	if exprTy != nil && !isIface(exprTy) {
		_, index, _ := types.LookupFieldOrMethod(exprTy, true, fn.Pkg(), fn.Name())
		if len(index) > 1 {
			return fl.methodRecvByIndex(x, exprTy, index[:len(index)-1], typeIface)
		}
	}
	return fl.methodRecvSel(x, sel, ifaceType, typeIface)
}

// methodRecvByIndex walks embedding field indices (not including the method
// index) starting from expression x of type base.
func (fl *funcLower) methodRecvByIndex(x ast.Expr, base types.Type, fields []int, want ir.Type) (ir.Expr, []ir.Stmt, error) {
	cur, stmts, err := fl.expr(x, nil)
	if err != nil {
		return nil, nil, err
	}
	ty := base
	if p, ok := types.Unalias(ty).(*types.Pointer); ok {
		ty = p.Elem()
	}
	for _, fi := range fields {
		st := structOf(ty)
		if st == nil || fi < 0 || fi >= st.NumFields() {
			return nil, nil, fl.errorf(x, "iface embedding index %d out of range for %s", fi, ty)
		}
		fld := st.Field(fi)
		stName := ""
		if irt, err := fl.mapType(ty); err == nil {
			stName = refTypeName(irt)
		}
		if stName == "" {
			return nil, nil, fl.errorf(x, "no IR type for %s", ty)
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
	_ = want
	return cur, stmts, nil
}

// concreteMethod looks up fn's name on a concrete (non-interface) receiver.
// Used when a type-param / constraint selection still points at the interface
// method after monomorphization substituted a concrete type.
func concreteMethod(recv types.Type, abstract *types.Func) *types.Func {
	if recv == nil || abstract == nil || isIface(recv) {
		return nil
	}
	obj, _, _ := types.LookupFieldOrMethod(recv, true, abstract.Pkg(), abstract.Name())
	fn, ok := obj.(*types.Func)
	if !ok || fn == nil {
		return nil
	}
	if sig, _ := fn.Type().(*types.Signature); sig != nil && sig.Recv() != nil && isIface(sig.Recv().Type()) {
		// Still an interface method (e.g. embedded iface field) — not concrete.
		return nil
	}
	return fn
}

func methodIndex(iface *types.Interface, fn *types.Func) int {
	for i := 0; i < iface.NumMethods(); i++ {
		if iface.Method(i).Name() == fn.Name() {
			return i
		}
	}
	return 0
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var b [16]byte
	i := len(b)
	for n > 0 {
		i--
		b[i] = byte('0' + n%10)
		n /= 10
	}
	return string(b[i:])
}

func (fl *funcLower) ifaceCompare(e *ast.BinaryExpr, op token.Token) (ir.Expr, []ir.Stmt, error) {
	xt, yt := fl.typeOf(e.X), fl.typeOf(e.Y)
	xNil := isNilIdent(e.X)
	yNil := isNilIdent(e.Y)

	if xNil && yNil {
		v := int64(1)
		if op == token.NEQ {
			v = 0
		}
		return fl.i32const(v), nil, nil
	}
	if yNil {
		x, stmts, err := fl.expr(e.X, typeIface)
		if err != nil {
			return nil, nil, err
		}
		isnull := &ir.Instr{Op: ir.OpRefIsNull, Args: []ir.Expr{x}}
		if op == token.NEQ {
			isnull = &ir.Instr{Op: ir.OpI32Eqz, Args: []ir.Expr{isnull}}
		}
		return isnull, stmts, nil
	}
	if xNil {
		y, stmts, err := fl.expr(e.Y, typeIface)
		if err != nil {
			return nil, nil, err
		}
		isnull := &ir.Instr{Op: ir.OpRefIsNull, Args: []ir.Expr{y}}
		if op == token.NEQ {
			isnull = &ir.Instr{Op: ir.OpI32Eqz, Args: []ir.Expr{isnull}}
		}
		return isnull, stmts, nil
	}

	// Concrete operands (e.g. err != ErrRange where ErrRange is a named int)
	// must be boxed into an interface before iface.eq.
	x, xstmts, err := fl.ifaceCompareOperand(e.X, xt)
	if err != nil {
		return nil, nil, err
	}
	y, ystmts, err := fl.ifaceCompareOperand(e.Y, yt)
	if err != nil {
		return nil, nil, err
	}
	stmts := append(xstmts, ystmts...)
	eq := &ir.Instr{
		Op:   ir.OpConv,
		Type: ir.TypeI32,
		Str:  "iface.eq",
		Args: []ir.Expr{x, y},
	}
	if op == token.NEQ {
		return &ir.Instr{Op: ir.OpI32Eqz, Args: []ir.Expr{eq}}, stmts, nil
	}
	return eq, stmts, nil
}

// structCompare lowers struct == / != via $go.eq.* (field-wise, blanks ignored).
func (fl *funcLower) structCompare(e *ast.BinaryExpr, op token.Token) (ir.Expr, []ir.Stmt, error) {
	xt := fl.typeOf(e.X)
	if xt == nil {
		return nil, nil, fl.errorf(e, "struct compare: missing type")
	}
	// Structs with no comparable fields are always equal, but operands must
	// still be evaluated (*nil panics — issue23837).
	if st, ok := types.Unalias(xt).Underlying().(*types.Struct); ok && !structHasComparableField(st) {
		v := int64(1)
		if op == token.NEQ {
			v = 0
		}
		x, xstmts, err := fl.expr(e.X, nil)
		if err != nil {
			return nil, nil, err
		}
		y, ystmts, err := fl.expr(e.Y, nil)
		if err != nil {
			return nil, nil, err
		}
		_ = x
		_ = y
		return fl.i32const(v), append(xstmts, ystmts...), nil
	}
	x, xstmts, err := fl.expr(e.X, nil)
	if err != nil {
		return nil, nil, err
	}
	y, ystmts, err := fl.expr(e.Y, nil)
	if err != nil {
		return nil, nil, err
	}
	stmts := append(xstmts, ystmts...)
	eq := fl.valueEqCall(xt, x, y)
	if op == token.NEQ {
		return &ir.Instr{Op: ir.OpI32Eqz, Args: []ir.Expr{eq}}, stmts, nil
	}
	return eq, stmts, nil
}

// arrayCompare lowers [N]T == / != via $go.eq.* (element-wise, not ref identity).
func (fl *funcLower) arrayCompare(e *ast.BinaryExpr, op token.Token) (ir.Expr, []ir.Stmt, error) {
	xt := fl.typeOf(e.X)
	if xt == nil {
		return nil, nil, fl.errorf(e, "array compare: missing type")
	}
	if arr, ok := types.Unalias(xt).Underlying().(*types.Array); ok && arr.Len() == 0 {
		v := int64(1)
		if op == token.NEQ {
			v = 0
		}
		x, xstmts, err := fl.expr(e.X, nil)
		if err != nil {
			return nil, nil, err
		}
		y, ystmts, err := fl.expr(e.Y, nil)
		if err != nil {
			return nil, nil, err
		}
		_ = x
		_ = y
		return fl.i32const(v), append(xstmts, ystmts...), nil
	}
	x, xstmts, err := fl.expr(e.X, nil)
	if err != nil {
		return nil, nil, err
	}
	y, ystmts, err := fl.expr(e.Y, nil)
	if err != nil {
		return nil, nil, err
	}
	stmts := append(xstmts, ystmts...)
	eq := fl.valueEqCall(xt, x, y)
	if op == token.NEQ {
		return &ir.Instr{Op: ir.OpI32Eqz, Args: []ir.Expr{eq}}, stmts, nil
	}
	return eq, stmts, nil
}

// valueEqCall returns i32 equality of two already-lowered values of goTy
// (array/struct via $go.eq.*, not ref identity). Used by == and switch cases.
func (fl *funcLower) valueEqCall(goTy types.Type, x, y ir.Expr) ir.Expr {
	anyT := &ir.Ref{Null: true, Heap: ir.HeapAny}
	typeKey := desc.TypeKey(goTy)
	eqName := "$go.eq." + desc.Sanitize(typeKey)
	return &ir.Instr{Op: ir.OpCall, Func: eqName, Global: typeKey, Args: []ir.Expr{
		&ir.Instr{Op: ir.OpRefCast, Type: anyT, Args: []ir.Expr{x}},
		&ir.Instr{Op: ir.OpRefCast, Type: anyT, Args: []ir.Expr{y}},
	}}
}

func structHasComparableField(st *types.Struct) bool {
	for i := 0; i < st.NumFields(); i++ {
		f := st.Field(i)
		if f.Name() == "_" {
			continue
		}
		if isZeroSize(f.Type()) {
			continue
		}
		return true
	}
	return false
}

// ifaceCompareOperand lowers one side of an interface ==/!=, boxing concretes.
func (fl *funcLower) ifaceCompareOperand(e ast.Expr, src types.Type) (ir.Expr, []ir.Stmt, error) {
	if src == nil || isUntypedNil(src) || isNilIdent(e) {
		return &ir.Instr{Op: ir.OpRefNull, Type: typeIface}, nil, nil
	}
	if isIface(src) {
		return fl.expr(e, typeIface)
	}
	// Prefer the interface type of the other side when available; empty
	// interface is correct for error and any comparisons.
	dst := types.Universe.Lookup("any").Type()
	return fl.convertToIface(e, src, dst, typeIface)
}

func isNilIdent(e ast.Expr) bool {
	id, ok := e.(*ast.Ident)
	return ok && id.Name == "nil"
}

// coerceExpr lowers e and converts to dstGo when assigning/passing to an interface.
func (fl *funcLower) coerceExpr(e ast.Expr, dstGo types.Type, want ir.Type) (ir.Expr, []ir.Stmt, error) {
	src := fl.typeOf(e)
	// Apply mono subst so type params (whose Underlying is a constraint
	// interface) are not mistaken for real interface destinations.
	if dstGo != nil && fl.pkg != nil && len(fl.pkg.subst) > 0 {
		dstGo = fl.pkg.subst.Apply(dstGo)
	}
	if dstGo != nil && isIface(dstGo) {
		if src == nil || isUntypedNil(src) {
			return &ir.Instr{Op: ir.OpRefNull, Type: typeIface}, nil, nil
		}
		if !isIface(src) || !types.Identical(src.Underlying(), dstGo.Underlying()) {
			return fl.convertToIface(e, src, dstGo, typeIface)
		}
	}
	// nil → slice/map/chan/pointer/func/unsafe.Pointer
	if (src == nil || isUntypedNil(src)) && want != nil {
		if r, ok := want.(*ir.Ref); ok {
			return &ir.Instr{Op: ir.OpRefNull, Type: r}, nil, nil
		}
	}
	return fl.expr(e, want)
}

func isUntypedNil(t types.Type) bool {
	b, ok := t.(*types.Basic)
	return ok && b.Kind() == types.UntypedNil
}

// isUntypedBasic reports whether t is an untyped basic type (int/float/complex/…).
func isUntypedBasic(t types.Type) bool {
	b, ok := t.(*types.Basic)
	return ok && b.Info()&types.IsUntyped != 0
}
