package lower

import (
	"fmt"
	"go/ast"
	"go/token"
	"go/types"
	"sort"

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

// isFinRootObj reports whether local obj gets a fin root slot.
func (fl *funcLower) isFinRootObj(obj types.Object) bool {
	if obj == nil {
		return false
	}
	if isFinRootGoType(obj.Type()) {
		return true
	}
	return fl.addrTakenRoots != nil && fl.addrTakenRoots[obj]
}

// scanKeepAliveVars records locals passed to runtime.KeepAlive (live-until
// semantics via keepAliveFin). Also builds lastUseStmt / rootClearAfter for
// clearRoot-after-last-use so pointer locals are not over-kept
// (typeparam/chans), and addrTakenRoots for &s struct locals.
func (fl *funcLower) scanKeepAliveVars(body *ast.BlockStmt) {
	if body == nil || fl.info == nil {
		return
	}
	fl.keepAliveVars = map[types.Object]bool{}
	fl.lastUseStmt = map[types.Object]ast.Stmt{}
	fl.rootClearAfter = map[ast.Stmt][]types.Object{}
	fl.addrTakenRoots = map[types.Object]bool{}
	var deferObjs map[types.Object]bool
	// path holds the statements enclosing the one being walked, outermost
	// first; lastPath snapshots it at each local's latest use.
	var path []ast.Stmt
	lastPath := map[types.Object][]ast.Stmt{}

	identObj := func(id *ast.Ident) types.Object {
		if obj := fl.info.Uses[id]; obj != nil {
			return obj
		}
		return fl.info.Defs[id]
	}
	markUse := func(obj types.Object, stmt ast.Stmt) {
		if obj == nil || stmt == nil {
			return
		}
		if _, ok := obj.(*types.Var); !ok {
			return
		}
		// Package globals are handled via setGlobalRoot, not frame slots.
		if fl.pkg != nil {
			if _, ok := fl.pkg.globals[obj]; ok {
				return
			}
		}
		fl.lastUseStmt[obj] = stmt
		lastPath[obj] = append(lastPath[obj][:0], path...)
	}
	// markAddrTaken records the struct local whose storage &e (or an
	// implicit &e for a pointer-receiver method) refers to.
	markAddrTaken := func(e ast.Expr) {
		for {
			switch x := e.(type) {
			case *ast.ParenExpr:
				e = x.X
				continue
			case *ast.SelectorExpr:
				if sel := fl.info.Selections[x]; sel == nil || sel.Indirect() {
					return
				}
				e = x.X
				continue
			case *ast.Ident:
				v, ok := identObj(x).(*types.Var)
				if !ok || v.IsField() || v.Pos() < body.Pos() || v.Pos() >= body.End() {
					return
				}
				if _, isStruct := types.Unalias(v.Type()).Underlying().(*types.Struct); isStruct && len(pointerFieldsOf(v.Type())) > 0 {
					fl.addrTakenRoots[v] = true
				}
			}
			return
		}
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
				markUse(identObj(x), stmt)
			case *ast.UnaryExpr:
				if x.Op == token.AND {
					markAddrTaken(x.X)
				}
			case *ast.SelectorExpr:
				if sel := fl.info.Selections[x]; sel != nil && sel.Kind() != types.FieldVal {
					if fn, ok := sel.Obj().(*types.Func); ok {
						if r := fn.Type().(*types.Signature).Recv(); r != nil && isPointer(r.Type()) && !isPointer(fl.typeOf(x.X)) {
							markAddrTaken(x.X)
						}
					}
				}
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
		path = append(path, s)
		defer func() { path = path[:len(path)-1] }()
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
			walkStmt(s.Body)
			walkStmt(s.Post)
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

	// Named results stay live until leaveRootFrame (issue27518b return slot).
	if fl.sig != nil {
		res := fl.sig.Results()
		for i := 0; i < res.Len(); i++ {
			delete(fl.lastUseStmt, res.At(i))
		}
	}
	// Defer-captured vars: treat as live until end (no early clearRoot).
	for obj := range deferObjs {
		delete(fl.lastUseStmt, obj)
	}
	var lastObjs []types.Object
	for obj := range fl.lastUseStmt {
		lastObjs = append(lastObjs, obj)
	}
	sort.Slice(lastObjs, func(i, j int) bool {
		return objSortLess(lastObjs[i], lastObjs[j])
	})
	for _, obj := range lastObjs {
		last := fl.lastUseStmt[obj]
		clearStmt := last
		if path := lastPath[obj]; len(path) > 0 {
			for _, enc := range path {
				if loopKeepsVarLive(enc, obj, fl.info) {
					clearStmt = enc
					break
				}
			}
		}
		fl.rootClearAfter[clearStmt] = append(fl.rootClearAfter[clearStmt], obj)
	}
}

// loopKeepsVarLive reports a for/range that encloses a use of obj and does
// not declare obj, so obj stays rooted across iterations.
func loopKeepsVarLive(s ast.Stmt, obj types.Object, info *types.Info) bool {
	switch s := s.(type) {
	case *ast.ForStmt:
		return !stmtDeclaresObj(s.Init, obj, info)
	case *ast.RangeStmt:
		return !exprDeclaresObj(s.Key, obj, info) && !exprDeclaresObj(s.Value, obj, info)
	}
	return false
}

func stmtDeclaresObj(s ast.Stmt, obj types.Object, info *types.Info) bool {
	if s == nil || obj == nil || info == nil {
		return false
	}
	switch s := s.(type) {
	case *ast.AssignStmt:
		if s.Tok != token.DEFINE {
			return false
		}
		for _, lhs := range s.Lhs {
			if exprDeclaresObj(lhs, obj, info) {
				return true
			}
		}
	case *ast.DeclStmt:
		gd, ok := s.Decl.(*ast.GenDecl)
		if !ok {
			return false
		}
		for _, sp := range gd.Specs {
			vs, ok := sp.(*ast.ValueSpec)
			if !ok {
				continue
			}
			for _, n := range vs.Names {
				if info.Defs[n] == obj {
					return true
				}
			}
		}
	}
	return false
}

func exprDeclaresObj(e ast.Expr, obj types.Object, info *types.Info) bool {
	id, ok := e.(*ast.Ident)
	if !ok || id.Name == "_" || info == nil {
		return false
	}
	return info.Defs[id] == obj
}

type clearRootsMode int

const (
	clearRootsAll clearRootsMode = iota
	clearRootsPtrs
	clearRootsAddrTaken
)

// maybeClearRootsAfterStmtMode emits clearRoot for locals whose lexical last
// use was this statement. Mode selects pointer args (pre-call), addr-taken
// structs (post-call), or both (ordinary statements).
func (fl *funcLower) maybeClearRootsAfterStmtMode(s ast.Stmt, mode clearRootsMode) []ir.Stmt {
	if fl.pkg == nil || !fl.pkg.needFinRoots || !fl.finFrameActive || fl.rootSlot == nil {
		return nil
	}
	var objs []types.Object
	if fl.rootClearAfter != nil {
		objs = fl.rootClearAfter[s]
	} else if fl.lastUseStmt != nil {
		for obj, last := range fl.lastUseStmt {
			if last == s {
				objs = append(objs, obj)
			}
		}
		sort.Slice(objs, func(i, j int) bool {
			return objSortLess(objs[i], objs[j])
		})
	}
	var out []ir.Stmt
	seen := map[types.Object]bool{}
	for _, obj := range objs {
		if obj == nil || seen[obj] {
			continue
		}
		seen[obj] = true
		if !fl.isFinRootObj(obj) {
			continue
		}
		addrTaken := fl.addrTakenRoots != nil && fl.addrTakenRoots[obj]
		switch mode {
		case clearRootsPtrs:
			if addrTaken {
				continue
			}
		case clearRootsAddrTaken:
			if !addrTaken {
				continue
			}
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

	expandTy := goTy
	expandVal := val
	unboxIface := false
	if isIface(goTy) && fl.rootSrcGo != nil {
		if elem, _, isArr, isSl := finRootContainer(fl.rootSrcGo); (isArr || isSl) && isPointerishFinElem(elem) {
			expandTy = fl.rootSrcGo
			unboxIface = true
		}
	}
	if elem, n, isArr, isSl := finRootContainer(expandTy); (isArr || isSl) && isPointerishFinElem(elem) {
		if unboxIface {
			bv := fl.newTemp(typeIface)
			st = append(st, fl.assignTemp(bv, boxed))
			boxed = fl.useTemp(bv)
			uv, ust, uerr := fl.finRootUnboxIface(boxed, expandTy)
			if uerr != nil {
				return append(st, &ir.ExprStmt{X: &ir.Instr{
					Op:   ir.OpCall,
					Func: "runtime.setRoot",
					Args: []ir.Expr{&ir.Const{Op: ir.OpI32Const, I64: int64(slot)}, boxed},
				}})
			}
			bundle := fl.emitRootBundle(slot, boxed, uv, expandTy, elem, n, isArr)
			st = append(st, &ir.If{
				Cond: &ir.Instr{Op: ir.OpRefIsNull, Args: []ir.Expr{boxed}},
				Then: &ir.Seq{Stmts: []ir.Stmt{&ir.ExprStmt{X: &ir.Instr{
					Op:   ir.OpCall,
					Func: "runtime.setRoot",
					Args: []ir.Expr{&ir.Const{Op: ir.OpI32Const, I64: int64(slot)}, boxed},
				}}}},
				Else: &ir.Seq{Stmts: append(ust, bundle...)},
			})
			return st
		}
		return append(st, fl.emitRootBundle(slot, boxed, expandVal, expandTy, elem, n, isArr)...)
	}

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
			if !fl.isFinRootObj(p) {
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
		if recv := fl.sig.Recv(); recv != nil && fl.isFinRootObj(recv) {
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
// Prefer the destination local so Call/alloc RHS expressions are not
// re-evaluated (issue32477: setRoot(new(T)) must not allocate a second T).
// Addr-taken struct locals are rooted as *T so KeepAlive(s) with s *T matches
// the parent iface (stackobj / issue27518b).
func (fl *funcLower) maybeSetRootAfterAssign(obj types.Object, rhs ir.Expr) []ir.Stmt {
	if fl.pkg == nil || !fl.pkg.needFinRoots || !fl.finFrameActive || obj == nil {
		return nil
	}
	if !fl.isFinRootObj(obj) {
		return nil
	}
	slot := fl.allocRootSlot(obj)
	goTy := obj.Type()
	if fl.addrTakenRoots != nil && fl.addrTakenRoots[obj] {
		if _, isStruct := types.Unalias(goTy).Underlying().(*types.Struct); isStruct {
			goTy = types.NewPointer(goTy)
		}
	}
	if v := fl.vars[obj]; v != nil {
		return fl.emitSetRoot(slot, fl.useVar(v), goTy)
	}
	var st []ir.Stmt
	if _, isName := rhs.(*ir.Name); !isName && rhs != nil {
		if ty, err := fl.mapType(obj.Type()); err == nil && ty != nil {
			tmp := fl.newTemp(ty)
			st = append(st, fl.assignTemp(tmp, rhs))
			rhs = fl.useTemp(tmp)
		}
	}
	st = append(st, fl.emitSetRoot(slot, rhs, goTy)...)
	return st
}

func isPointerishFinElem(t types.Type) bool {
	if t == nil {
		return false
	}
	return isPointer(t) || isIface(t) || isSlice(t) || isMap(t) || isChan(t)
}

func finRootContainer(t types.Type) (elem types.Type, n int64, isArr, isSl bool) {
	if t == nil {
		return nil, 0, false, false
	}
	switch u := types.Unalias(t).Underlying().(type) {
	case *types.Array:
		return u.Elem(), u.Len(), true, false
	case *types.Slice:
		return u.Elem(), 0, false, true
	}
	return nil, 0, false, false
}

func (fl *funcLower) finRootUnboxIface(boxed ir.Expr, concrete types.Type) (ir.Expr, []ir.Stmt, error) {
	irTy, err := fl.mapType(concrete)
	if err != nil {
		return nil, nil, err
	}
	data := ir.Expr(&ir.Instr{
		Op:    ir.OpStructGet,
		Type:  typeIface,
		Field: "data",
		Args:  []ir.Expr{boxed},
	})
	if r, ok := irTy.(*ir.Ref); ok {
		castTy := &ir.Ref{Null: true, Named: r.Named, Heap: r.Heap}
		data = &ir.Instr{Op: ir.OpRefCast, Type: castTy, Args: []ir.Expr{data}}
		irTy = castTy
	}
	tmp := fl.newTemp(irTy)
	return fl.useTemp(tmp), []ir.Stmt{fl.assignTemp(tmp, data)}, nil
}

// emitRootBundle roots parent and each pointerish array/slice element so an
// iface-held []*T still keeps s[i] (issue46725).
func (fl *funcLower) emitRootBundle(slot int, parent, container ir.Expr, containerGo, elemGo types.Type, n int64, isArr bool) []ir.Stmt {
	anyGo := types.Universe.Lookup("any").Type()
	slotEx := &ir.Const{Op: ir.OpI32Const, I64: int64(slot)}
	capN := n
	if !isArr {
		capN = 0
	}
	st := []ir.Stmt{&ir.ExprStmt{X: &ir.Instr{
		Op:   ir.OpCall,
		Func: "runtime.rootBundleStart",
		Args: []ir.Expr{slotEx, parent, &ir.Const{Op: ir.OpI32Const, I64: capN}},
	}}}
	if container == nil {
		return st
	}
	elemIR, err := fl.mapType(elemGo)
	if err != nil {
		return st
	}
	contIR, err := fl.mapType(containerGo)
	if err != nil {
		return st
	}
	cv := fl.newVar("rb", contIR)
	st = append(st, fl.assignVar(cv, container))

	addElem := func(idx ir.Expr) []ir.Stmt {
		var get ir.Expr
		if isArr {
			arrTy := contIR
			get = &ir.Instr{Op: ir.OpArrayGet, Type: arrTy, Args: []ir.Expr{fl.useVar(cv), idx}}
		} else {
			get = &ir.Instr{Op: ir.OpSliceGet, Type: elemIR, Args: []ir.Expr{fl.useVar(cv), idx}}
		}
		boxed, bst, berr := fl.coerceExprFromIR(get, elemGo, anyGo, typeIface)
		if berr != nil {
			return nil
		}
		out := append([]ir.Stmt{}, bst...)
		out = append(out, &ir.ExprStmt{X: &ir.Instr{
			Op:   ir.OpCall,
			Func: "runtime.rootBundleAdd",
			Args: []ir.Expr{slotEx, boxed},
		}})
		return out
	}

	var body []ir.Stmt
	if isArr {
		for i := int64(0); i < n; i++ {
			body = append(body, addElem(fl.i32const(i))...)
		}
	} else {
		lenV := fl.newVar("rblen", ir.TypeI32)
		idxV := fl.newVar("rbidx", ir.TypeI32)
		body = append(body,
			fl.assignVar(lenV, &ir.Instr{Op: ir.OpLen, Type: ir.TypeI32, Args: []ir.Expr{fl.useVar(cv)}}),
			fl.assignVar(idxV, fl.i32const(0)),
		)
		fl.labSeq++
		loopL := fmt.Sprintf("$rbloop%d", fl.labSeq)
		breakL := fmt.Sprintf("$rbbrk%d", fl.labSeq)
		loopBody := &ir.Seq{Stmts: []ir.Stmt{
			&ir.Br{Label: breakL, Cond: &ir.Instr{Op: ir.OpI32GeS, Args: []ir.Expr{fl.useVar(idxV), fl.useVar(lenV)}}},
		}}
		loopBody.Stmts = append(loopBody.Stmts, addElem(fl.useVar(idxV))...)
		loopBody.Stmts = append(loopBody.Stmts,
			fl.assignVar(idxV, &ir.Instr{Op: ir.OpI32Add, Args: []ir.Expr{fl.useVar(idxV), fl.i32const(1)}}),
			&ir.Br{Label: loopL},
		)
		body = append(body, &ir.Block{Name: breakL, Body: &ir.Seq{Stmts: []ir.Stmt{
			&ir.Loop{Name: loopL, Body: loopBody},
		}}})
	}
	st = append(st, &ir.If{
		Cond: &ir.Instr{Op: ir.OpRefIsNull, Args: []ir.Expr{fl.useVar(cv)}},
		Then: &ir.Seq{},
		Else: &ir.Seq{Stmts: body},
	})
	return st
}

func (fl *funcLower) noteRootSrcGo(dstGo, srcGo types.Type) {
	if dstGo != nil && isIface(dstGo) && srcGo != nil && !isIface(srcGo) && !isTypeParam(srcGo) {
		if fl.pkg != nil && len(fl.pkg.subst) > 0 {
			srcGo = fl.pkg.subst.Apply(srcGo)
		}
		fl.rootSrcGo = srcGo
		return
	}
	fl.rootSrcGo = nil
}

func (fl *funcLower) clearRootSrcGo() {
	fl.rootSrcGo = nil
}

// coerceFinParent boxes parent for registerFinEdge without cloning arrays/structs
// so the edge identity matches the live local.
func (fl *funcLower) coerceFinParent(parent ast.Expr) (ir.Expr, []ir.Stmt, error) {
	anyGo := types.Universe.Lookup("any").Type()
	src := fl.typeOf(parent)
	if src == nil || isUntypedNil(src) {
		return &ir.Instr{Op: ir.OpRefNull, Type: typeIface}, nil, nil
	}
	if isIface(src) {
		return fl.coerceExpr(parent, anyGo, typeIface)
	}
	srcIR, err := fl.mapType(src)
	if err != nil {
		return nil, nil, err
	}
	x, stmts, err := fl.expr(parent, srcIR)
	if err != nil {
		return nil, nil, err
	}
	if err := fl.ensureIfaceMethodInstances(src, anyGo); err != nil {
		return nil, nil, err
	}
	return fl.boxIRToIface(x, src, anyGo), stmts, nil
}

func finParentIdent(e ast.Expr) *ast.Ident {
	for {
		switch x := e.(type) {
		case *ast.ParenExpr:
			e = x.X
		case *ast.Ident:
			return x
		default:
			return nil
		}
	}
}
