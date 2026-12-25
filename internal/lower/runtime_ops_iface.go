package lower

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/achille-roussel/wasmgc-go/internal/ir"
)

func (rt *runtimeLower) expandIfaceMake(s *ir.Assign, in *ir.Instr, n *int) ([]ir.Stmt, error) {
	var pre []ir.Stmt
	val, p, err := rt.rewriteExpr(in.Args[0], n)
	if err != nil {
		return nil, err
	}
	pre = append(pre, p...)

	itabG := in.Global
	if itabG == "" {
		return nil, fmt.Errorf("iface.make: missing itab global")
	}
	box := in.Field
	if box == "" {
		box = "ref"
	}

	itabT := rt.newVar("itab", &ir.Ref{Named: "$go.itab"})
	dataT := rt.newVar("data", &ir.Ref{Null: true, Heap: ir.HeapAny})
	pre = append(pre, &ir.VarDef{Var: itabT}, &ir.VarDef{Var: dataT})

	// global.get may be a subtype of $go.itab; cast up for iface field.
	pre = append(pre, assignV(itabT, &ir.Instr{
		Op:   ir.OpRefCast,
		Type: &ir.Ref{Named: "$go.itab"},
		Args: []ir.Expr{&ir.Instr{Op: ir.OpGlobalGet, Global: itabG}},
	}))

	anyTy := &ir.Ref{Null: true, Heap: ir.HeapAny}
	asAny := func(ex ir.Expr) ir.Expr {
		return &ir.Instr{Op: ir.OpRefCast, Type: anyTy, Args: []ir.Expr{ex}}
	}
	switch box {
	case "nil":
		pre = append(pre, assignV(dataT, &ir.Instr{Op: ir.OpRefNull, Type: anyTy}))
	case "i32":
		pre = append(pre, assignV(dataT, asAny(&ir.Instr{
			Op:   ir.OpStructNew,
			Type: &ir.Ref{Named: "$go.box.i32"},
			Args: []ir.Expr{val},
		})))
	case "i64":
		pre = append(pre, assignV(dataT, asAny(&ir.Instr{
			Op:   ir.OpStructNew,
			Type: &ir.Ref{Named: "$go.box.i64"},
			Args: []ir.Expr{val},
		})))
	case "f32":
		pre = append(pre, assignV(dataT, asAny(&ir.Instr{
			Op:   ir.OpStructNew,
			Type: &ir.Ref{Named: "$go.box.f32"},
			Args: []ir.Expr{val},
		})))
	case "f64":
		pre = append(pre, assignV(dataT, asAny(&ir.Instr{
			Op:   ir.OpStructNew,
			Type: &ir.Ref{Named: "$go.box.f64"},
			Args: []ir.Expr{val},
		})))
	case "extern":
		rt.ensureBoxExtern()
		pre = append(pre, assignV(dataT, asAny(&ir.Instr{
			Op:   ir.OpStructNew,
			Type: &ir.Ref{Named: "$go.box.extern"},
			Args: []ir.Expr{val},
		})))
	default: // ref — already a reference; bitcast to any
		pre = append(pre, assignV(dataT, asAny(val)))
	}

	pre = append(pre, &ir.Assign{
		Lhs: s.Lhs,
		Rhs: &ir.Instr{
			Op:   ir.OpStructNew,
			Type: typeIface,
			Args: []ir.Expr{useV(itabT), useV(dataT)},
		},
	})
	return pre, nil
}

func (rt *runtimeLower) expandIfaceCall(s *ir.Assign, in *ir.Instr, n *int) ([]ir.Stmt, error) {
	if len(in.Args) < 1 {
		return nil, fmt.Errorf("iface.call: no receiver")
	}
	var pre []ir.Stmt
	recv, p, err := rt.rewriteExpr(in.Args[0], n)
	if err != nil {
		return nil, err
	}
	pre = append(pre, p...)
	var args []ir.Expr
	for _, a := range in.Args[1:] {
		ex, p, err := rt.rewriteExpr(a, n)
		if err != nil {
			return nil, err
		}
		pre = append(pre, p...)
		args = append(args, ex)
	}

	ifaceTy := typeIface
	itabTy := in.Type2
	if itabTy == nil {
		itabTy = &ir.Ref{Named: "$go.itab"}
	}
	methodIdx := 0
	if in.Field != "" {
		methodIdx, _ = strconv.Atoi(in.Field)
	}
	// itab field 0 is type; methods start at 1
	fieldName := fmt.Sprintf("m%d", methodIdx)
	sigName := in.Str
	if sigName == "" {
		return nil, fmt.Errorf("iface.call: missing funcref type")
	}

	ifaceV := rt.newVar("ifc", ifaceTy)
	itabV := rt.newVar("itb", itabTy)
	dataV := rt.newVar("dat", &ir.Ref{Null: true, Heap: ir.HeapAny})
	fnV := rt.newVar("fn", &ir.Ref{Named: sigName})
	for _, v := range []*ir.Var{ifaceV, itabV, dataV, fnV} {
		pre = append(pre, &ir.VarDef{Var: v})
	}
	pre = append(pre, assignV(ifaceV, recv))
	// Nil interface method call must panic recoverably (issue15975/6055),
	// not trap on struct.get of a null $go.iface.
	pre = append(pre, &ir.If{
		Cond: &ir.Instr{Op: ir.OpRefIsNull, Args: []ir.Expr{useV(ifaceV)}},
		Then: &ir.Seq{Stmts: []ir.Stmt{
			&ir.ExprStmt{X: &ir.Instr{Op: ir.OpCall, Func: "runtime.panicNil"}},
			&ir.Unreachable{},
		}},
	})
	pre = append(pre, assignV(itabV, &ir.Instr{
		Op:   ir.OpRefCast,
		Type: itabTy,
		Args: []ir.Expr{&ir.Instr{Op: ir.OpStructGet, Type: ifaceTy, Field: "itab", Args: []ir.Expr{useV(ifaceV)}}},
	}))
	pre = append(pre, assignV(dataV, &ir.Instr{
		Op: ir.OpStructGet, Type: ifaceTy, Field: "data", Args: []ir.Expr{useV(ifaceV)},
	}))
	pre = append(pre, assignV(fnV, &ir.Instr{
		Op: ir.OpStructGet, Type: itabTy, Field: fieldName, Args: []ir.Expr{useV(itabV)},
	}))

	callArgs := []ir.Expr{useV(dataV)}
	callArgs = append(callArgs, args...)
	callArgs = append(callArgs, useV(fnV))
	call := &ir.Instr{
		Op:   ir.OpCallRef,
		Type: &ir.Ref{Named: sigName},
		Args: callArgs,
	}
	var resTys []ir.Type
	if td := rt.mod.LookupType(sigName); td != nil {
		resTys = td.Results
	}
	// Void methods (e.g. Formatter.Format) must be ExprStmt; assigning
	// leaves local.set with an empty stack.
	if len(resTys) == 0 || s == nil || len(s.Lhs) == 0 {
		pre = append(pre, &ir.ExprStmt{X: call})
		return pre, nil
	}
	// Ensure LHS temps carry real result types (codegen defaults nil → i32).
	lhs := make([]ir.Dest, len(s.Lhs))
	for i := range s.Lhs {
		resTy := in.Type
		if i < len(resTys) && resTys[i] != nil {
			resTy = resTys[i]
		} else if i > 0 {
			resTy = nil
		}
		if resTy == nil {
			resTy = &ir.Ref{Named: "$go.iface"} // last-resort for iface results
		}
		lhs[i] = s.Lhs[i]
		if lhs[i].Temp != nil {
			nt := &ir.Temp{Name: lhs[i].Temp.Name, Typ: resTy}
			lhs[i].Temp = nt
			lhs[i].Name = nt.Name
		}
		if lhs[i].Var != nil {
			lhs[i].Var.Typ = resTy
		}
	}
	pre = append(pre, &ir.Assign{Lhs: lhs, Rhs: call})
	return pre, nil
}

func (rt *runtimeLower) expandIfaceAssert(s *ir.Assign, in *ir.Instr, n *int) ([]ir.Stmt, error) {
	var pre []ir.Stmt
	recv, p, err := rt.rewriteExpr(in.Args[0], n)
	if err != nil {
		return nil, err
	}
	pre = append(pre, p...)

	str := in.Str
	typeKey := in.Global
	typeGlobal := "$go.type." + strings.TrimPrefix(typeKey, "$go.type.")

	ifaceTy := typeIface
	ifaceV := rt.newVar("ia", ifaceTy)
	pre = append(pre, &ir.VarDef{Var: ifaceV}, assignV(ifaceV, recv))

	if str == "test" {
		// Returns i32 ok only (concrete type identity).
		ok := rt.assertTest(ifaceV, typeGlobal)
		pre = append(pre, ok.pre...)
		pre = append(pre, &ir.Assign{Lhs: s.Lhs, Rhs: ok.ok})
		return pre, nil
	}
	if str == "iface,test" {
		// Interface type-switch guard: true when some itab for J matches.
		ok := rt.assertIfaceTest(ifaceV, typeKey)
		pre = append(pre, ok.pre...)
		pre = append(pre, &ir.Assign{Lhs: s.Lhs, Rhs: ok.ok})
		return pre, nil
	}

	commaOK := strings.Contains(str, "ok") || in.I32 == 1
	toIface := strings.HasPrefix(str, "iface")
	// Assignment conversion (iface.conv) allows nil→nil; type asserts do not.
	nilOK := strings.Contains(str, "conv")

	if toIface {
		// Interface → interface: match the dynamic concrete type against every
		// live itab for the destination iface ($go.itab.<Iface>.@.<Concrete>).
		// Design 03's itable vector is the long-term form; scanning emitted
		// itab globals is correct for whole-program compiles.
		return rt.expandIfaceToIfaceAssert(s, pre, ifaceV, typeKey, commaOK, nilOK)
	}

	// Concrete assert: compare descriptor refs.
	// Nil interface → (zero, false) for comma-ok, panic otherwise — must not
	// struct.get itab on a null $go.iface (jsontext encoder reset passes nil Writer).
	itabV := rt.newVar("it", &ir.Ref{Named: "$go.itab"})
	typV := rt.newVar("ty", &ir.Ref{Named: "$go.type"})
	okV := rt.newVar("ok", ir.TypeI32)
	for _, v := range []*ir.Var{itabV, typV, okV} {
		pre = append(pre, &ir.VarDef{Var: v})
	}
	pre = append(pre, assignV(okV, &ir.Const{Op: ir.OpI32Const, I64: 0}))

	dstTy := in.Type
	if dstTy == nil {
		dstTy = &ir.Ref{Null: true, Heap: ir.HeapAny}
	}
	// Use a nullable local so the var is defaultable; non-null dstTy is
	// restored with ref.as_non_null when reading (Wasm GC rejects
	// branch-initialized (ref T) locals on some engines).
	valTy := dstTy
	if r, ok := dstTy.(*ir.Ref); ok && !r.Null && r.Named != "" {
		rc := *r
		rc.Null = true
		valTy = &rc
	}
	dataV := rt.newVar("d", &ir.Ref{Null: true, Heap: ir.HeapAny})
	valV := rt.newVar("v", valTy)
	pre = append(pre, &ir.VarDef{Var: dataV}, &ir.VarDef{Var: valV})
	z, _ := zeroIR(valTy)
	pre = append(pre, assignV(valV, z))

	match := &ir.Seq{}
	match.Stmts = append(match.Stmts,
		assignV(itabV, &ir.Instr{Op: ir.OpStructGet, Type: ifaceTy, Field: "itab", Args: []ir.Expr{useV(ifaceV)}}),
		assignV(typV, &ir.Instr{Op: ir.OpStructGet, Type: &ir.Ref{Named: "$go.itab"}, Field: "type", Args: []ir.Expr{useV(itabV)}}),
		assignV(okV, &ir.Instr{Op: ir.OpRefEq, Args: []ir.Expr{
			useV(typV),
			&ir.Instr{Op: ir.OpGlobalGet, Global: typeGlobal},
		}}),
		assignV(dataV, &ir.Instr{
			Op: ir.OpStructGet, Type: ifaceTy, Field: "data", Args: []ir.Expr{useV(ifaceV)},
		}),
	)
	thenSeq := &ir.Seq{}
	ubStmts, ubExpr := rt.unboxTo(dstTy, useV(dataV))
	thenSeq.Stmts = append(thenSeq.Stmts, ubStmts...)
	thenSeq.Stmts = append(thenSeq.Stmts, assignV(valV, ubExpr))
	elseSeq := &ir.Seq{}
	if !commaOK {
		elseSeq.Stmts = append(elseSeq.Stmts, rt.panicTypeAssertConcrete(useV(typV), typeKey)...)
	}
	match.Stmts = append(match.Stmts, &ir.If{Cond: useV(okV), Then: thenSeq, Else: elseSeq})

	nilFail := &ir.Seq{}
	if !commaOK {
		// Prefer gc-shaped "SRC is nil, not WANT" when source iface display
		// was recorded on Field (typeAssert). Fall back to kind/? form.
		if in.Field != "" {
			nilFail.Stmts = append(nilFail.Stmts, rt.panicTypeAssertNil(in.Field, typeKey)...)
		} else {
			nilFail.Stmts = append(nilFail.Stmts, rt.panicTypeAssertConcrete(
				&ir.Instr{Op: ir.OpRefNull, Type: &ir.Ref{Named: "$go.type", Null: true}}, typeKey)...)
		}
	}
	pre = append(pre, &ir.If{
		Cond: &ir.Instr{Op: ir.OpRefIsNull, Args: []ir.Expr{useV(ifaceV)}},
		Then: nilFail,
		Else: match,
	})

	readVal := ir.Expr(useV(valV))
	if r, ok := dstTy.(*ir.Ref); ok && !r.Null {
		readVal = &ir.Instr{Op: ir.OpRefAsNonNull, Args: []ir.Expr{readVal}}
	}
	if commaOK && len(s.Lhs) == 2 {
		pre = append(pre,
			&ir.Assign{Lhs: []ir.Dest{s.Lhs[0]}, Rhs: readVal},
			&ir.Assign{Lhs: []ir.Dest{s.Lhs[1]}, Rhs: useV(okV)},
		)
	} else {
		pre = append(pre, &ir.Assign{Lhs: s.Lhs, Rhs: readVal})
	}
	return pre, nil
}

// expandIfaceToIfaceAssert lowers x.(J) for interface J, or iface→iface
// assignment conversion when nilOK (Str "iface.conv").
// It compares the dynamic type to each concrete type that has an itab for J.
func (rt *runtimeLower) expandIfaceToIfaceAssert(s *ir.Assign, pre []ir.Stmt, ifaceV *ir.Var, typeKey string, commaOK, nilOK bool) ([]ir.Stmt, error) {
	ifaceTy := typeIface
	key := strings.TrimPrefix(typeKey, "$go.type.")
	// x.(any): every dynamic value implements the empty interface. Pass
	// through — do not cascade over every $go.itab.any.@.* (that kept all
	// any-itabs live and blew the fmt hello size budget). Named empty ifaces
	// are handled earlier in convertToIface / typeAssert (pass-through).
	if key == "any" || key == "interface{}" {
		if commaOK && len(s.Lhs) == 2 {
			pre = append(pre,
				&ir.Assign{Lhs: []ir.Dest{s.Lhs[0]}, Rhs: useV(ifaceV)},
				&ir.Assign{Lhs: []ir.Dest{s.Lhs[1]}, Rhs: &ir.Const{Op: ir.OpI32Const, I64: 1}},
			)
			return pre, nil
		}
		pre = append(pre, &ir.Assign{Lhs: s.Lhs, Rhs: useV(ifaceV)})
		return pre, nil
	}
	prefix := "$go.itab." + key + ".@."
	var itabs []string
	for _, g := range rt.mod.Globals {
		if !strings.HasPrefix(g.Name, prefix) {
			continue
		}
		if rt.mod.AssertItabs != nil && !rt.mod.AssertItabs[g.Name] {
			continue
		}
		itabs = append(itabs, g.Name)
	}

	outV := rt.newVar("i2i", ifaceTy)
	okV := rt.newVar("ok", ir.TypeI32)
	pre = append(pre, &ir.VarDef{Var: outV}, &ir.VarDef{Var: okV})
	pre = append(pre,
		assignV(outV, &ir.Instr{Op: ir.OpRefNull, Type: ifaceTy}),
		assignV(okV, &ir.Const{Op: ir.OpI32Const, I64: 0}),
	)

	body := &ir.Seq{}
	itabV := rt.newVar("it", &ir.Ref{Named: "$go.itab"})
	typV := rt.newVar("ty", &ir.Ref{Named: "$go.type"})
	dataV := rt.newVar("d", &ir.Ref{Null: true, Heap: ir.HeapAny})
	body.Stmts = append(body.Stmts,
		&ir.VarDef{Var: itabV}, &ir.VarDef{Var: typV}, &ir.VarDef{Var: dataV},
		assignV(itabV, &ir.Instr{Op: ir.OpStructGet, Type: ifaceTy, Field: "itab", Args: []ir.Expr{useV(ifaceV)}}),
		assignV(typV, &ir.Instr{Op: ir.OpStructGet, Type: &ir.Ref{Named: "$go.itab"}, Field: "type", Args: []ir.Expr{useV(itabV)}}),
		assignV(dataV, &ir.Instr{Op: ir.OpStructGet, Type: ifaceTy, Field: "data", Args: []ir.Expr{useV(ifaceV)}}),
	)

	// Cascade: if ty == itab_i.type { out = {itab_i, data}; ok = 1 }
	for _, ig := range itabs {
		match := &ir.Seq{Stmts: []ir.Stmt{
			assignV(outV, &ir.Instr{
				Op:   ir.OpStructNew,
				Type: ifaceTy,
				Args: []ir.Expr{
					&ir.Instr{Op: ir.OpRefCast, Type: &ir.Ref{Named: "$go.itab"}, Args: []ir.Expr{
						&ir.Instr{Op: ir.OpGlobalGet, Global: ig},
					}},
					useV(dataV),
				},
			}),
			assignV(okV, &ir.Const{Op: ir.OpI32Const, I64: 1}),
		}}
		body.Stmts = append(body.Stmts, &ir.If{
			Cond: &ir.Instr{Op: ir.OpRefEq, Args: []ir.Expr{
				useV(typV),
				&ir.Instr{Op: ir.OpStructGet, Type: &ir.Ref{Named: "$go.itab"}, Field: "type", Args: []ir.Expr{
					&ir.Instr{Op: ir.OpRefCast, Type: &ir.Ref{Named: "$go.itab"}, Args: []ir.Expr{
						&ir.Instr{Op: ir.OpGlobalGet, Global: ig},
					}},
				}},
			}},
			Then: match,
		})
	}

	// nil iface: conversion → nil dest (ok); type assert → fail (ok stays 0).
	nilThen := &ir.Seq{}
	if nilOK {
		nilThen.Stmts = append(nilThen.Stmts, assignV(okV, &ir.Const{Op: ir.OpI32Const, I64: 1}))
	}
	pre = append(pre, &ir.If{
		Cond: &ir.Instr{Op: ir.OpRefIsNull, Args: []ir.Expr{useV(ifaceV)}},
		Then: nilThen,
		Else: body,
	})

	if commaOK && len(s.Lhs) == 2 {
		pre = append(pre,
			&ir.Assign{Lhs: []ir.Dest{s.Lhs[0]}, Rhs: useV(outV)},
			&ir.Assign{Lhs: []ir.Dest{s.Lhs[1]}, Rhs: useV(okV)},
		)
		return pre, nil
	}
	// One-result form: panic on failure, then assign outside the If so the
	// result Temp is defined in the outer region (recover3 type-assert expr).
	pre = append(pre, &ir.If{
		Cond: useV(okV),
		Then: &ir.Seq{},
		Else: &ir.Seq{Stmts: rt.panicTypeAssertIface(typeKey)},
	})
	pre = append(pre, &ir.Assign{Lhs: s.Lhs, Rhs: useV(outV)})
	return pre, nil
}

// panicTypeAssertNil emits call runtime.panicTypeAssertNil(src, want).
func (rt *runtimeLower) panicTypeAssertNil(srcDisp, typeKey string) []ir.Stmt {
	want := assertWantDisplay(typeKey)
	return []ir.Stmt{
		&ir.ExprStmt{X: &ir.Instr{
			Op:   ir.OpCall,
			Func: "runtime.panicTypeAssertNil",
			Args: []ir.Expr{
				&ir.Instr{Op: ir.OpStringLit, Str: srcDisp},
				&ir.Instr{Op: ir.OpStringLit, Str: want},
			},
		}},
		&ir.Unreachable{},
	}
}

// assertWantDisplay turns a TypeKey / $go.type.* name into a gc-like string
// (keep package.Name; strip LocalTypeSuffix _pN).
func assertWantDisplay(typeKey string) string {
	want := strings.TrimPrefix(typeKey, "$go.type.")
	if want == "" {
		return "?"
	}
	// Strip trailing _pN local-type suffixes (issue26094 scopes).
	for i := 0; i+2 < len(want); i++ {
		if want[i] != '_' || want[i+1] != 'p' {
			continue
		}
		j := i + 2
		if j >= len(want) {
			continue
		}
		allDigit := true
		for ; j < len(want); j++ {
			if want[j] < '0' || want[j] > '9' {
				allDigit = false
				break
			}
		}
		if allDigit {
			want = want[:i]
			break
		}
	}
	return want
}

// panicTypeAssertConcrete emits call runtime.panicTypeAssertTypes(kind, want).
func (rt *runtimeLower) panicTypeAssertConcrete(gotTyp ir.Expr, typeKey string) []ir.Stmt {
	want := assertWantDisplay(typeKey)
	// Short name for non-qualified keys (basic kinds stay as-is).
	if !strings.Contains(want, ".") && !strings.Contains(want, "/") {
		// keep
	} else if i := strings.LastIndex(want, "."); i >= 0 {
		// Prefer pkg.Name form: TypeKey uses IR prefix; last segment is the
		// type name. Keep "main.T" when already two components.
		parts := strings.Split(want, ".")
		if len(parts) >= 2 {
			want = parts[len(parts)-2] + "." + parts[len(parts)-1]
		}
	}
	if want == "" {
		want = "?"
	}
	kindV := rt.newVar("ak", ir.TypeI32)
	return []ir.Stmt{
		&ir.VarDef{Var: kindV},
		&ir.If{
			Cond: &ir.Instr{Op: ir.OpRefIsNull, Args: []ir.Expr{gotTyp}},
			Then: &ir.Seq{Stmts: []ir.Stmt{
				assignV(kindV, &ir.Const{Op: ir.OpI32Const, I64: 0}),
			}},
			Else: &ir.Seq{Stmts: []ir.Stmt{
				assignV(kindV, &ir.Instr{
					Op:    ir.OpStructGet,
					Type:  &ir.Ref{Named: "$go.type"},
					Field: "kind",
					Args:  []ir.Expr{gotTyp},
				}),
			}},
		},
		&ir.ExprStmt{X: &ir.Instr{
			Op:   ir.OpCall,
			Func: "runtime.panicTypeAssertTypes",
			Args: []ir.Expr{useV(kindV), &ir.Instr{Op: ir.OpStringLit, Str: want}},
		}},
		&ir.Unreachable{},
	}
}

// panicTypeAssertIface emits missing-method wording for iface asserts (recover3).
func (rt *runtimeLower) panicTypeAssertIface(typeKey string) []ir.Stmt {
	meth := strings.TrimPrefix(typeKey, "$go.type.")
	if i := strings.LastIndex(meth, "."); i >= 0 {
		meth = meth[i+1:]
	}
	if meth == "" {
		meth = "?"
	}
	return []ir.Stmt{
		&ir.ExprStmt{X: &ir.Instr{
			Op:   ir.OpCall,
			Func: "runtime.panicTypeAssertMissing",
			Args: []ir.Expr{&ir.Instr{Op: ir.OpStringLit, Str: meth}},
		}},
		&ir.Unreachable{},
	}
}

type testResult struct {
	pre []ir.Stmt
	ok  ir.Expr
}

func (rt *runtimeLower) assertTest(ifaceV *ir.Var, typeGlobal string) testResult {
	ifaceTy := typeIface
	itabV := rt.newVar("it", &ir.Ref{Named: "$go.itab"})
	typV := rt.newVar("ty", &ir.Ref{Named: "$go.type"})
	okV := rt.newVar("ok", ir.TypeI32)
	pre := []ir.Stmt{
		&ir.VarDef{Var: itabV}, &ir.VarDef{Var: typV}, &ir.VarDef{Var: okV},
		assignV(okV, &ir.Const{Op: ir.OpI32Const, I64: 0}),
	}
	// Nil interface → not a match.
	match := &ir.Seq{Stmts: []ir.Stmt{
		assignV(itabV, &ir.Instr{Op: ir.OpStructGet, Type: ifaceTy, Field: "itab", Args: []ir.Expr{useV(ifaceV)}}),
		assignV(typV, &ir.Instr{Op: ir.OpStructGet, Type: &ir.Ref{Named: "$go.itab"}, Field: "type", Args: []ir.Expr{useV(itabV)}}),
		assignV(okV, &ir.Instr{Op: ir.OpRefEq, Args: []ir.Expr{
			useV(typV),
			&ir.Instr{Op: ir.OpGlobalGet, Global: typeGlobal},
		}}),
	}}
	pre = append(pre, &ir.If{
		Cond: &ir.Instr{Op: ir.OpRefIsNull, Args: []ir.Expr{useV(ifaceV)}},
		Then: &ir.Seq{},
		Else: match,
	})
	return testResult{pre: pre, ok: useV(okV)}
}

// assertIfaceTest reports whether ifaceV's dynamic concrete implements J
// (has a live $go.itab.<J>.@.<C> whose type matches).
func (rt *runtimeLower) assertIfaceTest(ifaceV *ir.Var, typeKey string) testResult {
	ifaceTy := typeIface
	key := strings.TrimPrefix(typeKey, "$go.type.")
	okV := rt.newVar("ok", ir.TypeI32)
	pre := []ir.Stmt{
		&ir.VarDef{Var: okV},
		assignV(okV, &ir.Const{Op: ir.OpI32Const, I64: 0}),
	}
	if key == "any" || key == "interface{}" {
		// Everything implements the empty interface (nil iface is not a match).
		pre = append(pre, &ir.If{
			Cond: &ir.Instr{Op: ir.OpRefIsNull, Args: []ir.Expr{useV(ifaceV)}},
			Then: &ir.Seq{},
			Else: &ir.Seq{Stmts: []ir.Stmt{assignV(okV, &ir.Const{Op: ir.OpI32Const, I64: 1})}},
		})
		return testResult{pre: pre, ok: useV(okV)}
	}
	prefix := "$go.itab." + key + ".@."
	var itabs []string
	for _, g := range rt.mod.Globals {
		if strings.HasPrefix(g.Name, prefix) {
			itabs = append(itabs, g.Name)
		}
	}
	itabV := rt.newVar("it", &ir.Ref{Named: "$go.itab"})
	typV := rt.newVar("ty", &ir.Ref{Named: "$go.type"})
	body := &ir.Seq{Stmts: []ir.Stmt{
		&ir.VarDef{Var: itabV}, &ir.VarDef{Var: typV},
		assignV(itabV, &ir.Instr{Op: ir.OpStructGet, Type: ifaceTy, Field: "itab", Args: []ir.Expr{useV(ifaceV)}}),
		assignV(typV, &ir.Instr{Op: ir.OpStructGet, Type: &ir.Ref{Named: "$go.itab"}, Field: "type", Args: []ir.Expr{useV(itabV)}}),
	}}
	for _, ig := range itabs {
		body.Stmts = append(body.Stmts, &ir.If{
			Cond: &ir.Instr{Op: ir.OpRefEq, Args: []ir.Expr{
				useV(typV),
				&ir.Instr{Op: ir.OpStructGet, Type: &ir.Ref{Named: "$go.itab"}, Field: "type", Args: []ir.Expr{
					&ir.Instr{Op: ir.OpRefCast, Type: &ir.Ref{Named: "$go.itab"}, Args: []ir.Expr{
						&ir.Instr{Op: ir.OpGlobalGet, Global: ig},
					}},
				}},
			}},
			Then: &ir.Seq{Stmts: []ir.Stmt{assignV(okV, &ir.Const{Op: ir.OpI32Const, I64: 1})}},
		})
	}
	pre = append(pre, &ir.If{
		Cond: &ir.Instr{Op: ir.OpRefIsNull, Args: []ir.Expr{useV(ifaceV)}},
		Then: &ir.Seq{},
		Else: body,
	})
	return testResult{pre: pre, ok: useV(okV)}
}

func (rt *runtimeLower) ensureBoxExtern() {
	if rt.mod.LookupType("$go.box.extern") != nil {
		return
	}
	rt.mod.InternType(&ir.TypeDef{
		Name:  "$go.box.extern",
		Kind:  ir.TypeStruct,
		Super: "$go.object",
		Fields: []ir.Field{
			{Name: "v", Type: ir.TypeExtern, Mut: true},
		},
	})
}

func (rt *runtimeLower) unboxTo(dst ir.Type, data ir.Expr) ([]ir.Stmt, ir.Expr) {
	if dst == ir.TypeExtern {
		rt.ensureBoxExtern()
		box := &ir.Ref{Named: "$go.box.extern"}
		cast := &ir.Instr{Op: ir.OpRefCast, Type: box, Args: []ir.Expr{data}}
		return nil, &ir.Instr{Op: ir.OpStructGet, Type: box, Field: "v", Args: []ir.Expr{cast}}
	}
	// Ref types: cast any → dst
	if r, ok := dst.(*ir.Ref); ok {
		if strings.HasPrefix(r.Named, "$go.ptr.") {
			// *scalar iface data may be $go.box.* (reflect.New) or $go.ptr.*
			// (ValueOf(&x)). Normalize boxes to fat pointers.
			return rt.unboxPtrFromBoxOrFat(r, data)
		}
		if r.Named == "$go.string" {
			// Named-string iface data may be $go.box.string (Zero/New) or bare
			// $go.string — ReflectString accepts both (json stringKind maps).
			if rt.mod.LookupFunc("runtime.ReflectString") != nil {
				return nil, &ir.Instr{
					Op: ir.OpCall, Func: "runtime.ReflectString", Type: dst,
					Args: []ir.Expr{data},
				}
			}
			return nil, &ir.Instr{Op: ir.OpRefCast, Type: dst, Args: []ir.Expr{data}}
		}
		if strings.HasPrefix(r.Named, "$go.struct.") ||
			strings.HasPrefix(r.Named, "$go.slice.") ||
			r.Named == "$go.iface" || r.Heap == ir.HeapAny {
			return nil, &ir.Instr{Op: ir.OpRefCast, Type: dst, Args: []ir.Expr{data}}
		}
		return nil, &ir.Instr{Op: ir.OpRefCast, Type: dst, Args: []ir.Expr{data}}
	}
	// Scalars: unbox from $go.box.*
	switch dst {
	case ir.TypeI64:
		cast := &ir.Instr{Op: ir.OpRefCast, Type: &ir.Ref{Named: "$go.box.i64"}, Args: []ir.Expr{data}}
		return nil, &ir.Instr{Op: ir.OpStructGet, Type: &ir.Ref{Named: "$go.box.i64"}, Field: "v", Args: []ir.Expr{cast}}
	case ir.TypeF32:
		cast := &ir.Instr{Op: ir.OpRefCast, Type: &ir.Ref{Named: "$go.box.f32"}, Args: []ir.Expr{data}}
		return nil, &ir.Instr{Op: ir.OpStructGet, Type: &ir.Ref{Named: "$go.box.f32"}, Field: "v", Args: []ir.Expr{cast}}
	case ir.TypeF64:
		cast := &ir.Instr{Op: ir.OpRefCast, Type: &ir.Ref{Named: "$go.box.f64"}, Args: []ir.Expr{data}}
		return nil, &ir.Instr{Op: ir.OpStructGet, Type: &ir.Ref{Named: "$go.box.f64"}, Field: "v", Args: []ir.Expr{cast}}
	default:
		cast := &ir.Instr{Op: ir.OpRefCast, Type: &ir.Ref{Named: "$go.box.i32"}, Args: []ir.Expr{data}}
		return nil, &ir.Instr{Op: ir.OpStructGet, Type: &ir.Ref{Named: "$go.box.i32"}, Field: "v", Args: []ir.Expr{cast}}
	}
}

// unboxPtrFromBoxOrFat turns iface data into dst ($go.ptr.*). New(T) packs
// $go.box.*; ValueOf(&x) packs fat pointers — accept both.
func (rt *runtimeLower) unboxPtrFromBoxOrFat(dst *ir.Ref, data ir.Expr) ([]ir.Stmt, ir.Expr) {
	kind := strings.TrimPrefix(dst.Named, "$go.ptr.")
	boxForKind := func(k string) string {
		switch k {
		case "i32":
			return "$go.box.i32"
		case "i64":
			return "$go.box.i64"
		case "f32":
			return "$go.box.f32"
		case "f64":
			return "$go.box.f64"
		case "ref":
			return "$go.box.string"
		}
		return ""
	}
	var tryBoxes []string
	if b := boxForKind(kind); b != "" && rt.mod.LookupType(b) != nil {
		tryBoxes = append(tryBoxes, b)
	}
	if kind == "ref" && rt.mod.LookupType("$go.box.ref") != nil {
		tryBoxes = append(tryBoxes, "$go.box.ref")
	}
	if len(tryBoxes) == 0 {
		return nil, &ir.Instr{Op: ir.OpRefCast, Type: dst, Args: []ir.Expr{data}}
	}

	rt.ensureFatPtr(kind)
	outTy := &ir.Ref{Null: true, Named: dst.Named}
	out := rt.newVar("up", outTy)
	anyT := &ir.Ref{Null: true, Heap: ir.HeapAny}
	stmts := []ir.Stmt{&ir.VarDef{Var: out}}

	mkFat := func(boxName string) ir.Expr {
		boxTy := &ir.Ref{Named: boxName}
		classG := rt.classGlobal(boxName, "v", kind)
		boxed := &ir.Instr{Op: ir.OpRefCast, Type: boxTy, Args: []ir.Expr{data}}
		return &ir.Instr{
			Op:   ir.OpStructNew,
			Type: outTy,
			Args: []ir.Expr{
				&ir.Instr{Op: ir.OpGlobalGet, Global: classG},
				&ir.Instr{Op: ir.OpRefCast, Type: anyT, Args: []ir.Expr{boxed}},
				&ir.Const{Op: ir.OpI32Const, I64: 0},
			},
		}
	}

	castPtr := &ir.Instr{Op: ir.OpRefCast, Type: outTy, Args: []ir.Expr{data}}
	var chain ir.Region = &ir.Seq{Stmts: []ir.Stmt{assignV(out, castPtr)}}
	for _, boxName := range tryBoxes {
		boxTy := &ir.Ref{Named: boxName}
		then := &ir.Seq{Stmts: []ir.Stmt{assignV(out, mkFat(boxName))}}
		chain = &ir.If{
			Cond: &ir.Instr{Op: ir.OpRefTest, Type: boxTy, Args: []ir.Expr{data}},
			Then: then,
			Else: chain,
		}
	}
	stmts = append(stmts, chain)
	return stmts, useV(out)
}

func zeroIR(t ir.Type) (ir.Expr, error) {
	switch t := t.(type) {
	case *ir.NumType:
		switch t.Kind {
		case ir.I64:
			return &ir.Const{Op: ir.OpI64Const, I64: 0}, nil
		case ir.F32:
			return &ir.Const{Op: ir.OpF32Const, F64: 0}, nil
		case ir.F64:
			return &ir.Const{Op: ir.OpF64Const, F64: 0}, nil
		default:
			return &ir.Const{Op: ir.OpI32Const, I64: 0}, nil
		}
	case *ir.Ref:
		if t.Named == "$go.string" {
			return &ir.Instr{Op: ir.OpStringLit, Str: ""}, nil
		}
		return &ir.Instr{Op: ir.OpRefNull, Type: t}, nil
	case *ir.Extern:
		return &ir.Instr{Op: ir.OpRefNull, Type: ir.TypeExtern}, nil
	}
	return &ir.Const{Op: ir.OpI32Const, I64: 0}, nil
}

func (rt *runtimeLower) expandIfaceEq(s *ir.Assign, in *ir.Instr, n *int) ([]ir.Stmt, error) {
	if len(in.Args) != 2 {
		return nil, fmt.Errorf("iface.eq wants 2 args")
	}
	var pre []ir.Stmt
	a, p, err := rt.rewriteExpr(in.Args[0], n)
	if err != nil {
		return nil, err
	}
	pre = append(pre, p...)
	b, p, err := rt.rewriteExpr(in.Args[1], n)
	if err != nil {
		return nil, err
	}
	pre = append(pre, p...)

	ifaceTy := typeIface
	av := rt.newVar("ea", ifaceTy)
	bv := rt.newVar("eb", ifaceTy)
	res := rt.newVar("eq", ir.TypeI32)
	for _, v := range []*ir.Var{av, bv, res} {
		pre = append(pre, &ir.VarDef{Var: v})
	}
	pre = append(pre, assignV(av, a), assignV(bv, b))

	// if a is null: result = b is null
	aNull := &ir.Instr{Op: ir.OpRefIsNull, Args: []ir.Expr{useV(av)}}
	bNull := &ir.Instr{Op: ir.OpRefIsNull, Args: []ir.Expr{useV(bv)}}

	bothNil := &ir.Seq{Stmts: []ir.Stmt{assignV(res, bNull)}}
	// else if b is null: false
	bIsNil := &ir.Seq{Stmts: []ir.Stmt{assignV(res, &ir.Const{Op: ir.OpI32Const, I64: 0})}}
	// else: compare type descriptors and call equal
	itA := rt.newVar("ita", &ir.Ref{Named: "$go.itab"})
	itB := rt.newVar("itb", &ir.Ref{Named: "$go.itab"})
	tyA := rt.newVar("tya", &ir.Ref{Named: "$go.type"})
	tyB := rt.newVar("tyb", &ir.Ref{Named: "$go.type"})
	dA := rt.newVar("da", &ir.Ref{Null: true, Heap: ir.HeapAny})
	dB := rt.newVar("db", &ir.Ref{Null: true, Heap: ir.HeapAny})
	kindV := rt.newVar("kind", ir.TypeI32)
	idV := rt.newVar("tid", ir.TypeI32)
	cmpBody := &ir.Seq{}
	for _, v := range []*ir.Var{itA, itB, tyA, tyB, dA, dB, kindV, idV} {
		cmpBody.Stmts = append(cmpBody.Stmts, &ir.VarDef{Var: v})
	}
	sameTy := &ir.Instr{Op: ir.OpRefEq, Args: []ir.Expr{useV(tyA), useV(tyB)}}
	eqT := &ir.Ref{Null: true, Heap: ir.HeapEq}
	refEq := assignV(res, &ir.Instr{Op: ir.OpRefEq, Args: []ir.Expr{
		&ir.Instr{Op: ir.OpRefCast, Type: eqT, Args: []ir.Expr{useV(dA)}},
		&ir.Instr{Op: ir.OpRefCast, Type: eqT, Args: []ir.Expr{useV(dB)}},
	}})
	boxCmp := func(box string, cmp ir.Op) ir.Stmt {
		ca := &ir.Instr{Op: ir.OpRefCast, Type: &ir.Ref{Named: box}, Args: []ir.Expr{useV(dA)}}
		cb := &ir.Instr{Op: ir.OpRefCast, Type: &ir.Ref{Named: box}, Args: []ir.Expr{useV(dB)}}
		va := &ir.Instr{Op: ir.OpStructGet, Type: &ir.Ref{Named: box}, Field: "v", Args: []ir.Expr{ca}}
		vb := &ir.Instr{Op: ir.OpStructGet, Type: &ir.Ref{Named: box}, Field: "v", Args: []ir.Expr{cb}}
		return assignV(res, &ir.Instr{Op: cmp, Args: []ir.Expr{va, vb}})
	}
	kindEq := func(k int64) ir.Expr {
		return &ir.Instr{Op: ir.OpI32Eq, Args: []ir.Expr{useV(kindV), &ir.Const{Op: ir.OpI32Const, I64: k}}}
	}
	// Scalars/string/complex via kind; structs/arrays via $go.dispatchEq.
	// Complex64/128 live as $go.complex* refs in iface data (not $go.box.*);
	// falling through to eqref cast traps with "illegal cast". Emit those
	// arms only when the module actually defines the complex structs so
	// println/empty_main size budgets stay put.
	// $go.type stays 4 fields so empty_main size budget holds.
	afterString := func() ir.Stmt {
		structThen := &ir.Seq{Stmts: []ir.Stmt{refEq}}
		if rt.mod.LookupFunc("$go.dispatchEq") != nil {
			structThen = &ir.Seq{Stmts: []ir.Stmt{
				assignV(idV, &ir.Instr{Op: ir.OpStructGet, Type: &ir.Ref{Named: "$go.type"}, Field: "id", Args: []ir.Expr{useV(tyA)}}),
				assignV(res, &ir.Instr{
					Op: ir.OpCall, Func: "$go.dispatchEq",
					Args: []ir.Expr{useV(idV), useV(dA), useV(dB)},
				}),
			}}
		}
		// Map/Slice/Func are never comparable (Go spec). Chan/Interface/
		// UnsafePointer use identity (refEq). When $go.fatPtrEq is present,
		// KindPointer uses it (fat base+index / object ref.eq); otherwise
		// Pointer falls through to refEq so tiny programs stay on budget.
		// Do not fall through uncomparable kinds to refEq — that made
		// interface/noeq vacuously fail (or pass via defer double-fire)
		// when x==x on a map/slice/func dynamic type returned false instead
		// of panicking.
		uncomparable := &ir.Seq{Stmts: []ir.Stmt{
			&ir.ExprStmt{X: &ir.Instr{Op: ir.OpCall, Func: "runtime.panicUncomparable"}},
			&ir.Unreachable{},
		}}
		afterStruct := &ir.If{
			Cond: &ir.Instr{Op: ir.OpI32Or, Args: []ir.Expr{
				kindEq(19), // Func
				&ir.Instr{Op: ir.OpI32Or, Args: []ir.Expr{kindEq(21), kindEq(23)}}, // Map|Slice
			}},
			Then: uncomparable,
			Else: &ir.Seq{Stmts: []ir.Stmt{refEq}},
		}
		if rt.mod.LookupFunc("$go.fatPtrEq") != nil {
			afterStruct = &ir.If{
				Cond: kindEq(22), // Pointer
				Then: &ir.Seq{Stmts: []ir.Stmt{
					assignV(res, &ir.Instr{
						Op: ir.OpCall, Func: "$go.fatPtrEq",
						Args: []ir.Expr{useV(dA), useV(dB)},
					}),
				}},
				Else: afterStruct,
			}
		}
		tail := &ir.If{
			Cond: &ir.Instr{Op: ir.OpI32LeU, Args: []ir.Expr{useV(kindV), &ir.Const{Op: ir.OpI32Const, I64: 12}}},
			Then: &ir.Seq{Stmts: []ir.Stmt{boxCmp("$go.box.i32", ir.OpI32Eq)}},
			Else: &ir.If{
				Cond: &ir.Instr{Op: ir.OpI32Or, Args: []ir.Expr{kindEq(25), kindEq(17)}}, // Struct|Array
				Then: structThen,
				Else: afterStruct,
			},
		}
		haveC64 := rt.mod.LookupType("$go.complex64") != nil
		haveC128 := rt.mod.LookupType("$go.complex128") != nil
		if !haveC64 && !haveC128 {
			return tail
		}
		if haveC128 {
			tail = &ir.If{
				Cond: kindEq(16), // Complex128
				Then: rt.complexDataEq(res, dA, dB, "$go.complex128", ir.OpF64Eq),
				Else: &ir.Seq{Stmts: []ir.Stmt{tail}},
			}
		}
		if haveC64 {
			tail = &ir.If{
				Cond: kindEq(15), // Complex64
				Then: rt.complexDataEq(res, dA, dB, "$go.complex64", ir.OpF32Eq),
				Else: &ir.Seq{Stmts: []ir.Stmt{tail}},
			}
		}
		return tail
	}()
	dataThen := &ir.If{
		Cond: kindEq(14), // Float64
		Then: &ir.Seq{Stmts: []ir.Stmt{boxCmp("$go.box.f64", ir.OpF64Eq)}},
		Else: &ir.If{
			Cond: kindEq(13), // Float32
			Then: &ir.Seq{Stmts: []ir.Stmt{boxCmp("$go.box.f32", ir.OpF32Eq)}},
			Else: &ir.If{
				Cond: &ir.Instr{Op: ir.OpI32Or, Args: []ir.Expr{kindEq(6), kindEq(11)}}, // Int64|Uint64
				Then: &ir.Seq{Stmts: []ir.Stmt{boxCmp("$go.box.i64", ir.OpI64Eq)}},
				Else: &ir.If{
					Cond: kindEq(24), // String
					Then: rt.stringDataEq(res, dA, dB),
					Else: &ir.Seq{Stmts: []ir.Stmt{afterString}},
				},
			},
		},
	}
	cmpBody.Stmts = append(cmpBody.Stmts,
		assignV(itA, &ir.Instr{Op: ir.OpStructGet, Type: ifaceTy, Field: "itab", Args: []ir.Expr{useV(av)}}),
		assignV(itB, &ir.Instr{Op: ir.OpStructGet, Type: ifaceTy, Field: "itab", Args: []ir.Expr{useV(bv)}}),
		assignV(tyA, &ir.Instr{Op: ir.OpStructGet, Type: &ir.Ref{Named: "$go.itab"}, Field: "type", Args: []ir.Expr{useV(itA)}}),
		assignV(tyB, &ir.Instr{Op: ir.OpStructGet, Type: &ir.Ref{Named: "$go.itab"}, Field: "type", Args: []ir.Expr{useV(itB)}}),
		assignV(dA, &ir.Instr{Op: ir.OpStructGet, Type: ifaceTy, Field: "data", Args: []ir.Expr{useV(av)}}),
		assignV(dB, &ir.Instr{Op: ir.OpStructGet, Type: ifaceTy, Field: "data", Args: []ir.Expr{useV(bv)}}),
		assignV(kindV, &ir.Instr{Op: ir.OpStructGet, Type: &ir.Ref{Named: "$go.type"}, Field: "kind", Args: []ir.Expr{useV(tyA)}}),
		&ir.If{
			Cond: sameTy,
			Then: &ir.Seq{Stmts: []ir.Stmt{dataThen}},
			Else: &ir.Seq{Stmts: []ir.Stmt{assignV(res, &ir.Const{Op: ir.OpI32Const, I64: 0})}},
		},
	)

	pre = append(pre, &ir.If{
		Cond: aNull,
		Then: bothNil,
		Else: &ir.Seq{Stmts: []ir.Stmt{&ir.If{Cond: bNull, Then: bIsNil, Else: cmpBody}}},
	})
	pre = append(pre, &ir.Assign{Lhs: s.Lhs, Rhs: useV(res)})
	return pre, nil
}

func isNumType(t ir.Type) bool {
	_, ok := t.(*ir.NumType)
	return ok
}

// complexDataEq compares two iface data words holding $go.complex64/128.
func (rt *runtimeLower) complexDataEq(res, dA, dB *ir.Var, name string, feq ir.Op) *ir.Seq {
	ct := &ir.Ref{Named: name}
	ca := rt.newVar("ca", ct)
	cb := rt.newVar("cb", ct)
	return &ir.Seq{Stmts: []ir.Stmt{
		&ir.VarDef{Var: ca}, &ir.VarDef{Var: cb},
		assignV(ca, &ir.Instr{Op: ir.OpRefCast, Type: ct, Args: []ir.Expr{useV(dA)}}),
		assignV(cb, &ir.Instr{Op: ir.OpRefCast, Type: ct, Args: []ir.Expr{useV(dB)}}),
		assignV(res, &ir.Instr{Op: ir.OpI32And, Args: []ir.Expr{
			&ir.Instr{Op: feq, Args: []ir.Expr{
				&ir.Instr{Op: ir.OpStructGet, Type: ct, Field: "real", Args: []ir.Expr{useV(ca)}},
				&ir.Instr{Op: ir.OpStructGet, Type: ct, Field: "real", Args: []ir.Expr{useV(cb)}},
			}},
			&ir.Instr{Op: feq, Args: []ir.Expr{
				&ir.Instr{Op: ir.OpStructGet, Type: ct, Field: "imag", Args: []ir.Expr{useV(ca)}},
				&ir.Instr{Op: ir.OpStructGet, Type: ct, Field: "imag", Args: []ir.Expr{useV(cb)}},
			}},
		}}),
	}}
}

// stringDataEq compares two iface data words holding $go.string headers.
// Uses ReflectString so $go.box.string (Zero/New) and bare $go.string both work
// (json map[stringKind]int Unmarshal / named-string map keys).
func (rt *runtimeLower) stringDataEq(res, dA, dB *ir.Var) *ir.Seq {
	st := &ir.Ref{Named: "$go.string"}
	sa := rt.newVar("sa", st)
	sb := rt.newVar("sb", st)
	la := rt.newVar("sla", ir.TypeI32)
	lb := rt.newVar("slb", ir.TypeI32)
	// Prefer ReflectString when linked; else bare cast (println size path).
	unbox := func(dst, src *ir.Var) ir.Stmt {
		if rt.mod.LookupFunc("runtime.ReflectString") != nil {
			return assignV(dst, &ir.Instr{
				Op: ir.OpCall, Func: "runtime.ReflectString", Type: st,
				Args: []ir.Expr{useV(src)},
			})
		}
		return assignV(dst, &ir.Instr{Op: ir.OpRefCast, Type: st, Args: []ir.Expr{useV(src)}})
	}
	seq := &ir.Seq{Stmts: []ir.Stmt{
		&ir.VarDef{Var: sa}, &ir.VarDef{Var: sb}, &ir.VarDef{Var: la}, &ir.VarDef{Var: lb},
		unbox(sa, dA),
		unbox(sb, dB),
		assignV(la, &ir.Instr{Op: ir.OpStructGet, Type: st, Field: "len", Args: []ir.Expr{useV(sa)}}),
		assignV(lb, &ir.Instr{Op: ir.OpStructGet, Type: st, Field: "len", Args: []ir.Expr{useV(sb)}}),
	}}
	// if len != → false; else call runtime.memequal_string or byte loop via helper.
	seq.Stmts = append(seq.Stmts, &ir.If{
		Cond: &ir.Instr{Op: ir.OpI32Ne, Args: []ir.Expr{useV(la), useV(lb)}},
		Then: &ir.Seq{Stmts: []ir.Stmt{assignV(res, &ir.Const{Op: ir.OpI32Const, I64: 0})}},
		Else: &ir.Seq{Stmts: []ir.Stmt{assignV(res, &ir.Instr{
			Op: ir.OpCall, Func: "runtime.stringeq",
			Args: []ir.Expr{useV(sa), useV(sb)},
		})}},
	})
	return seq
}

func (rt *runtimeLower) expandStringSlice(s *ir.Assign, in *ir.Instr, n *int) ([]ir.Stmt, error) {
	if len(in.Args) < 3 {
		return nil, fmt.Errorf("string.slice wants s, lo, hi")
	}
	var pre []ir.Stmt
	str, p, err := rt.rewriteExpr(in.Args[0], n)
	if err != nil {
		return nil, err
	}
	pre = append(pre, p...)
	lo, p, err := rt.rewriteExpr(in.Args[1], n)
	if err != nil {
		return nil, err
	}
	pre = append(pre, p...)
	hi, p, err := rt.rewriteExpr(in.Args[2], n)
	if err != nil {
		return nil, err
	}
	pre = append(pre, p...)

	helper := rt.ensureStringSliceHelper()
	pre = append(pre, &ir.Assign{
		Lhs: s.Lhs,
		Rhs: &ir.Instr{
			Op:   ir.OpCall,
			Func: helper,
			Type: &ir.Ref{Named: "$go.string"},
			Args: []ir.Expr{str, lo, hi},
		},
	})
	return pre, nil
}

// ensureStringSliceHelper materializes $go.sliceStr(s, lo, hi) → string.
// Preserves 0 <= lo <= hi <= len(s); new off = off+lo; new len = hi-lo.
func (rt *runtimeLower) ensureStringSliceHelper() string {
	const name = "$go.sliceStr"
	if rt.mod.LookupFunc(name) != nil {
		return name
	}
	st := &ir.Ref{Named: "$go.string"}
	s := &ir.Var{Name: "s", Typ: st}
	lo := &ir.Var{Name: "lo", Typ: ir.TypeI32}
	hi := &ir.Var{Name: "hi", Typ: ir.TypeI32}
	offV := &ir.Var{Name: "off", Typ: ir.TypeI32}
	lenV := &ir.Var{Name: "len", Typ: ir.TypeI32}
	dataV := &ir.Var{Name: "data", Typ: &ir.Ref{Named: "$go.bytes"}}
	use := func(v *ir.Var) ir.Expr { return &ir.Name{Raw: v.Name, Var: v} }
	body := &ir.Seq{Stmts: []ir.Stmt{
		&ir.VarDef{Var: offV}, &ir.VarDef{Var: lenV}, &ir.VarDef{Var: dataV},
		assignV(dataV, &ir.Instr{Op: ir.OpStructGet, Type: st, Field: "data", Args: []ir.Expr{use(s)}}),
		assignV(offV, &ir.Instr{Op: ir.OpStructGet, Type: st, Field: "off", Args: []ir.Expr{use(s)}}),
		assignV(lenV, &ir.Instr{Op: ir.OpStructGet, Type: st, Field: "len", Args: []ir.Expr{use(s)}}),
		&ir.If{
			Cond: &ir.Instr{Op: ir.OpI32GtU, Args: []ir.Expr{use(lo), use(hi)}},
			Then: &ir.Seq{Stmts: rt.panicSliceB()},
		},
		&ir.If{
			Cond: &ir.Instr{Op: ir.OpI32GtU, Args: []ir.Expr{use(hi), use(lenV)}},
			Then: &ir.Seq{Stmts: rt.panicSliceB()},
		},
		&ir.Return{Results: []ir.Expr{&ir.Instr{
			Op:   ir.OpStructNew,
			Type: st,
			Args: []ir.Expr{
				use(dataV),
				&ir.Instr{Op: ir.OpI32Add, Args: []ir.Expr{use(offV), use(lo)}},
				&ir.Instr{Op: ir.OpI32Sub, Args: []ir.Expr{use(hi), use(lo)}},
			},
		}}},
	}}
	rt.mod.Funcs = append(rt.mod.Funcs, &ir.Func{
		Name:    name,
		Params:  []*ir.Var{s, lo, hi},
		Results: []ir.Type{st},
		Body:    body,
	})
	return name
}
