package lower

import (
	"fmt"
	"go/ast"
	"go/token"
	"go/types"
	"strconv"
	"strings"

	"github.com/achille-roussel/wasmgc-go/internal/ir"
	"github.com/achille-roussel/wasmgc-go/internal/mono"
)

type pkgLower struct {
	fset  *token.FileSet
	files []*ast.File
	pkg   *types.Package
	info  *types.Info
	mod   *ir.Module
	meta  *meta
	mono  *mono.Table
	subst mono.Subst // active while lowering a specialization

	initCount int
	initLower *funcLower                  // shared across package var inits
	globals   map[types.Object]*ir.Global // package-level vars
	// globalCellElem marks package vars stored as $go.cell.* (address-taken
	// scalars/refs that need a fat-pointer base). The value is the element IR type.
	globalCellElem map[types.Object]ir.Type

	// traceCaller is set when this package references runtime.Caller /
	// Callers / FuncForPC. Function prologues then push/pop synthetic frames.
	traceCaller bool
	// needFuncPC is set when this package calls reflect.Value.Pointer.
	// Only then do top-level func values use $go.clos.named + registerFuncPC
	// (issue58300); gating keeps fmt hello/float under size budgets.
	needFuncPC bool
	// needFinRoots is set when this package calls runtime.SetFinalizer.
	// Function prologues push root frames; pointer locals update slots so
	// the fake GC can approximate stack/global reachability. Gated so fmt
	// hello never emits enterRootFrame / noteGlobal.
	needFinRoots bool
	// needGoexit is set when any function calls runtime.Goexit / goexit.
	// Defer frames then catch $go.goexit, run remaining defers, and rethrow.
	needGoexit bool
	// globalRootSlot maps package vars to setGlobalRoot indices.
	globalRootSlot map[types.Object]int
}

func (l *pkgLower) lower() error {
	if l.globals == nil {
		l.globals = map[types.Object]*ir.Global{}
	}
	if l.globalCellElem == nil {
		l.globalCellElem = map[types.Object]ir.Type{}
	}
	l.traceCaller = packageUsesCaller(l.info, l.files)
	l.needFuncPC = packageUsesValuePointer(l.info, l.files)
	l.needFinRoots = packageUsesSetFinalizer(l.info, l.files)
	if l.meta != nil && l.meta.needsGoexit {
		l.needGoexit = true
	} else {
		l.needGoexit = packageUsesGoexit(l.info, l.files)
		if l.needGoexit && l.meta != nil {
			l.meta.needsGoexit = true
		}
	}
	// rtlink lowers rewrite packages after user packages; inherit the module flag.
	if l.mod != nil {
		if md := metaOf(l.mod); md != nil && md.needsGoexit {
			l.needGoexit = true
		}
	}
	// Runtime stubs define pushFrame/Caller; instrumenting them would
	// clearRecoverOk inside pushFrame and break deferred recover().
	if l.pkg != nil && l.pkg.Path() == "runtime" {
		l.traceCaller = false
		l.needFinRoots = false
	}
	// reflect defines Value.Pointer itself; do not force named clos there.
	if l.pkg != nil && l.pkg.Path() == "reflect" {
		l.needFuncPC = false
	}
	addrTaken := l.collectAddrTakenGlobals()

	// Pass 1: declare every package var as a global so forward refs
	// (e.g. unicode.TurkishCase = _TurkishCase) resolve via lookupGlobal.
	// Collect initializers keyed by RHS so Pass 2 can emit them in
	// types.Info.InitOrder (blanks participate — issue5244).
	type varInit struct {
		name  *ast.Ident
		obj   types.Object
		ty    ir.Type // element / value IR type (not the cell wrapper)
		gname string
		val   ast.Expr // nil → emit Go zero value (needed for struct refs)
	}
	type multiInit struct {
		names []*ast.Ident
		val   ast.Expr
	}
	type rhsInit struct {
		multi  *multiInit
		single *varInit // named or blank side-effect (obj may be nil)
	}
	rhsPending := map[ast.Expr]*rhsInit{}
	var zeroPending []varInit
	for _, f := range l.files {
		for _, d := range f.Decls {
			gd, ok := d.(*ast.GenDecl)
			if !ok || gd.Tok != token.VAR {
				continue
			}
			for _, sp := range gd.Specs {
				vs := sp.(*ast.ValueSpec)
				multi := len(vs.Names) > 1 && len(vs.Values) == 1
				if multi {
					rhsPending[vs.Values[0]] = &rhsInit{
						multi: &multiInit{names: vs.Names, val: vs.Values[0]},
					}
				}
				for i, name := range vs.Names {
					if name.Name == "_" {
						// var _ = f() still runs f for side effects (blank.go);
						// scheduled via InitOrder so deps like g in issue5244
						// are initialized first.
						if !multi && vs.Values != nil && i < len(vs.Values) {
							rhsPending[vs.Values[i]] = &rhsInit{
								single: &varInit{name: name, val: vs.Values[i]},
							}
						}
						continue
					}
					obj := l.info.Defs[name]
					if obj == nil {
						continue
					}
					ty, err := l.mapType(obj.Type())
					if err != nil {
						return l.errorf(name, "%v", err)
					}
					gname := pkgIRPrefix(l.pkg) + "." + name.Name
					gTyp := ty
					if addrTaken[obj] {
						cellName, err := l.ensureCellType(ty)
						if err != nil {
							return l.errorf(name, "%v", err)
						}
						gTyp = &ir.Ref{Named: cellName, Null: true}
						l.globalCellElem[obj] = ty
					}
					g := &ir.Global{Name: gname, Typ: gTyp, Mut: true}
					l.mod.Globals = append(l.mod.Globals, g)
					l.globals[obj] = g
					if multi {
						// Initialized via rhsPending multi entry.
						continue
					}
					if vs.Values != nil && i < len(vs.Values) {
						rhsPending[vs.Values[i]] = &rhsInit{
							single: &varInit{
								name: name, obj: obj, ty: ty, gname: gname, val: vs.Values[i],
							},
						}
					} else if addrTaken[obj] || needsHeapZero(obj.Type(), ty) {
						// Wasm defaults refnull globals to null, but Go's zero
						// for a struct value is a usable empty object (e.g.
						// sync.Map / sync.Mutex package vars). Address-taken
						// scalars always need a cell allocated in init.
						zeroPending = append(zeroPending, varInit{
							name: name, obj: obj, ty: ty, gname: gname,
						})
					}
				}
			}
		}
	}

	// Pass 2: zero-init first, then InitOrder (includes blank side-effects).
	var initStmts []ir.Stmt
	emitSingle := func(vi *varInit) error {
		if l.initLower == nil {
			l.initLower = l.newInitLower()
		}
		fl := l.initLower
		var ex ir.Expr
		var stmts []ir.Stmt
		var err error
		if vi.name != nil && vi.name.Name == "_" {
			want := fl.typeOf(vi.val)
			var irt ir.Type
			if want != nil {
				irt, err = fl.mapType(want)
				if err != nil {
					return err
				}
			}
			ex, stmts, err = fl.expr(vi.val, irt)
			if err != nil {
				return err
			}
			initStmts = append(initStmts, stmts...)
			if ex != nil {
				initStmts = append(initStmts, &ir.ExprStmt{X: &ir.Instr{Op: ir.OpDrop, Args: []ir.Expr{ex}}})
			}
			return nil
		}
		if vi.val != nil {
			ex, stmts, err = fl.coerceExpr(vi.val, vi.obj.Type(), vi.ty)
		} else if z, ok := fl.goZeroValue(vi.obj.Type(), vi.ty); ok {
			ex = z
		} else {
			ex, err = fl.zeroValue(vi.ty)
		}
		if err != nil {
			return err
		}
		initStmts = append(initStmts, stmts...)
		initStmts = append(initStmts, fl.storeGlobalInit(vi.obj, vi.gname, ex)...)
		return nil
	}
	for i := range zeroPending {
		if err := emitSingle(&zeroPending[i]); err != nil {
			return err
		}
	}
	emitted := map[ast.Expr]bool{}
	for _, init := range l.info.InitOrder {
		if init == nil || init.Rhs == nil {
			continue
		}
		if emitted[init.Rhs] {
			continue
		}
		ri := rhsPending[init.Rhs]
		if ri == nil {
			continue
		}
		emitted[init.Rhs] = true
		if ri.multi != nil {
			if l.initLower == nil {
				l.initLower = l.newInitLower()
			}
			stmts, err := l.lowerPkgMultiValueSpec(l.initLower, ri.multi.names, ri.multi.val)
			if err != nil {
				return err
			}
			initStmts = append(initStmts, stmts...)
			continue
		}
		if ri.single != nil {
			if err := emitSingle(ri.single); err != nil {
				return err
			}
		}
	}
	// Any initializer not present in InitOrder (should be rare) — keep
	// declaration-order fallback so we do not drop side effects.
	for rhs, ri := range rhsPending {
		if emitted[rhs] {
			continue
		}
		if ri.multi != nil {
			if l.initLower == nil {
				l.initLower = l.newInitLower()
			}
			stmts, err := l.lowerPkgMultiValueSpec(l.initLower, ri.multi.names, ri.multi.val)
			if err != nil {
				return err
			}
			initStmts = append(initStmts, stmts...)
			continue
		}
		if ri.single != nil {
			if err := emitSingle(ri.single); err != nil {
				return err
			}
		}
	}

	type fnDecl struct {
		file *ast.File
		decl *ast.FuncDecl
	}
	var funcs []fnDecl
	var inits []fnDecl
	var bodyless []fnDecl
	for _, f := range l.files {
		for _, d := range f.Decls {
			fd, ok := d.(*ast.FuncDecl)
			if !ok {
				continue
			}
			if fd.Body == nil {
				// Body-less: asm / intrinsic / wasmimport candidate (design 12).
				bodyless = append(bodyless, fnDecl{f, fd})
				continue
			}
			if fd.Name.Name == "init" && fd.Recv == nil && (fd.Type.Params == nil || len(fd.Type.Params.List) == 0) {
				inits = append(inits, fnDecl{f, fd})
				continue
			}
			funcs = append(funcs, fnDecl{f, fd})
		}
	}

	if len(initStmts) > 0 {
		name := l.initName()
		var preamble []ir.Stmt
		if l.initLower != nil {
			fl := l.initLower
			for _, v := range fl.extraLocals {
				preamble = append(preamble, &ir.VarDef{Var: v})
			}
			// Same zero-init as lowerFunc: non-defaultable locals (e.g. $go.string
			// temps from string([]byte{…}) in package vars) must be assigned at
			// entry or V8 rejects the synthetic init ("uninitialized
			// non-defaultable local"). Branch-only assigns in bytesToString are
			// not enough for Wasm GC validation.
			for _, v := range fl.extraLocals {
				if fl.scratch[v] {
					continue
				}
				if r, ok := v.Typ.(*ir.Ref); ok && strings.HasPrefix(r.Named, "$go.cell.") {
					continue
				}
				if goTy := fl.goTypeOfLocal(v); goTy != nil {
					if z, ok := fl.goZeroValue(goTy, v.Typ); ok {
						preamble = append(preamble, fl.assignVar(v, z))
					} else if needsZeroInit(v.Typ) {
						z, err := fl.zeroValue(v.Typ)
						if err != nil {
							return err
						}
						preamble = append(preamble, fl.assignVar(v, z))
					}
					continue
				}
				if !needsZeroInit(v.Typ) && !isNamedStructRef(v.Typ) {
					continue
				}
				z, err := fl.zeroValue(v.Typ)
				if err != nil {
					return err
				}
				preamble = append(preamble, fl.assignVar(v, z))
			}
		}
		body := &ir.Seq{Stmts: append(preamble, append(initStmts, &ir.Return{})...)}
		locals := []*ir.Var(nil)
		if l.initLower != nil {
			locals = l.initLower.extraLocals
		}
		l.mod.Funcs = append(l.mod.Funcs, &ir.Func{Name: name, Locals: locals, Body: body})
		l.meta.initOrder = append(l.meta.initOrder, name)
	}

	for _, id := range inits {
		name := l.initName()
		fn, err := l.lowerFunc(id.decl, name)
		if err != nil {
			return err
		}
		l.mod.Funcs = append(l.mod.Funcs, fn)
		l.meta.initOrder = append(l.meta.initOrder, name)
	}
	for _, fd := range funcs {
		// Skip generic origins: specialized copies are emitted by emitMonoInstances.
		// Methods of generic types have TypeParams on the receiver, not the method.
		if obj, _ := l.info.Defs[fd.decl.Name].(*types.Func); obj != nil {
			if isGenericOrigin(obj) {
				continue
			}
		}
		name := l.funcIRName(fd.decl)
		if name == "main.main" {
			l.meta.hasMain = true
		}
		fn, err := l.lowerFunc(fd.decl, name)
		if err != nil {
			return err
		}
		l.mod.Funcs = append(l.mod.Funcs, fn)
	}
	for _, fd := range bodyless {
		name := l.funcName(fd.decl.Name.Name)
		fn, err := l.lowerBodyless(fd.decl, name)
		if err != nil {
			return err
		}
		l.mod.Funcs = append(l.mod.Funcs, fn)
	}
	return l.emitMonoInstances()
}

func (l *pkgLower) newInitLower() *funcLower {
	return &funcLower{
		pkg:    l,
		fset:   l.fset,
		info:   l.info,
		mod:    l.mod,
		irName: pkgIRPrefix(l.pkg) + ".init",
		vars:   map[types.Object]*ir.Var{},
		labels: map[string]*labelTargets{},
	}
}

// lowerPkgMultiValueSpec lowers `var a, b = f()` / `var v, ok = m[k]` (and
// blank forms like `var _, _ = bal()`) at package scope.
func (l *pkgLower) lowerPkgMultiValueSpec(fl *funcLower, names []*ast.Ident, rhs ast.Expr) ([]ir.Stmt, error) {
	lhs := make([]ast.Expr, len(names))
	for i, n := range names {
		lhs[i] = n
	}
	fake := &ast.AssignStmt{Tok: token.ASSIGN, Lhs: lhs, Rhs: []ast.Expr{rhs}}
	if ta, ok := rhs.(*ast.TypeAssertExpr); ok {
		return fl.multiAssignTypeAssert(fake, ta, nil)
	}
	if u, ok := rhs.(*ast.UnaryExpr); ok && u.Op == token.ARROW {
		return fl.multiAssignRecv(fake, u, nil)
	}
	if ix, ok := rhs.(*ast.IndexExpr); ok && isMap(fl.typeOf(ix.X)) {
		return fl.mapIndexCommaOk(fake, ix, nil)
	}
	call, ok := rhs.(*ast.CallExpr)
	if !ok {
		return nil, l.errorf(rhs, "multi-value package init requires a call, type assert, or channel receive")
	}
	temps, stmts, err := fl.callMaterialize(call, nil)
	if err != nil {
		return nil, err
	}
	srcGos := fl.callResultGoTypes(call)
	for i, t := range temps {
		if i >= len(names) {
			break
		}
		name := names[i]
		var ex ir.Expr = fl.useTemp(t)
		if name.Name == "_" {
			stmts = append(stmts, &ir.ExprStmt{X: &ir.Instr{Op: ir.OpDrop, Args: []ir.Expr{ex}}})
			continue
		}
		obj := l.info.Defs[name]
		if obj == nil {
			stmts = append(stmts, &ir.ExprStmt{X: &ir.Instr{Op: ir.OpDrop, Args: []ir.Expr{ex}}})
			continue
		}
		var srcGo types.Type
		if i < len(srcGos) {
			srcGo = srcGos[i]
		}
		dstGo := obj.Type()
		if isIface(dstGo) && srcGo != nil && !isIface(srcGo) {
			ex = fl.boxIRToIface(ex, srcGo, dstGo)
		}
		g, ok := l.globals[obj]
		if !ok {
			stmts = append(stmts, &ir.ExprStmt{X: &ir.Instr{Op: ir.OpDrop, Args: []ir.Expr{ex}}})
			continue
		}
		stmts = append(stmts, fl.storeGlobalInit(obj, g.Name, ex)...)
	}
	return stmts, nil
}

// collectAddrTakenGlobals finds package-level vars whose address is taken and
// that need a fat-pointer base (everything except *Struct / *[N]T object pointers).
// Wasm i32/i64/f32/f64 globals cannot be fat-pointer bases (base is anyref), so
// those vars are spilled into $go.cell.* heap objects.
func (l *pkgLower) collectAddrTakenGlobals() map[types.Object]bool {
	out := map[types.Object]bool{}
	pkgScope := l.pkg.Scope()
	for _, f := range l.files {
		ast.Inspect(f, func(n ast.Node) bool {
			u, ok := n.(*ast.UnaryExpr)
			if !ok || u.Op != token.AND {
				return true
			}
			x := ast.Expr(u.X)
			for {
				if p, ok := x.(*ast.ParenExpr); ok {
					x = p.X
					continue
				}
				break
			}
			id, _ := x.(*ast.Ident)
			if id == nil {
				return true
			}
			obj := l.info.Uses[id]
			if obj == nil {
				obj = l.info.Defs[id]
			}
			v, ok := obj.(*types.Var)
			if !ok || v == nil || v.Pkg() != l.pkg || v.Parent() != pkgScope {
				return true
			}
			if !isObjectPointer(types.NewPointer(v.Type())) {
				out[v] = true
			}
			return true
		})
	}
	return out
}

// storeGlobalInit writes the first value of a package global during init.
// Address-taken scalars are wrapped in a freshly allocated $go.cell.*.
func (fl *funcLower) storeGlobalInit(obj types.Object, gname string, ex ir.Expr) []ir.Stmt {
	var stmts []ir.Stmt
	if _, ok := fl.pkg.globalCellElem[obj]; ok {
		g := fl.pkg.globals[obj]
		cellTy := g.Typ.(*ir.Ref).Named
		stmts = []ir.Stmt{&ir.ExprStmt{X: &ir.Instr{
			Op:     ir.OpGlobalSet,
			Global: gname,
			Args: []ir.Expr{&ir.Instr{
				Op:   ir.OpStructNew,
				Type: &ir.Ref{Named: cellTy},
				Args: []ir.Expr{ex},
			}},
		}}}
	} else {
		stmts = []ir.Stmt{&ir.ExprStmt{X: &ir.Instr{
			Op:     ir.OpGlobalSet,
			Global: gname,
			Args:   []ir.Expr{ex},
		}}}
	}
	if fl.pkg != nil && fl.pkg.needFinRoots && obj != nil && isFinRootGoType(obj.Type()) {
		stmts = append(stmts, fl.emitSetGlobalRoot(obj, ex, obj.Type())...)
	}
	return stmts
}

// readGlobal loads a package var, unwrapping $go.cell.*.v when applicable.
func (fl *funcLower) readGlobal(obj types.Object, g *ir.Global) ir.Expr {
	if _, ok := fl.pkg.globalCellElem[obj]; ok {
		cellTy := g.Typ.(*ir.Ref).Named
		return &ir.Instr{
			Op:    ir.OpStructGet,
			Type:  &ir.Ref{Named: cellTy},
			Field: "v",
			Args:  []ir.Expr{&ir.Instr{Op: ir.OpGlobalGet, Global: g.Name}},
		}
	}
	return &ir.Instr{Op: ir.OpGlobalGet, Global: g.Name}
}

// writeGlobal stores into a package var, updating $go.cell.*.v when applicable.
func (fl *funcLower) writeGlobal(obj types.Object, g *ir.Global, rhs ir.Expr) []ir.Stmt {
	var stmts []ir.Stmt
	if _, ok := fl.pkg.globalCellElem[obj]; ok {
		cellTy := g.Typ.(*ir.Ref).Named
		stmts = []ir.Stmt{&ir.ExprStmt{X: &ir.Instr{
			Op:    ir.OpStructSet,
			Type:  &ir.Ref{Named: cellTy},
			Field: "v",
			Args: []ir.Expr{
				&ir.Instr{Op: ir.OpGlobalGet, Global: g.Name},
				rhs,
			},
		}}}
	} else {
		stmts = []ir.Stmt{&ir.ExprStmt{X: &ir.Instr{
			Op:     ir.OpGlobalSet,
			Global: g.Name,
			Args:   []ir.Expr{rhs},
		}}}
	}
	if fl.pkg != nil && fl.pkg.needFinRoots && obj != nil && isFinRootGoType(obj.Type()) {
		stmts = append(stmts, fl.emitSetGlobalRoot(obj, rhs, obj.Type())...)
	}
	return stmts
}

// needsHeapZero reports whether a package var with no explicit initializer
// still needs an init that writes the Go zero value. Wasm leaves refnull
// globals as null, which matches pointer/slice/map/chan/iface/func zeros,
// but not named-struct or string values.
func needsHeapZero(goTy types.Type, irTy ir.Type) bool {
	if goTy == nil || irTy == nil {
		return false
	}
	goTy = types.Unalias(goTy)
	switch goTy.Underlying().(type) {
	case *types.Pointer, *types.Slice, *types.Map, *types.Chan, *types.Signature, *types.Interface:
		return false
	case *types.Array:
		// Wasm leaves array-typed globals as null; Go zero is array.new_default.
		return true
	}
	switch t := irTy.(type) {
	case *ir.Ref:
		if t.Named == "$go.string" || t.Named == "$go.complex64" || t.Named == "$go.complex128" {
			return true
		}
		if strings.HasPrefix(t.Named, "$go.struct.") {
			return true
		}
		// Array IR names ($go.array.*, $go.bytes, $go.i32s, …).
		if strings.HasPrefix(t.Named, "$go.array.") || t.Named == "$go.bytes" ||
			t.Named == "$go.i16s" || t.Named == "$go.i32s" || t.Named == "$go.i64s" ||
			t.Named == "$go.f32s" || t.Named == "$go.f64s" {
			return true
		}
	}
	return false
}

func (l *pkgLower) initName() string {
	// Continue past any inits already in the module (AppendFiles / Ensure*
	// may lower runtime pieces in several passes).
	prefix := pkgIRPrefix(l.pkg) + ".init."
	for {
		name := prefix + strconv.Itoa(l.initCount)
		l.initCount++
		if l.mod.LookupFunc(name) == nil {
			return name
		}
	}
}

func (l *pkgLower) funcName(name string) string {
	return pkgIRPrefix(l.pkg) + "." + name
}

// pkgIRPrefix is the IR qualifier for funcs/globals/types of pkg.
// Packages whose Path differs from Name (unicode/utf8, internal/strconv) use a
// sanitized path so internal/strconv and strconv do not collide on "strconv".
func pkgIRPrefix(pkg *types.Package) string {
	if pkg == nil {
		return "main"
	}
	if pkg.Name() == "main" {
		return "main"
	}
	path := pkg.Path()
	if path == "" || path == pkg.Name() {
		return pkg.Name()
	}
	return strings.ReplaceAll(path, "/", ".")
}

func (l *pkgLower) funcIRName(fd *ast.FuncDecl) string {
	obj, _ := l.info.Defs[fd.Name].(*types.Func)
	if obj == nil {
		return l.funcName(fd.Name.Name)
	}
	if fd.Recv != nil {
		return methodIRName(obj)
	}
	return l.funcName(fd.Name.Name)
}

func (l *pkgLower) lowerFunc(fd *ast.FuncDecl, irName string) (*ir.Func, error) {
	fl, err := l.newFuncLower(fd, irName)
	if err != nil {
		return nil, err
	}
	// Enable setRoot during body lowering for named funcs only (wrapFinRoots
	// later emits enter/leave). Closures keep finFrameActive false.
	if l.needFinRoots {
		fl.finFrameActive = true
		fl.scanKeepAliveVars(fd.Body)
		// Prealloc param/recv slots so last-use clearRoot can fire during
		// body lowering (issue32477); wrapFinRoots later emits setRoot.
		if fl.sig != nil {
			params := fl.sig.Params()
			for i := 0; i < params.Len(); i++ {
				p := params.At(i)
				if fl.isFinRootObj(p) {
					fl.allocRootSlot(p)
				}
			}
			if recv := fl.sig.Recv(); recv != nil && fl.isFinRootObj(recv) {
				fl.allocRootSlot(recv)
			}
		}
	}

	// Pre-scan for recover so the prologue is installed before body lowering
	// finishes (recover sites set the flag during expr lowering too).
	if containsRecover(fd.Body, fl.info) {
		fl.needsRecoverPrologue = true
		fl.allowVar = fl.newVar("allow", ir.TypeI32)
	}
	if containsPanicCall(fd.Body, fl.info) {
		fl.mayPanic = true
	}
	if err := fl.preinstallClosureCells(fd.Body); err != nil {
		return nil, err
	}
	// Skip preinstallAddrTakenCells: boxing every &x before lowering breaks
	// encoding/base64 padding and encoding/xml Unmarshal. Lazy cells in
	// addrOf + plainDirty/writeVar cover sieve2/escape.go.

	body, err := fl.stmtBlock(fd.Body)
	if err != nil {
		return nil, err
	}
	seq, ok := body.(*ir.Seq)
	if !ok {
		seq = &ir.Seq{Stmts: []ir.Stmt{body}}
	}
	// Ensure void functions end with return when falling off the end.
	// Switch/type-switch may already append unreachable; do not add a second.
	if len(fl.results) == 0 && !endsWithReturn(seq) && !endsWithUnreachable(seq) {
		seq.Stmts = append(seq.Stmts, &ir.Return{})
	}
	// Non-void: falling off the end after an infinite loop (for { return })
	// needs unreachable so Wasm validation sees a result on every path.
	// Named results: implicit return of the result locals.
	if len(fl.results) > 0 && !endsWithReturn(seq) && !endsWithUnreachable(seq) {
		if len(fl.namedResults) > 0 {
			args := make([]ir.Expr, len(fl.namedResults))
			for i, v := range fl.namedResults {
				args[i] = fl.useVar(v)
			}
			seq.Stmts = append(seq.Stmts, &ir.Return{Results: args})
		} else {
			seq.Stmts = append(seq.Stmts, &ir.Unreachable{})
		}
	}

	// Clone by-value array/struct params/receivers when the callee mutates
	// them (docs/design/03): caller must not observe the write.
	var clones []ir.Stmt
	for i := 0; i < fl.sig.Params().Len(); i++ {
		p := fl.sig.Params().At(i)
		if isPointer(p.Type()) || !needsValueClone(p.Type()) {
			continue
		}
		if !fl.paramMutated(p, fd.Body) {
			continue
		}
		clone, err := fl.cloneStruct(fl.vars[p], p.Type())
		if err != nil {
			return nil, err
		}
		clones = append(clones, clone...)
	}
	if recv := fl.sig.Recv(); recv != nil && !isPointer(recv.Type()) && needsValueClone(recv.Type()) {
		if fl.paramMutated(recv, fd.Body) {
			clone, err := fl.cloneStruct(fl.vars[recv], recv.Type())
			if err != nil {
				return nil, err
			}
			clones = append(clones, clone...)
		}
	}

	var preamble []ir.Stmt
	for _, v := range fl.namedResults {
		preamble = append(preamble, &ir.VarDef{Var: v})
	}
	for _, v := range fl.extraLocals {
		preamble = append(preamble, &ir.VarDef{Var: v})
	}
	// Zero-init non-defaultable locals and Go value zeros that Wasm leaves
	// null (named struct values, strings). *T shares $go.struct.* IR with T —
	// use the Go type so pointer locals stay null (e.g. var errInit *SemanticError).
	for _, v := range append(fl.namedResults, fl.extraLocals...) {
		if fl.scratch[v] {
			continue
		}
		if r, ok := v.Typ.(*ir.Ref); ok && strings.HasPrefix(r.Named, "$go.cell.") {
			continue
		}
		if goTy := fl.goTypeOfLocal(v); goTy != nil {
			if z, ok := fl.goZeroValue(goTy, v.Typ); ok {
				preamble = append(preamble, fl.assignVar(v, z))
			} else if needsZeroInit(v.Typ) {
				z, err := fl.zeroValue(v.Typ)
				if err != nil {
					return nil, err
				}
				preamble = append(preamble, fl.assignVar(v, z))
			}
			continue
		}
		if !needsZeroInit(v.Typ) && !isNamedStructRef(v.Typ) {
			continue
		}
		z, err := fl.zeroValue(v.Typ)
		if err != nil {
			return nil, err
		}
		preamble = append(preamble, fl.assignVar(v, z))
	}
	// Allocate capture cells and copy initial values.
	for _, ci := range fl.cellInits {
		preamble = append(preamble, fl.assignVar(ci.cell, &ir.Instr{
			Op:   ir.OpStructNew,
			Type: &ir.Ref{Named: ci.cellTy},
			Args: []ir.Expr{fl.useVar(ci.orig)},
		}))
	}
	preamble = append(preamble, clones...)
	if fl.needsRecoverPrologue && !fl.hasDefer {
		preamble = append(preamble, fl.recoverPrologue()...)
	} else if !fl.needsRecoverPrologue && !isCallerFrameHelper(irName) {
		// Drop recoverOk inherited from a deferred caller so recover() in
		// nested helpers does not succeed (issue73916). Skip frame helpers:
		// deferred bodies call pushFrame before recoverPrologue captures
		// allow, and clearing here would make recover() always fail.
		preamble = append(preamble, fl.clearRecoverOk()...)
	}
	if len(preamble) > 0 {
		seq.Stmts = append(preamble, seq.Stmts...)
	}

	if fl.hasDefer {
		seq, err = fl.applyDeferPass(seq)
		if err != nil {
			return nil, err
		}
		fl.pkg.meta.needsEH = true
	}
	if fl.mayPanic || fl.needsRecoverPrologue {
		fl.pkg.meta.needsEH = true
	}
	if l.traceCaller {
		seq = fl.wrapCallerTrace(fd, seq)
	}
	// Skip func literals: concurrent go func() { SetFinalizer } (deferfin)
	// interleaved curFrame updates; named funcs cover abi/map, issue30476,
	// stackobj. Literals still get setRoot via assigns when inside a named
	// frame.
	if l.needFinRoots && fd != nil {
		seq = fl.wrapFinRoots(fd, seq)
	}

	locals := append(fl.namedResults, fl.extraLocals...)
	if fl.allowVar != nil {
		locals = append(locals, fl.allowVar)
	}
	if fl.defersVar != nil {
		locals = append(locals, fl.defersVar)
	}
	return &ir.Func{
		Name:    irName,
		Params:  fl.params,
		Results: fl.results,
		Body:    seq,
		Locals:  locals,
	}, nil
}

func containsRecover(body *ast.BlockStmt, info *types.Info) bool {
	found := false
	ast.Inspect(body, func(n ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok {
			return true
		}
		id, ok := call.Fun.(*ast.Ident)
		if !ok {
			return true
		}
		if obj := info.Uses[id]; obj != nil {
			if b, ok := obj.(*types.Builtin); ok && b.Name() == "recover" {
				found = true
				return false
			}
		}
		if id.Name == "recover" {
			found = true
			return false
		}
		return true
	})
	return found
}

func containsPanicCall(body *ast.BlockStmt, info *types.Info) bool {
	found := false
	ast.Inspect(body, func(n ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok {
			return true
		}
		id, ok := call.Fun.(*ast.Ident)
		if !ok {
			return true
		}
		if obj := info.Uses[id]; obj != nil {
			if b, ok := obj.(*types.Builtin); ok && b.Name() == "panic" {
				found = true
				return false
			}
		}
		if id.Name == "panic" {
			found = true
			return false
		}
		return true
	})
	return found
}

// lowerBodyless emits an IR func for asm/intrinsic/linkname binding.
// Known linkname trampolines get a real body so package tests can call them
// (math/rand.runtime_rand → runtime.rand).
func (l *pkgLower) lowerBodyless(fd *ast.FuncDecl, irName string) (*ir.Func, error) {
	fl, err := l.newFuncLower(fd, irName)
	if err != nil {
		return nil, err
	}
	body := &ir.Seq{}
	// //go:wasmimport is not parsed yet (bridge.go). syscall.runtimeExit must
	// call the host go.runtime.exit import; an empty bodyless stub is a no-op
	// and breaks os.Exit(0) success paths (issue18725, switch.go Exit, …).
	if fd.Name != nil && fd.Name.Name == "runtimeExit" && len(fl.params) == 1 && len(fl.results) == 0 {
		p := fl.params[0]
		body = &ir.Seq{Stmts: []ir.Stmt{
			&ir.ExprStmt{X: &ir.Instr{
				Op:   ir.OpCall,
				Func: "runtime.exit",
				Args: []ir.Expr{&ir.Name{Raw: p.Name, Var: p}},
			}},
			&ir.Unreachable{},
		}}
	}
	if fd.Name != nil && fd.Name.Name == "runtime_rand" && len(fl.params) == 0 && len(fl.results) == 1 {
		// //go:linkname runtime_rand runtime.rand — math/rand does not import
		// runtime, so PackageHigh never links runtime.rand. Emit a tiny
		// xorshift trampoline with a package-local state global instead.
		stateName := irName + ".$state"
		if l.mod.LookupGlobal(stateName) == nil {
			l.mod.Globals = append(l.mod.Globals, &ir.Global{
				Name: stateName,
				Typ:  ir.TypeI64,
				Mut:  true,
				Init: &ir.Const{Op: ir.OpI64Const, I64: 0x4d595df4d0f33173},
			})
		}
		s := &ir.Var{Name: "s", Typ: ir.TypeI64}
		i64c := func(v int64) ir.Expr { return &ir.Const{Op: ir.OpI64Const, I64: v} }
		body = &ir.Seq{Stmts: []ir.Stmt{
			&ir.VarDef{Var: s},
			&ir.Assign{Lhs: []ir.Dest{{Name: "s", Var: s}}, Rhs: &ir.Instr{
				Op: ir.OpGlobalGet, Global: stateName, Type: ir.TypeI64,
			}},
			// s ^= s << 13
			&ir.Assign{Lhs: []ir.Dest{{Name: "s", Var: s}}, Rhs: &ir.Instr{
				Op: ir.OpI64Xor, Args: []ir.Expr{
					&ir.Name{Raw: "s", Var: s},
					&ir.Instr{Op: ir.OpI64Shl, Args: []ir.Expr{
						&ir.Name{Raw: "s", Var: s}, i64c(13),
					}},
				},
			}},
			// s ^= s >> 7
			&ir.Assign{Lhs: []ir.Dest{{Name: "s", Var: s}}, Rhs: &ir.Instr{
				Op: ir.OpI64Xor, Args: []ir.Expr{
					&ir.Name{Raw: "s", Var: s},
					&ir.Instr{Op: ir.OpI64ShrU, Args: []ir.Expr{
						&ir.Name{Raw: "s", Var: s}, i64c(7),
					}},
				},
			}},
			// s ^= s << 17
			&ir.Assign{Lhs: []ir.Dest{{Name: "s", Var: s}}, Rhs: &ir.Instr{
				Op: ir.OpI64Xor, Args: []ir.Expr{
					&ir.Name{Raw: "s", Var: s},
					&ir.Instr{Op: ir.OpI64Shl, Args: []ir.Expr{
						&ir.Name{Raw: "s", Var: s}, i64c(17),
					}},
				},
			}},
			&ir.ExprStmt{X: &ir.Instr{
				Op: ir.OpGlobalSet, Global: stateName,
				Args: []ir.Expr{&ir.Name{Raw: "s", Var: s}},
			}},
			&ir.Return{Results: []ir.Expr{&ir.Name{Raw: "s", Var: s}}},
		}}
	}
	return &ir.Func{
		Name:    irName,
		Params:  fl.params,
		Results: fl.results,
		Body:    body,
	}, nil
}

func (l *pkgLower) newFuncLower(fd *ast.FuncDecl, irName string) (*funcLower, error) {
	obj, _ := l.info.Defs[fd.Name].(*types.Func)
	if obj == nil {
		return nil, l.errorf(fd, "no type for function %s", fd.Name.Name)
	}
	sig, _ := obj.Type().(*types.Signature)
	if sig == nil {
		return nil, l.errorf(fd, "no signature for %s", fd.Name.Name)
	}
	if isGenericOrigin(obj) {
		return nil, l.errorf(fd, "generic function %s not supported (see internal/mono)", irName)
	}

	fl := &funcLower{
		pkg:          l,
		fset:         l.fset,
		info:         l.info,
		mod:          l.mod,
		obj:          obj,
		sig:          sig,
		irName:       irName,
		callerGoName: simplifyFuncName(obj),
		vars:         map[types.Object]*ir.Var{},
		labels:       map[string]*labelTargets{},
	}

	if recv := sig.Recv(); recv != nil {
		ty, err := l.mapType(recv.Type())
		if err != nil {
			return nil, l.errorf(fd, "recv: %v", err)
		}
		name := recv.Name()
		if name == "" || name == "_" {
			name = "recv"
		}
		v := &ir.Var{Name: name, Typ: ty}
		fl.params = append(fl.params, v)
		fl.vars[recv] = v
	}

	for i := 0; i < sig.Params().Len(); i++ {
		p := sig.Params().At(i)
		ty, err := l.mapType(p.Type())
		if err != nil {
			return nil, l.errorf(fd, "param %s: %v", p.Name(), err)
		}
		name := p.Name()
		if name == "" || name == "_" {
			name = "_" + strconv.Itoa(i)
		}
		v := &ir.Var{Name: name, Typ: ty}
		fl.params = append(fl.params, v)
		fl.vars[p] = v
	}
	for i := 0; i < sig.Results().Len(); i++ {
		r := sig.Results().At(i)
		ty, err := l.mapType(r.Type())
		if err != nil {
			return nil, l.errorf(fd, "result: %v", err)
		}
		fl.results = append(fl.results, ty)
		name := r.Name()
		if name == "_" {
			// Blank named results still need locals for naked returns;
			// uniquify so IR verify accepts multiple `_` results.
			name = "_" + strconv.Itoa(i)
		}
		if name != "" {
			v := &ir.Var{Name: name, Typ: ty}
			fl.namedResults = append(fl.namedResults, v)
			fl.vars[r] = v
		}
	}
	return fl, nil
}

// paramMutated reports whether a by-value struct or array parameter must be
// cloned on entry. Assignment copies into the existing object, so reassigning
// the parameter itself (v = v.Field(i)) would otherwise overwrite the caller's
// value. Taking the address of the parameter or of one of its fields would
// likewise alias the caller.
func (fl *funcLower) paramMutated(obj types.Object, body *ast.BlockStmt) bool {
	mutated := false
	ast.Inspect(body, func(n ast.Node) bool {
		if mutated {
			return false
		}
		switch n := n.(type) {
		case *ast.AssignStmt:
			for _, lhs := range n.Lhs {
				if fl.assignsInto(lhs, obj) {
					mutated = true
					return false
				}
			}
		case *ast.UnaryExpr:
			if n.Op == token.AND && fl.addrsObject(n.X, obj) {
				mutated = true
				return false
			}
		}
		return true
	})
	return mutated
}

func (fl *funcLower) identObject(id *ast.Ident, obj types.Object) bool {
	if id == nil || obj == nil {
		return false
	}
	return fl.info.Uses[id] == obj || fl.info.Defs[id] == obj
}

// assignsInto reports an assignment that writes the parameter object: the
// parameter itself, a field, or an array element.
func (fl *funcLower) assignsInto(lhs ast.Expr, obj types.Object) bool {
	switch lhs := lhs.(type) {
	case *ast.Ident:
		return fl.identObject(lhs, obj)
	case *ast.SelectorExpr:
		if id, ok := lhs.X.(*ast.Ident); ok && fl.identObject(id, obj) {
			return true
		}
		return fl.assignsInto(lhs.X, obj)
	case *ast.IndexExpr:
		// a[i] = … mutates by-value array (or nested array field) param a.
		if id, ok := lhs.X.(*ast.Ident); ok && fl.identObject(id, obj) {
			return true
		}
		return fl.assignsInto(lhs.X, obj)
	case *ast.ParenExpr:
		return fl.assignsInto(lhs.X, obj)
	case *ast.StarExpr:
		return fl.assignsInto(lhs.X, obj)
	}
	return false
}

// addrsObject reports whether e names obj or a field or element of obj.
func (fl *funcLower) addrsObject(e ast.Expr, obj types.Object) bool {
	switch e := e.(type) {
	case *ast.Ident:
		return fl.identObject(e, obj)
	case *ast.SelectorExpr:
		return fl.addrsObject(e.X, obj)
	case *ast.IndexExpr:
		return fl.addrsObject(e.X, obj)
	case *ast.ParenExpr:
		return fl.addrsObject(e.X, obj)
	case *ast.StarExpr:
		return fl.addrsObject(e.X, obj)
	}
	return false
}

func (fl *funcLower) cloneStruct(v *ir.Var, gt types.Type) ([]ir.Stmt, error) {
	// Deep-clone into a fresh object, then reseat the local (docs/design/03).
	// gt is the concrete type. A generic specialization stores the origin
	// parameter in fl.vars, whose type is still the type parameter.
	if v == nil {
		return nil, fmt.Errorf("clone: nil parameter")
	}
	if gt != nil && len(fl.pkg.subst) > 0 {
		gt = fl.pkg.subst.Apply(gt)
	}
	if gt == nil || !needsValueClone(gt) {
		for obj, iv := range fl.vars {
			if iv == v {
				gt = obj.Type()
				if len(fl.pkg.subst) > 0 {
					gt = fl.pkg.subst.Apply(gt)
				}
				break
			}
		}
	}
	if gt == nil || !needsValueClone(gt) {
		// Fallback: shallow field copy (legacy path for IR-only vars).
		name := refTypeName(v.Typ)
		td := fl.mod.LookupType(name)
		if td == nil {
			return nil, fmt.Errorf("clone: unknown type %s", name)
		}
		var args []ir.Expr
		for _, f := range td.Fields {
			args = append(args, &ir.Instr{
				Op:    ir.OpStructGet,
				Type:  &ir.Ref{Named: name},
				Field: f.Name,
				Args:  []ir.Expr{fl.useVar(v)},
			})
		}
		return []ir.Stmt{fl.assignVar(v, &ir.Instr{
			Op:   ir.OpStructNew,
			Type: &ir.Ref{Named: name},
			Args: args,
		})}, nil
	}
	cloned, stmts, err := fl.cloneValue(fl.useVar(v), gt)
	if err != nil {
		return nil, err
	}
	return append(stmts, fl.assignVar(v, cloned)), nil
}

// needsValueClone reports whether assigning a value of t must allocate a fresh
// object (array/struct values). Pointers, slices, maps, chans, ifaces stay shared.
// js.Value is an externref despite an empty struct underlying — never clone it.
// Zero-size structs have no mutable payload to alias.
func needsValueClone(t types.Type) bool {
	if t == nil {
		return false
	}
	t = types.Unalias(t)
	if isJSValueType(t) {
		return false
	}
	if isZeroSize(t) {
		return false
	}
	switch t.Underlying().(type) {
	case *types.Array:
		return true
	case *types.Struct:
		// Func fields are copied as references, but the struct object itself
		// must still be cloned. Skipping the clone aliases the value, and an
		// in-place assignment then mutates every alias (encoding/json field lists).
		return true
	default:
		return false
	}
}

// isFreshValueAlloc reports RHS expressions that already allocate a unique
// array/struct object (composite lit, struct.new, array.new*). Cloning those
// again is redundant.
func isFreshValueAlloc(ex ir.Expr) bool {
	in, ok := ex.(*ir.Instr)
	if !ok {
		return false
	}
	switch in.Op {
	case ir.OpStructNew, ir.OpArrayNew, ir.OpArrayNewDefault, ir.OpArrayNewFixed, ir.OpArrayNewData, ir.OpLiteral:
		return true
	default:
		return false
	}
}

// cloneValue returns a deep copy of an array or struct value (docs/design/03).
// Call sites invoke $go.vclone.* so a struct swap does not inline the field copy.
func (fl *funcLower) cloneValue(src ir.Expr, goTy types.Type) (ir.Expr, []ir.Stmt, error) {
	if goTy == nil {
		return src, nil, nil
	}
	goTy = types.Unalias(goTy)
	switch goTy.Underlying().(type) {
	case *types.Array, *types.Struct:
		if fl.inlineClone {
			return fl.cloneValueInline(src, goTy)
		}
		name, irTy, err := fl.ensureValueClone(goTy)
		if err != nil {
			return nil, nil, err
		}
		return &ir.Instr{Op: ir.OpCall, Func: name, Type: irTy, Args: []ir.Expr{src}}, nil, nil
	default:
		return src, nil, nil
	}
}

func (fl *funcLower) cloneValueInline(src ir.Expr, goTy types.Type) (ir.Expr, []ir.Stmt, error) {
	goTy = types.Unalias(goTy)
	switch u := goTy.Underlying().(type) {
	case *types.Array:
		return fl.cloneArrayValue(src, goTy, u)
	case *types.Struct:
		return fl.cloneStructValue(src, goTy)
	default:
		return src, nil, nil
	}
}

func (fl *funcLower) cloneStructValue(src ir.Expr, goTy types.Type) (ir.Expr, []ir.Stmt, error) {
	irTy, err := fl.mapType(goTy)
	if err != nil {
		return nil, nil, err
	}
	name := refTypeName(irTy)
	td := fl.mod.LookupType(name)
	if td == nil {
		return nil, nil, fmt.Errorf("clone: unknown type %s", name)
	}
	st, _ := goTy.Underlying().(*types.Struct)
	// Locals (not temps): dst must be live after the null branch.
	srcV := fl.newVar("csrc", irTy)
	dstV := fl.newVar("cdst", irTy)
	var zero ir.Expr
	if z, ok := fl.goZeroValue(goTy, irTy); ok {
		zero = z
	} else {
		zero = &ir.Instr{Op: ir.OpRefNull, Type: nullableRef(irTy)}
	}
	stmts := []ir.Stmt{
		fl.assignVar(srcV, src),
		fl.assignVar(dstV, zero), // null source keeps this zero
	}
	// IR fields are Go fields with zero-size skipped (structFields), same order.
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
		return nil, nil, fmt.Errorf("clone: field count mismatch for %s (go=%d ir=%d)", name, len(goFields), len(td.Fields))
	}
	var cloneStmts []ir.Stmt
	var args []ir.Expr
	for i, f := range td.Fields {
		get := &ir.Instr{
			Op:    ir.OpStructGet,
			Type:  &ir.Ref{Named: name},
			Field: f.Name,
			Args:  []ir.Expr{fl.useVar(srcV)},
		}
		arg := ir.Expr(get)
		if needsValueClone(goFields[i].Type()) {
			cloned, pre, err := fl.cloneValueInline(get, goFields[i].Type())
			if err != nil {
				return nil, nil, err
			}
			cloneStmts = append(cloneStmts, pre...)
			arg = cloned
		}
		args = append(args, arg)
	}
	cloneStmts = append(cloneStmts, fl.assignVar(dstV, &ir.Instr{
		Op:   ir.OpStructNew,
		Type: &ir.Ref{Named: name},
		Args: args,
	}))
	stmts = append(stmts, &ir.If{
		Cond: &ir.Instr{Op: ir.OpRefIsNull, Args: []ir.Expr{fl.useVar(srcV)}},
		Then: &ir.Seq{},
		Else: &ir.Seq{Stmts: cloneStmts},
	})
	return fl.useVar(dstV), stmts, nil
}

func (fl *funcLower) cloneArrayValue(src ir.Expr, goTy types.Type, arr *types.Array) (ir.Expr, []ir.Stmt, error) {
	arrIR, err := fl.mapType(goTy)
	if err != nil {
		return nil, nil, err
	}
	r, ok := arrIR.(*ir.Ref)
	if !ok || r.Named == "" {
		return nil, nil, fmt.Errorf("clone: bad array type for %s", goTy)
	}
	if _, _, err := fl.pkg.ensureArrayType(arr.Elem()); err != nil {
		return nil, nil, err
	}
	srcV := fl.newVar("casrc", arrIR)
	dstV := fl.newVar("cadst", arrIR)
	lenV := fl.newVar("calen", ir.TypeI32)
	idxV := fl.newVar("caidx", ir.TypeI32)
	stmts := []ir.Stmt{
		fl.assignVar(srcV, src),
	}
	// A null source becomes this type's zero. The helper is shared across
	// lengths, so the non-null path sizes the clone from the source object.
	var zero ir.Expr
	if z, ok := fl.goZeroValue(goTy, arrIR); ok {
		zero = z
	} else {
		z, err := fl.allocArrayLen(r.Named, arr.Elem(), fl.i32const(arr.Len()))
		if err != nil {
			return nil, nil, err
		}
		zero = z
	}
	var cloneStmts []ir.Stmt
	cloneStmts = append(cloneStmts,
		fl.assignVar(lenV, &ir.Instr{Op: ir.OpArrayLen, Type: arrIR, Args: []ir.Expr{fl.useVar(srcV)}}),
	)
	if needsValueClone(arr.Elem()) {
		fresh, err := fl.allocArrayLen(r.Named, arr.Elem(), fl.useVar(lenV))
		if err != nil {
			return nil, nil, err
		}
		cloneStmts = append(cloneStmts, fl.assignVar(dstV, fresh))
		cloneStmts = append(cloneStmts, fl.assignVar(idxV, fl.i32const(0)))
		fl.labSeq++
		loopL := fmt.Sprintf("$vcloneloop%d", fl.labSeq)
		breakL := fmt.Sprintf("$vclonebrk%d", fl.labSeq)
		get := &ir.Instr{
			Op:   ir.OpArrayGet,
			Type: &ir.Ref{Named: r.Named},
			Args: []ir.Expr{fl.useVar(srcV), fl.useVar(idxV)},
		}
		cloned, pre, err := fl.cloneValueInline(get, arr.Elem())
		if err != nil {
			return nil, nil, err
		}
		loopBody := &ir.Seq{Stmts: []ir.Stmt{
			&ir.Br{Label: breakL, Cond: &ir.Instr{Op: ir.OpI32GeS, Args: []ir.Expr{fl.useVar(idxV), fl.useVar(lenV)}}},
		}}
		loopBody.Stmts = append(loopBody.Stmts, pre...)
		loopBody.Stmts = append(loopBody.Stmts, &ir.ExprStmt{X: &ir.Instr{
			Op:   ir.OpArraySet,
			Type: &ir.Ref{Named: r.Named},
			Args: []ir.Expr{fl.useVar(dstV), fl.useVar(idxV), cloned},
		}})
		loopBody.Stmts = append(loopBody.Stmts,
			fl.assignVar(idxV, &ir.Instr{Op: ir.OpI32Add, Args: []ir.Expr{fl.useVar(idxV), fl.i32const(1)}}),
			&ir.Br{Label: loopL},
		)
		cloneStmts = append(cloneStmts, &ir.Block{Name: breakL, Body: &ir.Seq{Stmts: []ir.Stmt{
			&ir.Loop{Name: loopL, Body: loopBody},
		}}})
	} else {
		fresh, err := fl.allocArrayLen(r.Named, arr.Elem(), fl.useVar(lenV))
		if err != nil {
			return nil, nil, err
		}
		cloneStmts = append(cloneStmts, fl.assignVar(dstV, fresh))
		cloneStmts = append(cloneStmts, &ir.ExprStmt{X: &ir.Instr{
			Op: ir.OpArrayCopy, Type: arrIR, Type2: arrIR,
			Args: []ir.Expr{
				fl.useVar(dstV), fl.i32const(0),
				fl.useVar(srcV), fl.i32const(0),
				fl.useVar(lenV),
			},
		}})
	}
	stmts = append(stmts, &ir.If{
		Cond: &ir.Instr{Op: ir.OpRefIsNull, Args: []ir.Expr{fl.useVar(srcV)}},
		Then: &ir.Seq{Stmts: []ir.Stmt{fl.assignVar(dstV, zero)}},
		Else: &ir.Seq{Stmts: cloneStmts},
	})
	return fl.useVar(dstV), stmts, nil
}

// allocArrayLen allocates an array of n elements. (ref $go.string) is not
// defaultable, so a string array is built with array.new of "". Struct and
// nested-array elements get a fresh zero in every slot. Other element types
// are defaultable and use array.new_default.
func (fl *funcLower) allocArrayLen(arrName string, elem types.Type, n ir.Expr) (ir.Expr, error) {
	aty := &ir.Ref{Named: arrName}
	if arrName == "$go.array.go.string" || isString(elem) {
		z, ok := fl.goZeroValue(types.Typ[types.String], &ir.Ref{Named: "$go.string"})
		if !ok {
			z = &ir.Instr{Op: ir.OpStringLit, Str: ""}
		}
		return &ir.Instr{Op: ir.OpArrayNew, Type: aty, Args: []ir.Expr{z, n}}, nil
	}
	if elem != nil && needsValueClone(elem) {
		elemIR, err := fl.mapType(elem)
		if err != nil {
			return nil, err
		}
		fn := fl.ensureZeroArrayFunc(arrName, elem, elemIR)
		return &ir.Instr{Op: ir.OpCall, Func: fn, Type: aty, Args: []ir.Expr{n}}, nil
	}
	return &ir.Instr{Op: ir.OpArrayNewDefault, Type: aty, Args: []ir.Expr{n}}, nil
}

// nullableRef returns a null-capable view of t for ref.null immediates.
func nullableRef(t ir.Type) ir.Type {
	if r, ok := t.(*ir.Ref); ok {
		rc := *r
		rc.Null = true
		return &rc
	}
	return t
}

func endsWithReturn(s *ir.Seq) bool {
	if s == nil || len(s.Stmts) == 0 {
		return false
	}
	_, ok := s.Stmts[len(s.Stmts)-1].(*ir.Return)
	return ok
}

func (l *pkgLower) errorf(n ast.Node, format string, args ...any) error {
	msg := fmt.Sprintf(format, args...)
	if l.fset != nil && n != nil {
		return fmt.Errorf("%s: lower: %s", l.fset.Position(n.Pos()), msg)
	}
	path := "main"
	if l.pkg != nil {
		path = l.pkg.Path()
	}
	return fmt.Errorf("%s: lower: %s", path, msg)
}

func (l *pkgLower) errorPos(pos token.Pos, format string, args ...any) error {
	msg := fmt.Sprintf(format, args...)
	if l.fset != nil && pos.IsValid() {
		return fmt.Errorf("%s: lower: %s", l.fset.Position(pos), msg)
	}
	path := "main"
	if l.pkg != nil {
		path = l.pkg.Path()
	}
	return fmt.Errorf("%s: lower: %s", path, msg)
}

func isCallerFrameHelper(irName string) bool {
	switch irName {
	case "runtime.pushFrame", "runtime.popFrame", "runtime.setFramePos", "runtime.setFrameLine":
		return true
	}
	return false
}

// packageUsesValuePointer reports whether any file calls reflect.Value.Pointer
// (issue58300 FuncForPC(ValueOf(fn).Pointer()) name recovery).
func packageUsesValuePointer(info *types.Info, files []*ast.File) bool {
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
			if obj == nil || obj.Pkg() == nil || obj.Pkg().Path() != "reflect" {
				return true
			}
			if obj.Name() != "Pointer" {
				return true
			}
			// Method Value.Pointer (recv) — not a package-level func.
			if fn, ok := obj.(*types.Func); ok {
				if sig, _ := fn.Type().(*types.Signature); sig != nil && sig.Recv() != nil {
					found = true
					return false
				}
			}
			return true
		})
		if found {
			return true
		}
	}
	return false
}

// packageUsesCaller reports whether any file references runtime.Caller,
// Callers, CallersFrames, FuncForPC, or Stack — or runtime/debug.Stack —
// the gate for frame instrumentation (traceback / debug.Stack dumps).
func packageUsesCaller(info *types.Info, files []*ast.File) bool {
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
			if obj == nil {
				return true
			}
			if obj.Pkg() == nil {
				return true
			}
			path := obj.Pkg().Path()
			switch path {
			case "runtime":
				switch obj.Name() {
				case "Caller", "Callers", "CallersFrames", "FuncForPC", "Stack":
					found = true
					return false
				}
			case "runtime/debug":
				if obj.Name() == "Stack" || obj.Name() == "PrintStack" {
					found = true
					return false
				}
			}
			return true
		})
		if found {
			return true
		}
	}
	return false
}

// wrapCallerTrace pushes a synthetic frame around the function body and pops
// it on every return and on panic (try handler). Frame line starts at the
// function body's end (defer-return PC); setFrameLine updates it at call sites.
func (fl *funcLower) wrapCallerTrace(fd *ast.FuncDecl, body *ir.Seq) *ir.Seq {
	file, line, name := fl.callerFrameMeta(fd)
	push := &ir.ExprStmt{X: &ir.Instr{
		Op:   ir.OpCall,
		Func: "runtime.pushFrame",
		Args: []ir.Expr{
			&ir.Instr{Op: ir.OpStringLit, Str: file},
			&ir.Const{Op: ir.OpI32Const, I64: int64(line)},
			&ir.Instr{Op: ir.OpStringLit, Str: name},
		},
	}}
	pop := []ir.Stmt{&ir.ExprStmt{X: &ir.Instr{Op: ir.OpCall, Func: "runtime.popFrame"}}}

	// Pop before every return.
	newBody := fl.rewriteReturns(body, pop)
	if !endsWithReturn(newBody) && !endsWithUnreachable(newBody) {
		newBody.Stmts = append(newBody.Stmts, pop...)
		if len(fl.results) == 0 {
			newBody.Stmts = append(newBody.Stmts, &ir.Return{})
		}
	}

	// Panic path: pop then rethrow so Caller walks after recover still see
	// the panicked frame until the handler finishes... Actually after recover
	// in a deferred function, the panicked frame should still be visible.
	// Popping in the EH handler would drop it too early for bug347.
	// Only pop on normal return; leave frames on panic until the function's
	// defers finish — the defer pass already runs inside the try, and
	// return-from-defer-path goes through rewriteReturns.
	// So: do NOT wrap with try-pop. Frames from panicked functions remain
	// until an explicit pop on the normal exit path. For panicking functions
	// that never return, the frame stays — good for recover+Caller walks.
	// When the panicking function's defer recover returns normally, rewriteReturns
	// pops. When unrecovered, process aborts — fine.

	out := []ir.Stmt{push}
	// Permanent base frames under main.main so Caller(5)/Caller(6) resolve
	// to runtime.main / runtime.goexit (inline_caller). Never popped.
	if name == "main.main" {
		base := func(n string) ir.Stmt {
			return &ir.ExprStmt{X: &ir.Instr{
				Op:   ir.OpCall,
				Func: "runtime.pushFrame",
				Args: []ir.Expr{
					&ir.Instr{Op: ir.OpStringLit, Str: "?"},
					&ir.Const{Op: ir.OpI32Const, I64: 1},
					&ir.Instr{Op: ir.OpStringLit, Str: n},
				},
			}}
		}
		out = []ir.Stmt{base("runtime.goexit"), base("runtime.main"), push}
	}
	return &ir.Seq{Stmts: append(out, newBody.Stmts...)}
}

func (fl *funcLower) callerFrameMeta(fd *ast.FuncDecl) (file string, line int, name string) {
	name = fl.irName
	if name == "" && fl.obj != nil {
		name = fl.obj.FullName()
	}
	// Prefer Go-style main.f over IR names with $ suffixes for Func.Name checks.
	if fl.obj != nil {
		name = types.ObjectString(fl.obj, func(p *types.Package) string {
			if p == nil {
				return ""
			}
			if p.Path() == "main" || p.Name() == "main" {
				return "main"
			}
			return p.Name()
		})
		// ObjectString yields "func (main.T).M()" — trim to main.f / main.(*T).M.
		name = simplifyFuncName(fl.obj)
	}
	if fl.fset != nil && fd != nil {
		// Position applies //line directives (issue18149/22662); File.Line does not.
		posPos := fd.Pos()
		if fd.Body != nil && fd.Body.Rbrace.IsValid() {
			posPos = fd.Body.Rbrace
		}
		pos := fl.fset.Position(posPos)
		file = pos.Filename
		line = pos.Line
		if file == "" || line <= 0 {
			pos = fl.fset.Position(fd.Pos())
			file = pos.Filename
			line = pos.Line
		}
	}
	if name == "" {
		name = "?"
	}
	return file, line, name
}

// callerPushStmtLit builds the pushFrame stmt for a func literal.
func (fl *funcLower) callerPushStmtLit(lit *ast.FuncLit, irName string) ir.Stmt {
	file, line := "?", 1
	// Prefer gc-style main.main.funcN (set on the literal's funcLower).
	name := fl.callerGoName
	if name == "" {
		name = irName
	}
	if name == "" {
		name = "main.func1"
	}
	if fl.pkg != nil && fl.pkg.pkg != nil && fl.pkg.pkg.Name() == "main" {
		if !strings.HasPrefix(name, "main.") {
			name = "main." + strings.TrimPrefix(name, "gotestcase.")
		}
	}
	if fl.fset != nil && lit != nil && lit.Body != nil {
		posPos := lit.Body.Rbrace
		if !posPos.IsValid() {
			posPos = lit.Pos()
		}
		pos := fl.fset.Position(posPos)
		if pos.Filename != "" {
			file = pos.Filename
		}
		if pos.Line > 0 {
			line = pos.Line
		}
	}
	return &ir.ExprStmt{X: &ir.Instr{
		Op:   ir.OpCall,
		Func: "runtime.pushFrame",
		Args: []ir.Expr{
			&ir.Instr{Op: ir.OpStringLit, Str: file},
			&ir.Const{Op: ir.OpI32Const, I64: int64(line)},
			&ir.Instr{Op: ir.OpStringLit, Str: name},
		},
	}}
}

func simplifyFuncName(obj *types.Func) string {
	if obj == nil {
		return ""
	}
	pkg := "main"
	if obj.Pkg() != nil {
		pkg = obj.Pkg().Name()
		if obj.Pkg().Path() == "main" {
			pkg = "main"
		}
	}
	sig := obj.Type().(*types.Signature)
	if recv := sig.Recv(); recv != nil {
		rt := recv.Type()
		star := ""
		if p, ok := rt.(*types.Pointer); ok {
			star = "*"
			rt = p.Elem()
		}
		typeName := "?"
		if n, ok := rt.(*types.Named); ok {
			typeName = n.Obj().Name()
		}
		return pkg + ".(" + star + typeName + ")." + obj.Name()
	}
	return pkg + "." + obj.Name()
}
