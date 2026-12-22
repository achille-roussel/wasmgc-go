package lower

import (
	"fmt"
	"go/ast"
	"go/types"

	"github.com/achille-roussel/wasmgc-go/internal/desc"
	"github.com/achille-roussel/wasmgc-go/internal/ir"
	"github.com/achille-roussel/wasmgc-go/internal/load"
)

// packageUsesSetFinalizer reports whether any file calls runtime.SetFinalizer.
func programUsesGoexit(pkgs []*load.Package, main *load.Package) bool {
	seen := map[*load.Package]bool{}
	check := func(pkg *load.Package) bool {
		if pkg == nil || seen[pkg] {
			return false
		}
		seen[pkg] = true
		return packageUsesGoexit(pkg.Info, pkg.Syntax)
	}
	for _, pkg := range pkgs {
		if check(pkg) {
			return true
		}
	}
	return check(main)
}

func packageUsesGoexit(info *types.Info, files []*ast.File) bool {
	if info == nil {
		return false
	}
	for _, f := range files {
		found := false
		ast.Inspect(f, func(n ast.Node) bool {
			if found {
				return false
			}
			var obj types.Object
			switch e := n.(type) {
			case *ast.SelectorExpr:
				obj = info.Uses[e.Sel]
			case *ast.Ident:
				obj = info.Uses[e]
			default:
				return true
			}
			if obj == nil || obj.Pkg() == nil || obj.Pkg().Path() != "runtime" {
				return true
			}
			if obj.Name() == "Goexit" {
				found = true
				return false
			}
			return true
		})
		if found {
			return true
		}
	}
	return false
}

func packageUsesSetFinalizer(info *types.Info, files []*ast.File) bool {
	if info == nil {
		return false
	}
	for _, f := range files {
		found := false
		ast.Inspect(f, func(n ast.Node) bool {
			if found {
				return false
			}
			sel, ok := n.(*ast.SelectorExpr)
			if !ok {
				return true
			}
			obj := info.Uses[sel.Sel]
			if obj == nil || obj.Pkg() == nil || obj.Pkg().Path() != "runtime" {
				return true
			}
			if obj.Name() == "SetFinalizer" {
				found = true
				return false
			}
			return true
		})
		if found {
			return true
		}
	}
	return false
}

func isFinRootGoType(t types.Type) bool {
	if t == nil {
		return false
	}
	t = types.Unalias(t)
	// Pointers / ifaces / slices / maps / chans / funcs. Plain structs are not
	// noted (deferfin's WaitGroup would otherwise pin frame slots); pointer
	// params like *StkObj still get setRoot2 for their pointer fields.
	// Func values cover issue54343 method-value globals. Arrays of pointerish
	// elems cover issue46725 (SetFinalizer on s[i]).
	if isPointer(t) || isIface(t) || isSlice(t) || isMap(t) || isChan(t) {
		return true
	}
	if _, ok := t.Underlying().(*types.Signature); ok {
		return true
	}
	if arr, ok := t.Underlying().(*types.Array); ok {
		e := arr.Elem()
		return isPointer(e) || isIface(e) || isSlice(e) || isMap(e) || isChan(e)
	}
	return false
}

func (fl *funcLower) allocRootSlot(obj types.Object) int {
	if fl.rootSlot == nil {
		fl.rootSlot = map[types.Object]int{}
	}
	if i, ok := fl.rootSlot[obj]; ok {
		return i
	}
	i := fl.rootSeq
	fl.rootSeq++
	fl.rootSlot[obj] = i
	return i
}

func (l *pkgLower) allocGlobalRootSlot(obj types.Object) int {
	if l.globalRootSlot == nil {
		l.globalRootSlot = map[types.Object]int{}
	}
	if i, ok := l.globalRootSlot[obj]; ok {
		return i
	}
	// Reserve low ids so unkeyed noteGlobal appends do not collide: start at 0
	// and grow; noteGlobal/addGlobal append after the highest setGlobalRoot id
	// naturally when slots are pre-sized by setGlobalRoot.
	i := len(l.globalRootSlot)
	l.globalRootSlot[obj] = i
	return i
}

// scanKeepAliveVars records locals passed to runtime.KeepAlive (live-until
// semantics via keepAliveFin). Also builds lastUseStmt for clearRoot-after-
// last-use so pointer locals are not over-kept (typeparam/chans).
func (fl *funcLower) scanKeepAliveVars(body *ast.BlockStmt) {
	if body == nil || fl.info == nil {
		return
	}
	fl.keepAliveVars = map[types.Object]bool{}
	fl.lastUseStmt = map[types.Object]ast.Stmt{}
	var deferObjs map[types.Object]bool

	var markUse func(obj types.Object, stmt ast.Stmt)
	markUse = func(obj types.Object, stmt ast.Stmt) {
		if obj == nil || stmt == nil {
			return
		}
		// Package globals are handled via setGlobalRoot, not frame slots.
		if fl.pkg != nil {
			if _, ok := fl.pkg.globals[obj]; ok {
				return
			}
		}
		fl.lastUseStmt[obj] = stmt
	}

	var walkStmt func(s ast.Stmt)
	var walkExpr func(e ast.Expr, stmt ast.Stmt)
	walkExpr = func(e ast.Expr, stmt ast.Stmt) {
		if e == nil {
			return
		}
		ast.Inspect(e, func(n ast.Node) bool {
			switch x := n.(type) {
			case *ast.Ident:
				obj := fl.info.Uses[x]
				if obj == nil {
					obj = fl.info.Defs[x]
				}
				markUse(obj, stmt)
			case *ast.CallExpr:
				if sel, ok := x.Fun.(*ast.SelectorExpr); ok {
					obj := fl.info.Uses[sel.Sel]
					if obj != nil && obj.Pkg() != nil && obj.Pkg().Path() == "runtime" && obj.Name() == "KeepAlive" {
						if len(x.Args) == 1 {
							if id, ok := x.Args[0].(*ast.Ident); ok {
								v := fl.info.Uses[id]
								if v == nil {
									v = fl.info.Defs[id]
								}
								if v != nil {
									fl.keepAliveVars[v] = true
								}
							}
						}
					}
				}
			}
			return true
		})
	}
	walkStmt = func(s ast.Stmt) {
		if s == nil {
			return
		}
		switch s := s.(type) {
		case *ast.BlockStmt:
			for _, c := range s.List {
				walkStmt(c)
			}
		case *ast.IfStmt:
			walkStmt(s.Init)
			walkExpr(s.Cond, s)
			walkStmt(s.Body)
			walkStmt(s.Else)
		case *ast.ForStmt:
			walkStmt(s.Init)
			walkExpr(s.Cond, s)
			walkStmt(s.Post)
			walkStmt(s.Body)
		case *ast.RangeStmt:
			walkExpr(s.X, s)
			walkExpr(s.Key, s)
			walkExpr(s.Value, s)
			walkStmt(s.Body)
		case *ast.SwitchStmt:
			walkStmt(s.Init)
			walkExpr(s.Tag, s)
			walkStmt(s.Body)
		case *ast.TypeSwitchStmt:
			walkStmt(s.Init)
			walkStmt(s.Assign)
			walkStmt(s.Body)
		case *ast.SelectStmt:
			walkStmt(s.Body)
		case *ast.CaseClause:
			for _, e := range s.List {
				walkExpr(e, s)
			}
			for _, c := range s.Body {
				walkStmt(c)
			}
		case *ast.CommClause:
			walkStmt(s.Comm)
			for _, c := range s.Body {
				walkStmt(c)
			}
		case *ast.DeferStmt:
			// Vars used in defer stay live until function exit — do not
			// clearRoot early (issue32477 / issue27518b defer recover paths
			// still want last-use of non-defer vars).
			if deferObjs == nil {
				deferObjs = map[types.Object]bool{}
			}
			ast.Inspect(s.Call, func(n ast.Node) bool {
				id, ok := n.(*ast.Ident)
				if !ok {
					return true
				}
				obj := fl.info.Uses[id]
				if obj == nil {
					obj = fl.info.Defs[id]
				}
				if obj != nil {
					deferObjs[obj] = true
				}
				return true
			})
			walkExpr(s.Call, s)
		case *ast.GoStmt:
			walkExpr(s.Call, s)
		case *ast.AssignStmt:
			for _, e := range s.Rhs {
				walkExpr(e, s)
			}
			for _, e := range s.Lhs {
				walkExpr(e, s)
			}
		case *ast.DeclStmt:
			if gd, ok := s.Decl.(*ast.GenDecl); ok {
				for _, sp := range gd.Specs {
					vs, ok := sp.(*ast.ValueSpec)
					if !ok {
						continue
					}
					for _, v := range vs.Values {
						walkExpr(v, s)
					}
					for _, n := range vs.Names {
						walkExpr(n, s)
					}
				}
			}
		case *ast.ExprStmt:
			walkExpr(s.X, s)
		case *ast.ReturnStmt:
			for _, e := range s.Results {
				walkExpr(e, s)
			}
		case *ast.SendStmt:
			walkExpr(s.Chan, s)
			walkExpr(s.Value, s)
		case *ast.IncDecStmt:
			walkExpr(s.X, s)
		case *ast.LabeledStmt:
			walkStmt(s.Stmt)
		default:
			ast.Inspect(s, func(n ast.Node) bool {
				if id, ok := n.(*ast.Ident); ok {
					obj := fl.info.Uses[id]
					if obj == nil {
						obj = fl.info.Defs[id]
					}
					markUse(obj, s)
				}
				return true
			})
		}
	}
	walkStmt(body)

	// Defer-captured vars: treat as live until end (no early clearRoot).
	for obj := range deferObjs {
		delete(fl.lastUseStmt, obj)
	}
}

// maybeClearRootsAfterStmt emits clearRoot for locals whose lexical last use
// was this statement (precise-enough liveness for fake GC).
func (fl *funcLower) maybeClearRootsAfterStmt(s ast.Stmt) []ir.Stmt {
	if fl.pkg == nil || !fl.pkg.needFinRoots || !fl.finFrameActive || fl.lastUseStmt == nil {
		return nil
	}
	var out []ir.Stmt
	for obj, last := range fl.lastUseStmt {
		if last != s {
			continue
		}
		if !isFinRootGoType(obj.Type()) {
			continue
		}
		if fl.rootSlot == nil {
			continue
		}
		slot, ok := fl.rootSlot[obj]
		if !ok {
			continue
		}
		out = append(out, fl.emitClearRootTemp(&ir.Const{Op: ir.OpI32Const, I64: int64(slot)}))
	}
	return out
}

func (fl *funcLower) emitSetRoot(slot int, val ir.Expr, goTy types.Type) []ir.Stmt {
	anyGo := types.Universe.Lookup("any").Type()
	boxed, bst, err := fl.coerceExprFromIR(val, goTy, anyGo, typeIface)
	if err != nil {
		boxed = val
		bst = nil
	}
	st := append([]ir.Stmt{}, bst...)

	fields := pointerFieldsOf(goTy)
	if len(fields) == 0 {
		st = append(st, &ir.ExprStmt{X: &ir.Instr{
			Op:   ir.OpCall,
			Func: "runtime.setRoot",
			Args: []ir.Expr{
				&ir.Const{Op: ir.OpI32Const, I64: int64(slot)},
				boxed,
			},
		}})
		return st
	}

	// One pointer field (common): setRoot2(slot, parent, field).
	if len(fields) == 1 {
		fieldEx, fst, err := fl.finRootFieldGet(val, goTy, fields[0])
		if err != nil {
			st = append(st, &ir.ExprStmt{X: &ir.Instr{
				Op:   ir.OpCall,
				Func: "runtime.setRoot",
				Args: []ir.Expr{&ir.Const{Op: ir.OpI32Const, I64: int64(slot)}, boxed},
			}})
			return st
		}
		st = append(st, fst...)
		fboxed, fbst, err := fl.coerceExprFromIR(fieldEx, fields[0].typ, anyGo, typeIface)
		if err != nil {
			st = append(st, &ir.ExprStmt{X: &ir.Instr{
				Op:   ir.OpCall,
				Func: "runtime.setRoot",
				Args: []ir.Expr{&ir.Const{Op: ir.OpI32Const, I64: int64(slot)}, boxed},
			}})
			return st
		}
		st = append(st, fbst...)
		st = append(st, &ir.ExprStmt{X: &ir.Instr{
			Op:   ir.OpCall,
			Func: "runtime.setRoot2",
			Args: []ir.Expr{
				&ir.Const{Op: ir.OpI32Const, I64: int64(slot)},
				boxed,
				fboxed,
			},
		}})
		return st
	}

	// Multiple fields: set parent, then each field in its own slot (KeepAlive
	// on parent will not clear them — rare in language tests).
	st = append(st, &ir.ExprStmt{X: &ir.Instr{
		Op:   ir.OpCall,
		Func: "runtime.setRoot",
		Args: []ir.Expr{&ir.Const{Op: ir.OpI32Const, I64: int64(slot)}, boxed},
	}})
	for _, f := range fields {
		fieldEx, fst, err := fl.finRootFieldGet(val, goTy, f)
		if err != nil {
			continue
		}
		st = append(st, fst...)
		fboxed, fbst, err := fl.coerceExprFromIR(fieldEx, f.typ, anyGo, typeIface)
		if err != nil {
			continue
		}
		st = append(st, fbst...)
		kid := fl.rootSeq
		fl.rootSeq++
		st = append(st, &ir.ExprStmt{X: &ir.Instr{
			Op:   ir.OpCall,
			Func: "runtime.setRoot",
			Args: []ir.Expr{&ir.Const{Op: ir.OpI32Const, I64: int64(kid)}, fboxed},
		}})
	}
	return st
}

type finField struct {
	name string
	typ  types.Type
}

func pointerFieldsOf(goTy types.Type) []finField {
	if goTy == nil {
		return nil
	}
	t := types.Unalias(goTy)
	if p, ok := t.(*types.Pointer); ok {
		t = types.Unalias(p.Elem())
	}
	if n, ok := t.(*types.Named); ok {
		t = n.Underlying()
	}
	st, ok := t.(*types.Struct)
	if !ok {
		return nil
	}
	var out []finField
	for i := 0; i < st.NumFields(); i++ {
		f := st.Field(i)
		if isPointer(f.Type()) || isIface(f.Type()) || isSlice(f.Type()) || isMap(f.Type()) {
			out = append(out, finField{name: f.Name(), typ: f.Type()})
		}
	}
	return out
}

func (fl *funcLower) finRootFieldGet(recv ir.Expr, recvGo types.Type, f finField) (ir.Expr, []ir.Stmt, error) {
	elem := types.Unalias(recvGo)
	if p, ok := elem.(*types.Pointer); ok {
		elem = p.Elem()
	}
	stIR, err := fl.mapType(elem)
	if err != nil {
		return nil, nil, err
	}
	stName := refTypeName(stIR)
	if stName == "" || !irStructHasField(fl.mod, stName, f.name) {
		return nil, nil, fmt.Errorf("fin root field: %s has no field %s", stName, f.name)
	}
	return &ir.Instr{
		Op:    ir.OpStructGet,
		Type:  &ir.Ref{Named: stName},
		Field: f.name,
		Args:  []ir.Expr{recv},
	}, nil, nil
}

func (fl *funcLower) emitSetGlobalRoot(obj types.Object, val ir.Expr, goTy types.Type) []ir.Stmt {
	if fl.pkg == nil || obj == nil {
		return nil
	}
	slot := fl.pkg.allocGlobalRootSlot(obj)
	st := []ir.Stmt{}
	if fl.pendingMethodRecv != nil {
		st = append(st, &ir.ExprStmt{X: &ir.Instr{
			Op:   ir.OpCall,
			Func: "runtime.registerFinSlotEdge",
			Args: []ir.Expr{
				fl.pendingMethodRecv,
				&ir.Const{Op: ir.OpI32Const, I64: int64(slot)},
			},
		}})
		fl.pendingMethodRecv = nil
	}
	// Nil assigns must clearGlobalRoot (not box typed-nil into any).
	if val == nil || isIRNil(val) {
		st = append(st, &ir.ExprStmt{X: &ir.Instr{
			Op:   ir.OpCall,
			Func: "runtime.clearGlobalRoot",
			Args: []ir.Expr{&ir.Const{Op: ir.OpI32Const, I64: int64(slot)}},
		}})
		return st
	}
	anyGo := types.Universe.Lookup("any").Type()
	boxed, bst, err := fl.coerceExprFromIR(val, goTy, anyGo, typeIface)
	if err != nil {
		boxed = val
		bst = nil
	}
	st = append(st, bst...)
	st = append(st, &ir.ExprStmt{X: &ir.Instr{
		Op:   ir.OpCall,
		Func: "runtime.setGlobalRoot",
		Args: []ir.Expr{
			&ir.Const{Op: ir.OpI32Const, I64: int64(slot)},
			boxed,
		},
	}})
	return st
}

func isIRNil(val ir.Expr) bool {
	switch v := val.(type) {
	case *ir.Const:
		return v.Op == ir.OpRefNull
	case *ir.Instr:
		return v.Op == ir.OpRefNull
	}
	return false
}

func (fl *funcLower) emitNoteGlobal(val ir.Expr, goTy types.Type) []ir.Stmt {
	anyGo := types.Universe.Lookup("any").Type()
	boxed, bst, err := fl.coerceExprFromIR(val, goTy, anyGo, typeIface)
	if err != nil {
		boxed = val
		bst = nil
	}
	st := append([]ir.Stmt{}, bst...)
	st = append(st, &ir.ExprStmt{X: &ir.Instr{
		Op:   ir.OpCall,
		Func: "runtime.noteGlobal",
		Args: []ir.Expr{boxed},
	}})
	return st
}

func (fl *funcLower) emitRegisterFinEdge(kid, parent ir.Expr) ir.Stmt {
	return &ir.ExprStmt{X: &ir.Instr{
		Op:   ir.OpCall,
		Func: "runtime.registerFinEdge",
		Args: []ir.Expr{kid, parent},
	}}
}

// coerceExprFromIR boxes an already-lowered IR value into an interface.
func (fl *funcLower) coerceExprFromIR(val ir.Expr, srcGo, dstGo types.Type, want ir.Type) (ir.Expr, []ir.Stmt, error) {
	if srcGo != nil && types.Identical(types.Unalias(srcGo), types.Unalias(dstGo)) {
		return val, nil, nil
	}
	if isIface(srcGo) {
		return val, nil, nil
	}
	tmp := fl.newTemp(want)
	ex, stmts, err := fl.valueToIface(val, srcGo)
	if err != nil {
		return nil, nil, err
	}
	stmts = append(stmts, fl.assignTemp(tmp, ex))
	return fl.useTemp(tmp), stmts, nil
}

func (fl *funcLower) valueToIface(val ir.Expr, srcGo types.Type) (ir.Expr, []ir.Stmt, error) {
	dst := types.Universe.Lookup("any").Type()
	if err := fl.ensureIfaceMethodInstances(srcGo, dst); err != nil {
		return nil, nil, err
	}
	itab := desc.ItabGlobal(dst, srcGo)
	return &ir.Instr{
		Op:     ir.OpIfaceMake,
		Type:   typeIface,
		Global: itab,
		Str:    "type:" + desc.TypeKey(srcGo),
		Field:  boxKind(srcGo),
		Args:   []ir.Expr{val},
	}, nil, nil
}

func (fl *funcLower) emitNoteRootTemp(val ir.Expr) (slotExpr ir.Expr, stmts []ir.Stmt) {
	tmp := fl.newTemp(ir.TypeI32)
	stmts = []ir.Stmt{fl.assignTemp(tmp, &ir.Instr{
		Op:   ir.OpCall,
		Func: "runtime.noteRoot",
		Args: []ir.Expr{val},
		Type: ir.TypeI32,
	})}
	return fl.useTemp(tmp), stmts
}

func (fl *funcLower) emitClearRootTemp(slot ir.Expr) ir.Stmt {
	return &ir.ExprStmt{X: &ir.Instr{
		Op:   ir.OpCall,
		Func: "runtime.clearRoot",
		Args: []ir.Expr{slot},
	}}
}

// wrapFinRoots pushes a root frame around the function and notes pointer params.
func (fl *funcLower) wrapFinRoots(fd *ast.FuncDecl, body *ir.Seq) *ir.Seq {
	fl.finFrameActive = true
	fid := fl.newVar("fid", ir.TypeI32)
	enter := fl.assignVar(fid, &ir.Instr{
		Op:   ir.OpCall,
		Func: "runtime.enterRootFrame",
		Type: ir.TypeI32,
	})
	leave := []ir.Stmt{&ir.ExprStmt{X: &ir.Instr{
		Op:   ir.OpCall,
		Func: "runtime.leaveRootFrame",
		Args: []ir.Expr{fl.useVar(fid)},
	}}}

	var preamble []ir.Stmt
	preamble = append(preamble, enter)

	// Root all pointer-ish params (last-use clearRoot drops them later).
	if fl.sig != nil {
		params := fl.sig.Params()
		for i := 0; i < params.Len(); i++ {
			p := params.At(i)
			if !isFinRootGoType(p.Type()) {
				continue
			}
			v := fl.vars[p]
			if v == nil && i < len(fl.params) {
				v = fl.params[i]
			}
			if v == nil {
				continue
			}
			slot := fl.allocRootSlot(p)
			preamble = append(preamble, fl.emitSetRoot(slot, fl.useVar(v), p.Type())...)
		}
		if recv := fl.sig.Recv(); recv != nil && isFinRootGoType(recv.Type()) {
			v := fl.vars[recv]
			if v != nil {
				slot := fl.allocRootSlot(recv)
				preamble = append(preamble, fl.emitSetRoot(slot, fl.useVar(v), recv.Type())...)
			}
		}
	}

	newBody := fl.rewriteReturns(body, leave)
	if !endsWithReturn(newBody) && !endsWithUnreachable(newBody) {
		newBody.Stmts = append(newBody.Stmts, leave...)
		if len(fl.results) == 0 {
			newBody.Stmts = append(newBody.Stmts, &ir.Return{})
		}
	}
	return &ir.Seq{Stmts: append(preamble, newBody.Stmts...)}
}

// maybeSetRootAfterAssign updates the fin root slot after a local assign.
func (fl *funcLower) maybeSetRootAfterAssign(obj types.Object, rhs ir.Expr) []ir.Stmt {
	if fl.pkg == nil || !fl.pkg.needFinRoots || !fl.finFrameActive || obj == nil {
		return nil
	}
	if !isFinRootGoType(obj.Type()) {
		return nil
	}
	slot := fl.allocRootSlot(obj)
	return fl.emitSetRoot(slot, rhs, obj.Type())
}
