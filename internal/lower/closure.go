package lower

import (
	"crypto/sha1"
	"encoding/hex"
	"fmt"
	"go/ast"
	"go/token"
	"go/types"
	"sort"
	"strconv"
	"strings"

	"github.com/achille-roussel/wasmgc-go/internal/desc"
	"github.com/achille-roussel/wasmgc-go/internal/ir"
	"github.com/achille-roussel/wasmgc-go/internal/mono"
)

// Closures and func values (docs/design/03).
//
// Func values are (ref null $go.clos). $go.clos is an open struct with a
// funcref $fn field; concrete closures subtype it with typed capture fields
// (cells for variables captured by reference). call_ref passes the closure as
// the first argument. Direct calls of known funcs stay OpCall.

const closBaseName = "$go.clos"

func (l *pkgLower) ensureClosBase() {
	if l.mod.LookupType(closBaseName) != nil {
		return
	}
	l.mod.InternType(&ir.TypeDef{
		Name:  closBaseName,
		Kind:  ir.TypeStruct,
		Super: "$go.object",
		// Open: codegen treats $go.clos specially (SubOpen).
		Fields: []ir.Field{
			{Name: "fn", Type: &ir.Ref{Null: true, Heap: ir.HeapFunc}},
		},
	})
}

// mapSignature lowers a Go func type to (ref null $go.clos).
func (l *pkgLower) mapSignature(sig *types.Signature) (ir.Type, error) {
	l.ensureClosBase()
	_ = sig
	return &ir.Ref{Null: true, Named: closBaseName}, nil
}

// ensureFuncType interns the Wasm function type for a Go signature whose
// body takes a closure as the first parameter (closure / method-value body).
func (l *pkgLower) ensureFuncType(sig *types.Signature, closType string) (string, error) {
	l.ensureClosBase()
	if closType == "" {
		closType = closBaseName
	}
	var b strings.Builder
	b.WriteString("$go.func.")
	b.WriteString(sigKey(sig))
	if closType != closBaseName {
		b.WriteByte('.')
		b.WriteString(sanitizeTypeName(closType))
	}
	name := b.String()
	if l.mod.LookupType(name) != nil {
		return name, nil
	}
	params := []ir.Type{&ir.Ref{Named: closType}}
	if recv := sig.Recv(); recv != nil {
		// Method expressions / values already fold the receiver into captures
		// or as an ordinary first user param; callers pass closType only.
		_ = recv
	}
	for i := 0; i < sig.Params().Len(); i++ {
		ty, err := l.mapType(sig.Params().At(i).Type())
		if err != nil {
			return "", err
		}
		params = append(params, ty)
	}
	var results []ir.Type
	for i := 0; i < sig.Results().Len(); i++ {
		ty, err := l.mapType(sig.Results().At(i).Type())
		if err != nil {
			return "", err
		}
		results = append(results, ty)
	}
	l.mod.InternType(&ir.TypeDef{
		Name:    name,
		Kind:    ir.TypeFunc,
		Params:  params,
		Results: results,
	})
	return name, nil
}

func sigKey(sig *types.Signature) string {
	var b strings.Builder
	if recv := sig.Recv(); recv != nil {
		b.WriteString("r.")
		b.WriteString(recv.Type().String())
		b.WriteByte('.')
	}
	for i := 0; i < sig.Params().Len(); i++ {
		if i > 0 {
			b.WriteByte(',')
		}
		b.WriteString(sig.Params().At(i).Type().String())
	}
	b.WriteByte('>')
	for i := 0; i < sig.Results().Len(); i++ {
		if i > 0 {
			b.WriteByte(',')
		}
		b.WriteString(sig.Results().At(i).Type().String())
	}
	sum := sha1.Sum([]byte(b.String()))
	return hex.EncodeToString(sum[:8])
}

func sanitizeTypeName(name string) string {
	name = strings.TrimPrefix(name, "$")
	return strings.Map(func(r rune) rune {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '_' || r == '.' {
			return r
		}
		return '_'
	}, name)
}

// cellTypeName is $go.cell.<elem> for capture-by-reference cells.
func (l *pkgLower) ensureCellType(elem ir.Type) (string, error) {
	name := "$go.cell." + sanitizeTypeName(ir.TypeString(elem))
	if l.mod.LookupType(name) != nil {
		return name, nil
	}
	l.mod.InternType(&ir.TypeDef{
		Name:  name,
		Kind:  ir.TypeStruct,
		Super: "$go.object",
		Fields: []ir.Field{
			{Name: "v", Type: elem, Mut: true},
		},
	})
	return name, nil
}

// captureInfo describes one free variable captured by a closure.
type captureInfo struct {
	obj    types.Object
	name   string // field name on the clos struct
	typ    ir.Type
	cell   bool    // captured by reference via a cell
	cellTy string  // $go.cell.* when cell
	irTyp  ir.Type // type stored in the clos field (cell ref or value)
}

// funcLit lowers a function literal to a closure value.
func (fl *funcLower) funcLit(e *ast.FuncLit, want ir.Type) (ir.Expr, []ir.Stmt, error) {
	sig, ok := fl.typeOf(e).Underlying().(*types.Signature)
	if !ok {
		return nil, nil, fl.errorf(e, "func lit has no signature")
	}
	free := freeVars(e.Body, fl.info, fl.vars)
	// Also consider uses in the type params? No.
	caps, err := fl.planCaptures(free)
	if err != nil {
		return nil, nil, err
	}
	closName, err := fl.pkg.ensureClosType(caps)
	if err != nil {
		return nil, nil, fl.errorf(e, "%v", err)
	}
	// call_ref always uses func (ref $go.clos, ...); bodies take the base type.
	funcTy, err := fl.pkg.ensureFuncType(sig, closBaseName)
	if err != nil {
		return nil, nil, fl.errorf(e, "%v", err)
	}
	bodyName := fl.pkg.freshClosName("clos")
	if err := fl.emitClosBody(bodyName, e, sig, closName, caps); err != nil {
		return nil, nil, err
	}
	return fl.buildClosure(closName, funcTy, bodyName, caps)
}

func (l *pkgLower) freshClosName(prefix string) string {
	if l.meta == nil {
		l.meta = metaOf(l.mod)
	}
	l.meta.closSeq++
	return pkgIRPrefix(l.pkg) + "." + prefix + "." + strconv.Itoa(l.meta.closSeq)
}

func (l *pkgLower) ensureClosType(caps []captureInfo) (string, error) {
	l.ensureClosBase()
	if len(caps) == 0 {
		return closBaseName, nil
	}
	var b strings.Builder
	b.WriteString("$go.clos.")
	for i, c := range caps {
		if i > 0 {
			b.WriteByte('.')
		}
		b.WriteString(c.name)
		if c.cell {
			b.WriteString(".cell")
		}
		b.WriteByte('.')
		b.WriteString(sanitizeTypeName(ir.TypeString(c.irTyp)))
	}
	name := b.String()
	if len(name) > 120 {
		sum := sha1.Sum([]byte(name))
		name = "$go.clos." + hex.EncodeToString(sum[:10])
	}
	if l.mod.LookupType(name) != nil {
		return name, nil
	}
	fields := []ir.Field{
		{Name: "fn", Type: &ir.Ref{Null: true, Heap: ir.HeapFunc}},
	}
	for _, c := range caps {
		fields = append(fields, ir.Field{Name: c.name, Type: c.irTyp, Mut: false})
	}
	l.mod.InternType(&ir.TypeDef{
		Name:   name,
		Kind:   ir.TypeStruct,
		Super:  closBaseName,
		Fields: fields,
	})
	return name, nil
}

func (fl *funcLower) planCaptures(free []types.Object) ([]captureInfo, error) {
	var caps []captureInfo
	for _, obj := range free {
		ty, err := fl.mapType(obj.Type())
		if err != nil {
			return nil, err
		}
		// Capture by reference when the variable is assigned (or address-taken)
		// in the enclosing function; otherwise capture by value.
		// Range iteration variables are per-iteration in Go 1.22+: capture by
		// value so each closure records that iteration's value (not a shared cell).
		byRef := fl.pkg.varNeedsCell(obj) && !fl.rangeIterVars[obj]
		c := captureInfo{
			obj:  obj,
			name: "c_" + obj.Name(),
			typ:  ty,
		}
		if byRef {
			// Prefer an already-installed cell (e.g. #rfdefers is IR-typed as
			// refnull $go.defer while its Go type is unsafe.Pointer → any).
			if cv, ok := fl.cells[obj]; ok {
				cellTy, _ := cv.Typ.(*ir.Ref)
				c.cell = true
				c.cellTy = cellTy.Named
				c.irTyp = cv.Typ
				if v := fl.vars[obj]; v != nil {
					c.typ = v.Typ
				}
			} else {
				cell, err := fl.pkg.ensureCellType(ty)
				if err != nil {
					return nil, err
				}
				c.cell = true
				c.cellTy = cell
				c.irTyp = &ir.Ref{Named: cell}
				if err := fl.ensureLocalCell(obj, cell, ty); err != nil {
					return nil, err
				}
			}
		} else {
			c.irTyp = ty
		}
		caps = append(caps, c)
	}
	return caps, nil
}

func (fl *funcLower) ensureLocalCell(obj types.Object, cellName string, elem ir.Type) error {
	v, ok := fl.vars[obj]
	if !ok {
		return fmt.Errorf("capture %s has no local", obj.Name())
	}
	if fl.cells == nil {
		fl.cells = map[types.Object]*ir.Var{}
	}
	if _, ok := fl.cells[obj]; ok {
		return nil
	}
	// Recv()/Params and Uses may be distinct types.Object keys for the same
	// IR local (origSig vs checker Uses). Sharing one cell avoids duplicate
	// x$cell VarDefs (go/types.(*operand).assignableTo IR verify).
	for other, cv := range fl.cells {
		if fl.vars[other] == v {
			fl.cells[obj] = cv
			return nil
		}
	}
	cellVar := fl.newVar(v.Name+"$cell", &ir.Ref{Named: cellName})
	fl.cells[obj] = cellVar
	// At first use we need the cell allocated; emit at start via cellInit.
	fl.cellInits = append(fl.cellInits, cellInit{obj: obj, cell: cellVar, elem: elem, cellTy: cellName, orig: v})
	return nil
}

type cellInit struct {
	obj    types.Object
	cell   *ir.Var
	orig   *ir.Var
	elem   ir.Type
	cellTy string
}

// syncCellInitsFromOrig copies each cell's plain local into the cell.
// By-value param clones reseat the plain local after cellInit captured the
// caller's object (encoding/base64.Encoding.WithPadding: clone then &enc).
func (fl *funcLower) syncCellInitsFromOrig() []ir.Stmt {
	var out []ir.Stmt
	for _, ci := range fl.cellInits {
		if ci.orig == nil || ci.cell == nil || ci.orig == ci.cell {
			continue
		}
		out = append(out, &ir.ExprStmt{X: &ir.Instr{
			Op:    ir.OpStructSet,
			Type:  &ir.Ref{Named: ci.cellTy},
			Field: "v",
			Args:  []ir.Expr{fl.useVar(ci.cell), fl.useVar(ci.orig)},
		}})
	}
	return out
}

// uniqueParamName returns name unless a wrapper/closure param already uses it.
func uniqueParamName(params []*ir.Var, name string) string {
	taken := func(n string) bool {
		for _, p := range params {
			if p != nil && p.Name == n {
				return true
			}
		}
		return false
	}
	if name == "" || !taken(name) {
		return name
	}
	base := name
	for i := 1; ; i++ {
		cand := base + strconv.Itoa(i)
		if !taken(cand) {
			return cand
		}
	}
}

// freeVars returns objects used in body that are defined outside it and are
// locals/params of an enclosing function (not package-level).
func freeVars(body *ast.BlockStmt, info *types.Info, outer map[types.Object]*ir.Var) []types.Object {
	declared := map[types.Object]bool{}
	ast.Inspect(body, func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.AssignStmt:
			if n.Tok == token.DEFINE {
				for _, lhs := range n.Lhs {
					if id, ok := lhs.(*ast.Ident); ok {
						if obj := info.Defs[id]; obj != nil {
							declared[obj] = true
						}
					}
				}
			}
		case *ast.ValueSpec:
			for _, name := range n.Names {
				if obj := info.Defs[name]; obj != nil {
					declared[obj] = true
				}
			}
		case *ast.FuncLit:
			// Nested func lit: its own free vars are handled when it is lowered;
			// still walk for outer free vars used only inside? Skip nested bodies
			// for declared tracking but still collect uses.
			return true
		case *ast.RangeStmt:
			if n.Tok == token.DEFINE {
				if id, ok := n.Key.(*ast.Ident); ok {
					if obj := info.Defs[id]; obj != nil {
						declared[obj] = true
					}
				}
				if id, ok := n.Value.(*ast.Ident); ok {
					if obj := info.Defs[id]; obj != nil {
						declared[obj] = true
					}
				}
			}
		}
		return true
	})
	seen := map[types.Object]bool{}
	var out []types.Object
	ast.Inspect(body, func(n ast.Node) bool {
		id, ok := n.(*ast.Ident)
		if !ok {
			return true
		}
		obj := info.Uses[id]
		if obj == nil {
			return true
		}
		if declared[obj] {
			return true
		}
		// Package-level vars/funcs are GlobalGet / top-level, never captures
		// (nilptr2: var intp + func lit in a package composite lit must not
		// cell-capture intp — that dropped the fat-ptr nil check).
		if v, ok := obj.(*types.Var); ok && v.Pkg() != nil && v.Parent() == v.Pkg().Scope() {
			return true
		}
		if _, ok := outer[obj]; !ok {
			return true
		}
		if seen[obj] {
			return true
		}
		seen[obj] = true
		out = append(out, obj)
		return true
	})
	return out
}

func (fl *funcLower) emitClosBody(name string, lit *ast.FuncLit, sig *types.Signature, closName string, caps []captureInfo) error {
	fl.litSeq++
	parent := fl.callerGoName
	if parent == "" {
		parent = simplifyFuncName(fl.obj)
	}
	if parent == "" {
		parent = "main.main"
	}
	goName := parent + ".func" + strconv.Itoa(fl.litSeq)
	child := &funcLower{
		pkg:          fl.pkg,
		fset:         fl.fset,
		info:         fl.info,
		mod:          fl.mod,
		sig:          sig,
		irName:       name,
		callerGoName: goName,
		vars:         map[types.Object]*ir.Var{},
		labels:       map[string]*labelTargets{},
		cells:        map[types.Object]*ir.Var{},
	}
	// Param is the open $go.clos base so call_ref / deferRun share one func type.
	closParam := &ir.Var{Name: "clos", Typ: &ir.Ref{Named: closBaseName}}
	child.params = append(child.params, closParam)

	// Bind captures from clos fields into locals (or cell locals).
	var preamble []ir.Stmt
	captureBound := map[*ir.Var]bool{}
	closTyped := ir.Expr(child.useVar(closParam))
	if closName != closBaseName {
		closTyped = &ir.Instr{
			Op:   ir.OpRefCast,
			Type: &ir.Ref{Named: closName},
			Args: []ir.Expr{closTyped},
		}
	}
	for _, c := range caps {
		fieldGet := &ir.Instr{
			Op:    ir.OpStructGet,
			Type:  &ir.Ref{Named: closName},
			Field: c.name,
			Args:  []ir.Expr{closTyped},
		}
		if c.cell {
			v := &ir.Var{Name: child.uniqueLocalName(c.obj.Name()), Typ: c.irTyp}
			child.vars[c.obj] = v
			child.cells[c.obj] = v
			child.extraLocals = append(child.extraLocals, v)
			captureBound[v] = true
			preamble = append(preamble, &ir.VarDef{Var: v}, child.assignVar(v, fieldGet))
		} else {
			v := &ir.Var{Name: child.uniqueLocalName(c.obj.Name()), Typ: c.typ}
			child.vars[c.obj] = v
			child.extraLocals = append(child.extraLocals, v)
			captureBound[v] = true
			preamble = append(preamble, &ir.VarDef{Var: v}, child.assignVar(v, fieldGet))
		}
	}

	// Key locals by the typechecked (pre-subst) signature objects so Uses/Defs
	// lookups match. IR types come from the possibly-substituted sig.
	origSig := sig
	if tv, ok := fl.info.Types[lit]; ok && tv.Type != nil {
		if s, ok := tv.Type.Underlying().(*types.Signature); ok {
			origSig = s
		}
	}
	for i := 0; i < sig.Params().Len(); i++ {
		p := sig.Params().At(i)
		ty, err := child.mapType(p.Type())
		if err != nil {
			return err
		}
		name := p.Name()
		if name == "" {
			name = "_" + strconv.Itoa(i)
		}
		name = child.uniqueLocalName(name)
		v := &ir.Var{Name: name, Typ: ty}
		child.params = append(child.params, v)
		key := p
		if i < origSig.Params().Len() {
			key = origSig.Params().At(i)
		}
		child.vars[key] = v
	}
	for i := 0; i < sig.Results().Len(); i++ {
		r := sig.Results().At(i)
		ty, err := child.mapType(r.Type())
		if err != nil {
			return err
		}
		child.results = append(child.results, ty)
		name := r.Name()
		if name == "_" {
			name = "_" + strconv.Itoa(i)
		}
		if name != "" {
			name = child.uniqueLocalName(name)
			v := &ir.Var{Name: name, Typ: ty}
			child.namedResults = append(child.namedResults, v)
			key := r
			if i < origSig.Results().Len() {
				key = origSig.Results().At(i)
			}
			child.vars[key] = v
		}
	}

	if err := child.preinstallClosureCells(lit.Body); err != nil {
		return err
	}
	if err := child.preinstallAddrTakenCells(lit.Body); err != nil {
		return err
	}
	// DA body + proofAddrTaken before lowering (see pkg.go).
	child.setDABody(lit.Body)
	traceClos := fl.pkg != nil && fl.pkg.traceCaller && child.funcBodyNeedsCallerFrame(lit.Body)
	if traceClos {
		// Match named funcs: seed tracking from the literal's pushFrame meta.
		file, line := "?", 1
		if child.fset != nil && lit.Body != nil {
			posPos := lit.Body.Rbrace
			if !posPos.IsValid() {
				posPos = lit.Pos()
			}
			pos := child.fset.Position(posPos)
			if pos.Filename != "" {
				file = pos.Filename
			}
			if pos.Line > 0 {
				line = pos.Line
			}
		}
		child.initCallerFramePos(file, line)
	}
	body, err := child.stmtBlock(lit.Body)
	if err != nil {
		return err
	}
	seq, ok := body.(*ir.Seq)
	if !ok {
		seq = &ir.Seq{Stmts: []ir.Stmt{body}}
	}
	if len(child.results) == 0 && !endsWithReturn(seq) {
		seq.Stmts = append(seq.Stmts, &ir.Return{})
	}
	// Non-void: same as pkg.lowerFunc — fallthru after a terminating type
	// switch/block needs unreachable so Wasm sees results on every path.
	if len(child.results) > 0 && !endsWithReturn(seq) {
		if len(child.namedResults) > 0 {
			args := make([]ir.Expr, len(child.namedResults))
			for i, v := range child.namedResults {
				args[i] = child.useVar(v)
			}
			seq.Stmts = append(seq.Stmts, &ir.Return{Results: args})
		} else {
			seq.Stmts = append(seq.Stmts, &ir.Unreachable{})
		}
	}
	for _, v := range child.namedResults {
		preamble = append(preamble, &ir.VarDef{Var: v})
	}
	for _, v := range child.extraLocals {
		// already may be in preamble for captures
		found := false
		for _, s := range preamble {
			if vd, ok := s.(*ir.VarDef); ok && vd.Var == v {
				found = true
				break
			}
		}
		if !found {
			preamble = append(preamble, &ir.VarDef{Var: v})
		}
	}
	// Zero-init non-defaultable refs and Go value zeros; *T stays null.
	// Skip capture-bound locals — they were already loaded from the clos
	// fields above; re-zeroing would wipe by-value captures (e.g. range
	// iteration structs closed over by func literals).
	var zerr error
	preamble, zerr = child.appendLocalZeroInits(preamble, append(child.namedResults, child.extraLocals...), captureBound)
	if zerr != nil {
		return zerr
	}
	// Address-taken locals spill into cells (see addrOf); allocate them here.
	for _, ci := range child.cellInits {
		preamble = append(preamble, child.assignVar(ci.cell, &ir.Instr{
			Op:   ir.OpStructNew,
			Type: &ir.Ref{Named: ci.cellTy},
			Args: []ir.Expr{child.useVar(ci.orig)},
		}))
	}
	// By-value captures that later grew a cell (nested defer / addr-of):
	// applyDeferPass hoists $go.cell.* struct.new out of try, before the
	// capture load. Sync plain→cell after the load so tt.fn() does not
	// read a null cell (nilptr2 recover wrapper).
	var captureCellSyncs []ir.Stmt
	for _, ci := range child.cellInits {
		if !captureBound[ci.orig] {
			continue
		}
		captureCellSyncs = append(captureCellSyncs, &ir.ExprStmt{X: &ir.Instr{
			Op:    ir.OpStructSet,
			Type:  &ir.Ref{Named: ci.cellTy},
			Field: "v",
			Args:  []ir.Expr{child.useVar(ci.cell), child.useVar(ci.orig)},
		}})
	}
	// Match pkg.go / mono.go: when hasDefer, applyDeferPass installs the
	// recover prologue. Doing it here as well would capture allow, clear
	// recoverOk, then capture again as 0 (recover1 test2+).
	if child.needsRecoverPrologue && !child.hasDefer {
		preamble = append(preamble, child.recoverPrologue()...)
	} else if !child.needsRecoverPrologue {
		preamble = append(preamble, child.clearRecoverOk()...)
	}
	seq.Stmts = append(preamble, seq.Stmts...)
	if len(captureCellSyncs) > 0 {
		n := len(preamble)
		seq.Stmts = append(seq.Stmts[:n:n], append(captureCellSyncs, seq.Stmts[n:]...)...)
	}
	if traceClos {
		// Insert push AFTER preamble (recoverPrologue must capture
		// recoverOk before any Call) but BEFORE applyDeferPass rewrites
		// the body into try/return paths (so n stays meaningful).
		push := child.callerPushStmtLit(lit, name)
		n := len(preamble) + len(captureCellSyncs)
		if n > len(seq.Stmts) {
			n = len(seq.Stmts)
		}
		seq.Stmts = append(seq.Stmts[:n:n], append([]ir.Stmt{push}, seq.Stmts[n:]...)...)
	}
	if child.hasDefer {
		seq, err = child.applyDeferPass(seq)
		if err != nil {
			return err
		}
	}
	if traceClos {
		// Push was inserted before applyDeferPass. Pop on every normal
		// return, matching wrapCallerTrace for named functions. Without
		// this, a traced closure leaks one caller frame per call.
		pop := []ir.Stmt{&ir.ExprStmt{X: &ir.Instr{Op: ir.OpCall, Func: "runtime.popFrame"}}}
		seq = child.rewriteReturns(seq, pop)
		if !endsWithReturn(seq) && !endsWithUnreachable(seq) {
			seq.Stmts = append(seq.Stmts, pop...)
			if len(child.results) == 0 {
				seq.Stmts = append(seq.Stmts, &ir.Return{})
			}
		}
	}
	fn := &ir.Func{
		Name:    name,
		Params:  child.params,
		Results: child.results,
		Body:    seq,
		Locals:  append(child.namedResults, child.extraLocals...),
	}
	if child.allowVar != nil {
		fn.Locals = append(fn.Locals, child.allowVar)
	}
	if child.defersVar != nil {
		fn.Locals = append(fn.Locals, child.defersVar)
	}
	fl.mod.Funcs = append(fl.mod.Funcs, fn)
	return nil
}

func (fl *funcLower) buildClosure(closName, funcTy, bodyName string, caps []captureInfo) (ir.Expr, []ir.Stmt, error) {
	var stmts []ir.Stmt
	args := []ir.Expr{
		&ir.Instr{Op: ir.OpRefFunc, Func: bodyName, Type: &ir.Ref{Named: funcTy}},
	}
	for _, c := range caps {
		if c.cell {
			cv := fl.cells[c.obj]
			if cv == nil {
				return nil, nil, fmt.Errorf("missing cell for %s", c.obj.Name())
			}
			// Cells are allocated in the function preamble with the zero value.
			// Assignments that ran before ensureLocalCell (e.g. `ch := make(…)`
			// before `go func(){ … ch … }`) only updated the plain local — those
			// set plainDirty. Sync local→cell only when dirty so the child sees
			// that value. Do not sync when the cell is already authoritative
			// (closures wrote through it); a stale local would wipe them
			// (e.g. allFields = append(allFields, f) inside a loop of func lits).
			// Skip when vars[obj] is the cell itself (nested closure child that
			// already bound the capture as a cell local — syncing would write
			// the cell ref into field v).
			// Inside loops: if the plain write happened before the loop
			// (loopEntryDirty), hoist the sync once before the loop so
			// per-iteration closure creation does not wipe cell updates from
			// child closures (closure2 `a[func(){ q++ }()] = range`). Writes
			// that dirtied the plain local inside the body still sync each
			// iteration (needed for testing.M and slices iterators).
			if v := fl.vars[c.obj]; v != nil && v != cv && fl.plainDirty[c.obj] {
				cellTy := cv.Typ.(*ir.Ref).Named
				stmts = append(stmts, &ir.ExprStmt{X: &ir.Instr{
					Op:    ir.OpStructSet,
					Type:  &ir.Ref{Named: cellTy},
					Field: "v",
					Args:  []ir.Expr{fl.useVar(cv), fl.useVar(v)},
				}})
				delete(fl.plainDirty, c.obj)
			}
			args = append(args, fl.useVar(cv))
		} else {
			v := fl.vars[c.obj]
			if v == nil {
				return nil, nil, fmt.Errorf("missing var for %s", c.obj.Name())
			}
			args = append(args, fl.useVar(v))
		}
	}
	ex := ir.Expr(&ir.Instr{
		Op:   ir.OpStructNew,
		Type: &ir.Ref{Named: closName},
		Args: args,
	})
	// Func values are typed as (ref null $go.clos); upcast concrete subtypes.
	if closName != closBaseName {
		ex = &ir.Instr{Op: ir.OpRefCast, Type: &ir.Ref{Null: true, Named: closBaseName}, Args: []ir.Expr{ex}}
	}
	return ex, stmts, nil
}

const closNamedName = "$go.clos.named"

func (l *pkgLower) ensureClosNamed() {
	l.ensureClosBase()
	if l.mod.LookupType(closNamedName) != nil {
		return
	}
	l.mod.InternType(&ir.TypeDef{
		Name:  closNamedName,
		Kind:  ir.TypeStruct,
		Super: closBaseName,
		Fields: []ir.Field{
			{Name: "fn", Type: &ir.Ref{Null: true, Heap: ir.HeapFunc}},
			{Name: "pc", Type: ir.TypeI32, Mut: true},
		},
	})
}

// goRuntimeFuncName is the string runtime.Func.Name should report for fn
// (package-name.func for package-level funcs; matches gc for main.f).
func goRuntimeFuncName(fn *types.Func) string {
	if fn.Pkg() == nil {
		return fn.Name()
	}
	if fn.Type().(*types.Signature).Recv() != nil {
		return methodIRName(fn)
	}
	return fn.Pkg().Name() + "." + fn.Name()
}

// topLevelFuncValue builds an empty-capture closure for a known function.
// When the package calls reflect.Value.Pointer, uses $go.clos.named so
// Pointer can recover a synthetic PC (issue58300). Otherwise keeps the
// lean $go.clos form so fmt hello/float stay under size budgets.
func (fl *funcLower) topLevelFuncValue(fn *types.Func) (ir.Expr, []ir.Stmt, error) {
	sig := fn.Type().(*types.Signature)
	wrapper := fl.pkg.funcIRNameOf(fn) + "$clos"
	if fl.mod.LookupFunc(wrapper) == nil {
		if err := fl.pkg.emitTopLevelClosWrapper(wrapper, fn); err != nil {
			return nil, nil, err
		}
	}
	funcTy, err := fl.pkg.ensureFuncType(sig, closBaseName)
	if err != nil {
		return nil, nil, err
	}
	fnRef := &ir.Instr{Op: ir.OpRefFunc, Func: wrapper, Type: &ir.Ref{Named: funcTy}}
	if fl.pkg == nil || !fl.pkg.needFuncPC {
		if fl.pkg != nil {
			fl.pkg.ensureClosBase()
		}
		return &ir.Instr{
			Op:   ir.OpStructNew,
			Type: &ir.Ref{Named: closBaseName},
			Args: []ir.Expr{fnRef},
		}, nil, nil
	}
	fl.pkg.ensureClosNamed()
	name := goRuntimeFuncName(fn)
	pcTmp := fl.newVar("fnpc", ir.TypeI32) // preamble VarDef via extraLocals
	stmts := []ir.Stmt{
		&ir.Assign{Lhs: []ir.Dest{{Name: pcTmp.Name, Var: pcTmp}}, Rhs: &ir.Instr{
			Op: ir.OpCall, Func: "runtime.registerFuncPC",
			Args: []ir.Expr{&ir.Instr{Op: ir.OpStringLit, Str: name}},
		}},
	}
	named := &ir.Instr{
		Op:   ir.OpStructNew,
		Type: &ir.Ref{Named: closNamedName},
		Args: []ir.Expr{
			fnRef,
			&ir.Name{Raw: pcTmp.Name, Var: pcTmp},
		},
	}
	// Func values are typed as (ref null $go.clos); upcast the named subtype.
	cast := &ir.Instr{
		Op:   ir.OpRefCast,
		Type: &ir.Ref{Null: true, Named: closBaseName},
		Args: []ir.Expr{named},
	}
	return cast, stmts, nil
}

func (l *pkgLower) funcIRNameOf(fn *types.Func) string {
	if fn.Pkg() == nil {
		return fn.Name()
	}
	if fn.Type().(*types.Signature).Recv() != nil {
		return methodIRName(fn)
	}
	return pkgIRPrefix(fn.Pkg()) + "." + fn.Name()
}

// emitTopLevelClosWrapper emits a function (clos, args...) that ignores clos
// and calls the underlying top-level / method function.
func (l *pkgLower) emitTopLevelClosWrapper(wrapper string, fn *types.Func) error {
	sig := fn.Type().(*types.Signature)
	return l.emitNamedClosWrapper(wrapper, l.funcIRNameOf(fn), sig)
}

// emitNamedClosWrapper emits a (clos, args...) wrapper that ignores clos and
// calls target. Used for both ordinary top-level funcs and mono instances.
func (l *pkgLower) emitNamedClosWrapper(wrapper, target string, sig *types.Signature) error {
	l.ensureClosBase()
	closParam := &ir.Var{Name: "clos", Typ: &ir.Ref{Named: closBaseName}}
	params := []*ir.Var{closParam}
	var args []ir.Expr
	// Methods: receiver is first real param of the underlying func.
	if recv := sig.Recv(); recv != nil {
		ty, err := l.mapType(recv.Type())
		if err != nil {
			return err
		}
		v := &ir.Var{Name: "recv", Typ: ty}
		params = append(params, v)
		args = append(args, &ir.Name{Raw: v.Name, Var: v})
	}
	for i := 0; i < sig.Params().Len(); i++ {
		p := sig.Params().At(i)
		ty, err := l.mapType(p.Type())
		if err != nil {
			return err
		}
		name := p.Name()
		if name == "" {
			name = "a" + strconv.Itoa(i)
		}
		name = uniqueParamName(params, name)
		v := &ir.Var{Name: name, Typ: ty}
		params = append(params, v)
		args = append(args, &ir.Name{Raw: v.Name, Var: v})
	}
	var results []ir.Type
	for i := 0; i < sig.Results().Len(); i++ {
		ty, err := l.mapType(sig.Results().At(i).Type())
		if err != nil {
			return err
		}
		results = append(results, ty)
	}
	call := &ir.Instr{Op: ir.OpCall, Func: target, Args: args}
	body := wrapperCallBody(call, results)
	l.mod.Funcs = append(l.mod.Funcs, &ir.Func{
		Name:    wrapper,
		Params:  params,
		Results: results,
		Body:    body,
	})
	_, err := l.ensureFuncType(sig, closBaseName)
	return err
}

// monoInstFuncValue builds an empty-capture closure for a monomorphized
// generic function (e.g. equal[int] passed to EqualFunc).
func (fl *funcLower) monoInstFuncValue(inst *mono.Instance) (ir.Expr, []ir.Stmt, error) {
	fl.pkg.ensureClosBase()
	wrapper := inst.IRName + "$clos"
	if fl.mod.LookupFunc(wrapper) == nil {
		if err := fl.pkg.emitNamedClosWrapper(wrapper, inst.IRName, inst.Sig); err != nil {
			return nil, nil, err
		}
	}
	funcTy, err := fl.pkg.ensureFuncType(inst.Sig, closBaseName)
	if err != nil {
		return nil, nil, err
	}
	return &ir.Instr{
		Op:   ir.OpStructNew,
		Type: &ir.Ref{Named: closBaseName},
		Args: []ir.Expr{
			&ir.Instr{Op: ir.OpRefFunc, Func: wrapper, Type: &ir.Ref{Named: funcTy}},
		},
	}, nil, nil
}

// monoInstMethodValue lowers x.m[T] / T.m[T] as a specialized method value or
// method expression (genmeth1). MethodExpr has no captured receiver.
func (fl *funcLower) monoInstMethodValue(e ast.Expr, selExpr *ast.SelectorExpr, inst *mono.Instance, selection *types.Selection) (ir.Expr, []ir.Stmt, error) {
	if selection == nil || selection.Kind() == types.MethodExpr {
		// Method expression: function value whose first arg is the receiver.
		return fl.monoInstFuncValue(inst)
	}
	// Method value: capture receiver, call specialized IR body.
	fn := selection.Obj().(*types.Func)
	_ = fn
	recvExpr := selExpr.X
	wantRecv := inst.Sig.Recv().Type()
	if wantRecv == nil {
		wantRecv = fn.Type().(*types.Signature).Recv().Type()
		if len(inst.Subst) > 0 {
			wantRecv = inst.Subst.Apply(wantRecv)
		}
	}
	captureIR, err := fl.mapType(wantRecv)
	if err != nil {
		return nil, nil, fl.errorf(selExpr, "%v", err)
	}
	recvVal, stmts, err := fl.methodRecvSel(recvExpr, selection, wantRecv, captureIR)
	if err != nil {
		return nil, nil, err
	}
	if needsValueClone(wantRecv) && !isFreshValueAlloc(recvVal) {
		cloned, cstmts, cerr := fl.cloneValue(recvVal, wantRecv)
		if cerr != nil {
			return nil, nil, cerr
		}
		stmts = append(stmts, cstmts...)
		recvVal = cloned
	}
	recvT := fl.newTemp(captureIR)
	stmts = append(stmts, fl.assignTemp(recvT, recvVal))

	capField := "recv"
	closName := "$go.clos.method." + sanitizeTypeName(inst.IRName)
	fl.pkg.ensureClosBase()
	if fl.mod.LookupType(closName) == nil {
		fl.mod.InternType(&ir.TypeDef{
			Name:  closName,
			Kind:  ir.TypeStruct,
			Super: closBaseName,
			Fields: []ir.Field{
				{Name: "fn", Type: &ir.Ref{Null: true, Heap: ir.HeapFunc}},
				{Name: capField, Type: captureIR},
			},
		})
	}
	msig := inst.Sig
	valSig := types.NewSignatureType(nil, nil, nil, msig.Params(), msig.Results(), msig.Variadic())
	wrapper := inst.IRName + "$mval"
	if fl.mod.LookupFunc(wrapper) == nil {
		if err := fl.pkg.emitMonoMethodValueWrapper(wrapper, inst, closName, capField, captureIR); err != nil {
			return nil, nil, err
		}
	}
	funcTy, err := fl.pkg.ensureFuncType(valSig, closBaseName)
	if err != nil {
		return nil, nil, err
	}
	ex := ir.Expr(&ir.Instr{
		Op:   ir.OpStructNew,
		Type: &ir.Ref{Named: closName},
		Args: []ir.Expr{
			&ir.Instr{Op: ir.OpRefFunc, Func: wrapper, Type: &ir.Ref{Named: funcTy}},
			fl.useTemp(recvT),
		},
	})
	ex = &ir.Instr{Op: ir.OpRefCast, Type: &ir.Ref{Null: true, Named: closBaseName}, Args: []ir.Expr{ex}}
	if fl.pkg != nil && fl.pkg.needFinRoots {
		anyGo := types.Universe.Lookup("any").Type()
		recvBox, rbst, rerr := fl.coerceExprFromIR(fl.useTemp(recvT), wantRecv, anyGo, typeIface)
		if rerr == nil {
			stmts = append(stmts, rbst...)
			rt := fl.newTemp(typeIface)
			stmts = append(stmts, fl.assignTemp(rt, recvBox))
			fl.pendingMethodRecv = fl.useTemp(rt)
		}
	}
	return ex, stmts, nil
}

func (l *pkgLower) emitMonoMethodValueWrapper(wrapper string, inst *mono.Instance, closName, field string, recvIR ir.Type) error {
	msig := inst.Sig
	closParam := &ir.Var{Name: "clos", Typ: &ir.Ref{Named: closBaseName}}
	params := []*ir.Var{closParam}
	typed := ir.Expr(&ir.Name{Raw: closParam.Name, Var: closParam})
	if closName != closBaseName {
		typed = &ir.Instr{Op: ir.OpRefCast, Type: &ir.Ref{Named: closName}, Args: []ir.Expr{typed}}
	}
	callArgs := []ir.Expr{&ir.Instr{
		Op: ir.OpStructGet, Type: &ir.Ref{Named: closName}, Field: field, Args: []ir.Expr{typed},
	}}
	for i := 0; i < msig.Params().Len(); i++ {
		p := msig.Params().At(i)
		ty, err := l.mapType(p.Type())
		if err != nil {
			return err
		}
		name := p.Name()
		if name == "" {
			name = "a" + strconv.Itoa(i)
		}
		name = uniqueParamName(params, name)
		v := &ir.Var{Name: name, Typ: ty}
		params = append(params, v)
		callArgs = append(callArgs, &ir.Name{Raw: v.Name, Var: v})
	}
	var results []ir.Type
	for i := 0; i < msig.Results().Len(); i++ {
		ty, err := l.mapType(msig.Results().At(i).Type())
		if err != nil {
			return err
		}
		results = append(results, ty)
	}
	call := ir.Expr(&ir.Instr{Op: ir.OpCall, Func: inst.IRName, Args: callArgs})
	body := wrapperCallBody(call, results)
	l.mod.Funcs = append(l.mod.Funcs, &ir.Func{
		Name: wrapper, Params: params, Results: results, Body: body,
	})
	valSig := types.NewSignatureType(nil, nil, nil, msig.Params(), msig.Results(), msig.Variadic())
	_, err := l.ensureFuncType(valSig, closName)
	return err
}

// methodValue lowers x.M as a closure capturing x.
func (fl *funcLower) methodValue(e *ast.SelectorExpr, sel *types.Selection, want ir.Type) (ir.Expr, []ir.Stmt, error) {
	fn := sel.Obj().(*types.Func)
	recvExpr := e.X
	recvTy := fl.typeOf(recvExpr)
	landed := selectionRecvType(recvTy, sel)
	ifaceRecv := isIface(recvTy) || isIface(landed)
	if !ifaceRecv {
		// Type-param method value after mono: selection still names the
		// constraint method; bind the concrete implementation.
		if m := concreteMethod(recvTy, fn); m != nil {
			fn = m
		}
	}
	captureTy := recvTy
	var captureIR ir.Type
	var stmts []ir.Stmt
	var recvVal ir.Expr
	var err error
	if ifaceRecv {
		ifaceTy := landed
		if !isIface(ifaceTy) {
			ifaceTy = recvTy
		}
		captureTy = ifaceTy
		captureIR = typeIface
		recvVal, stmts, err = fl.methodRecvSel(recvExpr, sel, ifaceTy, typeIface)
		if err != nil {
			return nil, nil, err
		}
		// var i Tinter; f = i.M panics on nil interface (method5).
		ifaceT := fl.newTemp(typeIface)
		stmts = append(stmts, fl.assignTemp(ifaceT, recvVal))
		stmts = append(stmts, fl.panicIfNilRef(fl.useTemp(ifaceT)))
		recvVal = fl.useTemp(ifaceT)
	} else {
		// Capture the method's receiver shape, not the selector expression's
		// type. Go auto-addresses value exprs for pointer methods (sp.M →
		// (&sp).M) and auto-derefs pointers for value methods; methodRecvSel
		// applies that. Clos types are keyed by methodIRName, so every site
		// for (*T).M must share a fat-ptr / object-ptr recv field — capturing
		// the value type (i32) makes mval pass i32 into *T (method5).
		wantRecv := fn.Type().(*types.Signature).Recv().Type()
		captureTy = wantRecv
		captureIR, err = fl.mapType(captureTy)
		if err != nil {
			return nil, nil, fl.errorf(e, "%v", err)
		}
		recvVal, stmts, err = fl.methodRecvSel(recvExpr, sel, captureTy, captureIR)
		if err != nil {
			return nil, nil, err
		}
		// Method value on a value receiver copies the receiver at evaluation
		// (Go spec); sharing the object would alias later mutations (bug512).
		if needsValueClone(captureTy) && !isFreshValueAlloc(recvVal) {
			cloned, cstmts, cerr := fl.cloneValue(recvVal, captureTy)
			if cerr != nil {
				return nil, nil, cerr
			}
			stmts = append(stmts, cstmts...)
			recvVal = cloned
		}
	}
	recvT := fl.newTemp(captureIR)
	stmts = append(stmts, fl.assignTemp(recvT, recvVal))

	// Build a synthetic capture layout: one field for the receiver.
	capField := "recv"
	closName := "$go.clos.method." + sanitizeTypeName(methodIRName(fn))
	if ifaceRecv {
		closName = "$go.clos.method." + sanitizeTypeName(desc.TypeKey(captureTy)+"."+fn.Name())
	}
	fl.pkg.ensureClosBase()
	if fl.mod.LookupType(closName) == nil {
		fl.mod.InternType(&ir.TypeDef{
			Name:  closName,
			Kind:  ir.TypeStruct,
			Super: closBaseName,
			Fields: []ir.Field{
				{Name: "fn", Type: &ir.Ref{Null: true, Heap: ir.HeapFunc}},
				{Name: capField, Type: captureIR},
			},
		})
	}
	// Method value signature is the method type without receiver.
	msig := fn.Type().(*types.Signature)
	valSig := types.NewSignatureType(nil, nil, nil, msig.Params(), msig.Results(), msig.Variadic())
	wrapper := methodIRName(fn) + "$mval"
	if ifaceRecv {
		wrapper = "iface." + sanitizeTypeName(desc.TypeKey(captureTy)+"."+fn.Name()) + "$mval"
	}
	if fl.mod.LookupFunc(wrapper) == nil {
		if err := fl.pkg.emitMethodValueWrapper(wrapper, fn, closName, capField, captureIR, captureTy); err != nil {
			return nil, nil, err
		}
	}
	funcTy, err := fl.pkg.ensureFuncType(valSig, closBaseName)
	if err != nil {
		return nil, nil, err
	}
	ex := ir.Expr(&ir.Instr{
		Op:   ir.OpStructNew,
		Type: &ir.Ref{Named: closName},
		Args: []ir.Expr{
			&ir.Instr{Op: ir.OpRefFunc, Func: wrapper, Type: &ir.Ref{Named: funcTy}},
			fl.useTemp(recvT),
		},
	})
	ex = &ir.Instr{Op: ir.OpRefCast, Type: &ir.Ref{Null: true, Named: closBaseName}, Args: []ir.Expr{ex}}
	// Stash boxed receiver for emitSetGlobalRoot → registerFinSlotEdge
	// (issue54343: var m = p.M; m=nil releases p).
	if fl.pkg != nil && fl.pkg.needFinRoots {
		anyGo := types.Universe.Lookup("any").Type()
		recvBox, rbst, rerr := fl.coerceExprFromIR(fl.useTemp(recvT), captureTy, anyGo, typeIface)
		if rerr == nil {
			stmts = append(stmts, rbst...)
			rt := fl.newTemp(typeIface)
			stmts = append(stmts, fl.assignTemp(rt, recvBox))
			fl.pendingMethodRecv = fl.useTemp(rt)
		}
	}
	_ = want
	return ex, stmts, nil
}

func (l *pkgLower) emitMethodValueWrapper(wrapper string, fn *types.Func, closName, field string, recvIR ir.Type, recvGo types.Type) error {
	msig := fn.Type().(*types.Signature)
	closParam := &ir.Var{Name: "clos", Typ: &ir.Ref{Named: closBaseName}}
	params := []*ir.Var{closParam}
	var callArgs []ir.Expr
	typed := ir.Expr(&ir.Name{Raw: closParam.Name, Var: closParam})
	if closName != closBaseName {
		typed = &ir.Instr{Op: ir.OpRefCast, Type: &ir.Ref{Named: closName}, Args: []ir.Expr{typed}}
	}
	recvGet := &ir.Instr{
		Op:    ir.OpStructGet,
		Type:  &ir.Ref{Named: closName},
		Field: field,
		Args:  []ir.Expr{typed},
	}
	callArgs = append(callArgs, recvGet)
	for i := 0; i < msig.Params().Len(); i++ {
		p := msig.Params().At(i)
		ty, err := l.mapType(p.Type())
		if err != nil {
			return err
		}
		name := p.Name()
		if name == "" {
			name = "a" + strconv.Itoa(i)
		}
		name = uniqueParamName(params, name)
		v := &ir.Var{Name: name, Typ: ty}
		params = append(params, v)
		callArgs = append(callArgs, &ir.Name{Raw: v.Name, Var: v})
	}
	var results []ir.Type
	for i := 0; i < msig.Results().Len(); i++ {
		ty, err := l.mapType(msig.Results().At(i).Type())
		if err != nil {
			return err
		}
		results = append(results, ty)
	}
	var call ir.Expr
	if isIface(recvGo) {
		var res ir.Type
		if len(results) > 0 {
			res = results[0]
		}
		call = makeIfaceCall(fn, recvGo, callArgs, res)
	} else {
		target := methodIRName(fn)
		if l.mono != nil {
			origin := fn.Origin()
			if origin == nil {
				origin = fn
			}
			if methodNeedsMono(origin) {
				recv := msig.Recv().Type()
				if len(l.subst) > 0 {
					recv = l.subst.Apply(recv)
				}
				if namedTypeOf(recvGo) != nil {
					recv = recvGo
				}
				if inst, err := l.mono.EnsureMethod(origin, recv); err != nil {
					return err
				} else if inst != nil {
					target = inst.IRName
				}
			}
		}
		call = &ir.Instr{Op: ir.OpCall, Func: target, Args: callArgs}
	}
	body := wrapperCallBody(call, results)
	l.mod.Funcs = append(l.mod.Funcs, &ir.Func{
		Name:    wrapper,
		Params:  params,
		Results: results,
		Body:    body,
	})
	valSig := types.NewSignatureType(nil, nil, nil, msig.Params(), msig.Results(), msig.Variadic())
	_, err := l.ensureFuncType(valSig, closName)
	return err
}

// wrapperCallBody returns a body that calls then returns, materializing
// multi-value results into temps (IR Return cannot nest a multi-result call).
func wrapperCallBody(call ir.Expr, results []ir.Type) ir.Region {
	switch len(results) {
	case 0:
		return &ir.Seq{Stmts: []ir.Stmt{&ir.ExprStmt{X: call}, &ir.Return{}}}
	case 1:
		return &ir.Seq{Stmts: []ir.Stmt{&ir.Return{Results: []ir.Expr{call}}}}
	default:
		temps := make([]*ir.Temp, len(results))
		lhs := make([]ir.Dest, len(results))
		rets := make([]ir.Expr, len(results))
		for i, ty := range results {
			t := &ir.Temp{Name: "%" + strconv.Itoa(i), Typ: ty}
			temps[i] = t
			lhs[i] = ir.Dest{Temp: t, Name: t.Name}
			rets[i] = &ir.Name{Raw: t.Name, Temp: t}
		}
		return &ir.Seq{Stmts: []ir.Stmt{
			&ir.Assign{Lhs: lhs, Rhs: call},
			&ir.Return{Results: rets},
		}}
	}
}

// methodExpr lowers T.M (method expression) as a func value.
// Interface MethodExprs (I.m, error.Error, T.String with iface bound) dispatch
// via OpIfaceCall; concrete ones call the implementation function.
//
// When the expression receiver differs from the method's declared receiver —
// e.g. (*I).val for value method (I).val — the wrapper must accept *I and
// deref (method.go). topLevelFuncValue alone always uses the declared recv.
func (fl *funcLower) methodExpr(sel *types.Selection) (ir.Expr, []ir.Stmt, error) {
	fn := sel.Obj().(*types.Func)
	recvTy := sel.Recv()
	if fl.pkg != nil && len(fl.pkg.subst) > 0 {
		recvTy = fl.pkg.subst.Apply(recvTy)
	}
	if isIface(recvTy) {
		return fl.ifaceMethodExpr(fn, recvTy)
	}
	if m := concreteMethod(recvTy, fn); m != nil {
		fn = m
	}
	declRecv := fn.Type().(*types.Signature).Recv().Type()
	if fl.pkg != nil && len(fl.pkg.subst) > 0 {
		declRecv = fl.pkg.subst.Apply(declRecv)
	}
	if fl.pkg != nil && fl.pkg.mono != nil {
		origin := fn.Origin()
		if origin == nil {
			origin = fn
		}
		if methodNeedsMono(origin) {
			recv := declRecv
			if n := namedTypeOf(recvTy); n != nil && n.TypeArgs().Len() > 0 && types.Identical(recvTy, declRecv) {
				recv = recvTy
			}
			inst, err := fl.pkg.mono.EnsureMethod(origin, recv)
			if err != nil {
				return nil, nil, err
			}
			// Only use the mono func value when the MethodExpr receiver
			// matches the declared recv. (*U).M must still adapt *U→U
			// (typeparam/mdempsky/14).
			if inst != nil && types.Identical(recvTy, declRecv) && len(sel.Index()) <= 1 {
				return fl.monoInstFuncValue(inst)
			}
			if inst != nil && inst.Sig != nil && inst.Sig.Recv() != nil {
				declRecv = inst.Sig.Recv().Type()
				fn = types.NewFunc(fn.Pos(), fn.Pkg(), fn.Name(), inst.Sig)
			}
		}
	}
	idx := sel.Index()
	// After mono, type-param MethodExpr Index may omit embedding (T.M where T
	// was iface-constrained / became struct{Mer} or struct{MyMer}). Rebuild
	// from the concrete expr recv so the wrapper walks the embed path
	// (typeparam/mdempsky/13).
	if !isIface(recvTy) && len(idx) <= 1 {
		if _, index, _ := types.LookupFieldOrMethod(recvTy, true, fn.Pkg(), fn.Name()); len(index) > 1 {
			idx = index
		}
	}
	// Identical recv and no embedding path → call the method directly as a
	// func value. Promoted methods (struct{T}.m / (*Outer).M) still need a
	// wrapper that walks Selection.Index even when types look related.
	if types.Identical(recvTy, declRecv) && len(idx) <= 1 {
		return fl.topLevelFuncValue(fn)
	}
	// (*T).M with value method M, T.M with pointer method M, or embed path.
	return fl.methodExprAdapted(fn, recvTy, declRecv, idx)
}

// methodExprAdapted builds a MethodExpr closure whose first parameter is
// exprRecv (Selection.Recv), adapting to the method's declared receiver.
// embedIdx is Selection.Index(); entries before the last are embedding fields
// to walk from the expression receiver to the method's holder (method7).
func (fl *funcLower) methodExprAdapted(fn *types.Func, exprRecv, declRecv types.Type, embedIdx []int) (ir.Expr, []ir.Stmt, error) {
	msig := fn.Type().(*types.Signature)
	// MethodExpr type: (exprRecv, params...) results — mirrors go/types Selection.Type().
	exprSig := types.NewSignatureType(nil, nil, nil,
		tupleWithRecv(exprRecv, msig.Params()),
		msig.Results(), msig.Variadic())
	fl.pkg.ensureClosBase()
	wrapper := methodIRName(fn) + "$mexpr." + sanitizeTypeName(desc.TypeKey(exprRecv))
	if fl.mod.LookupFunc(wrapper) == nil {
		if err := fl.pkg.emitMethodExprAdaptedWrapper(wrapper, fn, exprRecv, declRecv, embedIdx); err != nil {
			return nil, nil, err
		}
	}
	funcTy, err := fl.pkg.ensureFuncType(exprSig, closBaseName)
	if err != nil {
		return nil, nil, err
	}
	return &ir.Instr{
		Op:   ir.OpStructNew,
		Type: &ir.Ref{Named: closBaseName},
		Args: []ir.Expr{
			&ir.Instr{Op: ir.OpRefFunc, Func: wrapper, Type: &ir.Ref{Named: funcTy}},
		},
	}, nil, nil
}

func tupleWithRecv(recv types.Type, params *types.Tuple) *types.Tuple {
	vars := make([]*types.Var, 0, 1+params.Len())
	vars = append(vars, types.NewVar(token.NoPos, nil, "recv", recv))
	for i := 0; i < params.Len(); i++ {
		vars = append(vars, params.At(i))
	}
	return types.NewTuple(vars...)
}

func (l *pkgLower) emitMethodExprAdaptedWrapper(wrapper string, fn *types.Func, exprRecv, declRecv types.Type, embedIdx []int) error {
	msig := fn.Type().(*types.Signature)
	l.ensureClosBase()
	closParam := &ir.Var{Name: "clos", Typ: &ir.Ref{Named: closBaseName}}
	params := []*ir.Var{closParam}
	exprIR, err := l.mapType(exprRecv)
	if err != nil {
		return err
	}
	declIR, err := l.mapType(declRecv)
	if err != nil {
		return err
	}
	recvV := &ir.Var{Name: "recv", Typ: exprIR}
	params = append(params, recvV)
	recvExpr := ir.Expr(&ir.Name{Raw: recvV.Name, Var: recvV})
	var adaptStmts []ir.Stmt
	// Walk embedding fields (Index[:len-1]) from the MethodExpr's first
	// parameter down to the method holder (struct{T}.m2 / (*Outer).M).
	curTy := exprRecv
	var lastOwner, lastField string
	var lastParent ir.Expr
	if len(embedIdx) > 1 {
		ty := exprRecv
		cur := recvExpr
		if p, ok := types.Unalias(ty).(*types.Pointer); ok {
			// *NamedStruct is already the object ref; strip pointer for field walk.
			ty = p.Elem()
		}
		for step, fi := range embedIdx[:len(embedIdx)-1] {
			st := structOf(ty)
			if st == nil || fi < 0 || fi >= st.NumFields() {
				return fmt.Errorf("method expression embedding index %d out of range for %s", fi, ty)
			}
			fld := st.Field(fi)
			stName := ""
			if irt, err := l.mapType(ty); err == nil {
				stName = refTypeName(irt)
			}
			if stName == "" {
				return fmt.Errorf("no IR type for %s in method expression", ty)
			}
			fldIR, err := l.mapType(fld.Type())
			if err != nil {
				return err
			}
			// Use step, not fi: deep embeds can repeat field index 0 (W→X→E).
			t := &ir.Temp{Name: "%mexpr.emb" + strconv.Itoa(step), Typ: fldIR}
			var rhs ir.Expr
			if irStructHasField(l.mod, stName, fld.Name()) {
				lastParent = cur
				lastOwner = stName
				lastField = fld.Name()
				rhs = &ir.Instr{
					Op:    ir.OpStructGet,
					Type:  &ir.Ref{Named: stName},
					Field: fld.Name(),
					Args:  []ir.Expr{cur},
				}
			} else {
				// Zero-sized embeds are omitted from IR (structFields); synthesize
				// a zero of the embed type (mdempsky/15 X[int].E / W.EGood).
				lastOwner, lastField, lastParent = "", "", nil
				z, zerr := l.mexprEmbedZero(fldIR)
				if zerr != nil {
					return zerr
				}
				rhs = z
			}
			adaptStmts = append(adaptStmts, &ir.Assign{
				Lhs: []ir.Dest{{Temp: t, Name: t.Name}},
				Rhs: rhs,
			})
			cur = &ir.Name{Raw: t.Name, Temp: t}
			curTy = fld.Type()
			ty = fld.Type()
			if p, ok := types.Unalias(ty).(*types.Pointer); ok {
				lastOwner, lastField, lastParent = "", "", nil
				ty = p.Elem()
			}
		}
		recvExpr = cur
	}
	// Adapt landed embed / exprRecv → declRecv (pointer MethodExpr of value
	// method → deref; value MethodExpr of pointer method → addr/cast).
	needPtr := isPointer(declRecv)
	havePtr := isPointer(curTy)
	switch {
	case !needPtr && havePtr:
		if isObjectPointer(curTy) {
			recvExpr = &ir.Instr{Op: ir.OpRefCast, Type: declIR, Args: []ir.Expr{recvExpr}}
		} else {
			t := &ir.Temp{Name: "%mexpr.deref", Typ: declIR}
			adaptStmts = append(adaptStmts, &ir.Assign{
				Lhs: []ir.Dest{{Temp: t, Name: t.Name}},
				Rhs: &ir.Instr{Op: ir.OpDeref, Type: declIR, Args: []ir.Expr{recvExpr}},
			})
			recvExpr = &ir.Name{Raw: t.Name, Temp: t}
		}
	case needPtr && !havePtr:
		// Pointer method on value embed. Scalars need OpAddr of the field
		// slot (abi/method_wrapper (*T).M on embedded S int); object embeds
		// share the struct ref.
		if isObjectPointer(types.NewPointer(curTy)) {
			recvExpr = &ir.Instr{Op: ir.OpRefCast, Type: declIR, Args: []ir.Expr{recvExpr}}
		} else if lastParent != nil && lastField != "" {
			recvExpr = &ir.Instr{
				Op:    ir.OpAddr,
				Args:  []ir.Expr{lastParent},
				Field: lastField,
				Str:   lastOwner,
				Type:  declIR,
			}
		} else {
			// No field slot (plain T.M value→pointer): synthesize addr of a temp.
			t := &ir.Temp{Name: "%mexpr.addr", Typ: exprIR}
			adaptStmts = append(adaptStmts, &ir.Assign{
				Lhs: []ir.Dest{{Temp: t, Name: t.Name}},
				Rhs: recvExpr,
			})
			recvExpr = &ir.Instr{Op: ir.OpRefCast, Type: declIR, Args: []ir.Expr{&ir.Name{Raw: t.Name, Temp: t}}}
		}
	default:
		if !types.Identical(curTy, declRecv) {
			// Scalar embed → scalar recv (struct{T}.m2 where T is int): field
			// get already yielded declIR shape; cast refs when needed.
			if _, ok := declIR.(*ir.Ref); ok {
				recvExpr = &ir.Instr{Op: ir.OpRefCast, Type: declIR, Args: []ir.Expr{recvExpr}}
			}
		} else if _, ok := declIR.(*ir.Ref); ok {
			recvExpr = &ir.Instr{Op: ir.OpRefCast, Type: declIR, Args: []ir.Expr{recvExpr}}
		}
	}
	callArgs := []ir.Expr{recvExpr}
	for i := 0; i < msig.Params().Len(); i++ {
		p := msig.Params().At(i)
		ty, err := l.mapType(p.Type())
		if err != nil {
			return err
		}
		name := p.Name()
		if name == "" {
			name = "a" + strconv.Itoa(i)
		}
		name = uniqueParamName(params, name)
		v := &ir.Var{Name: name, Typ: ty}
		params = append(params, v)
		callArgs = append(callArgs, &ir.Name{Raw: v.Name, Var: v})
	}
	var results []ir.Type
	for i := 0; i < msig.Results().Len(); i++ {
		ty, err := l.mapType(msig.Results().At(i).Type())
		if err != nil {
			return err
		}
		results = append(results, ty)
	}
	var call ir.Expr
	if isIface(declRecv) {
		// Embedded interface method: dispatch via itab, not a missing
		// main.Mer.M concrete function (typeparam/mdempsky/13).
		var res ir.Type
		if len(results) > 0 {
			res = results[0]
		}
		call = makeIfaceCall(fn, declRecv, callArgs, res)
	} else {
		call = &ir.Instr{Op: ir.OpCall, Func: methodIRName(fn), Args: callArgs}
	}
	body := wrapperCallBody(call, results)
	if len(adaptStmts) > 0 {
		seq, ok := body.(*ir.Seq)
		if !ok {
			seq = &ir.Seq{Stmts: []ir.Stmt{body}}
		}
		body = &ir.Seq{Stmts: append(adaptStmts, seq.Stmts...)}
	}
	l.mod.Funcs = append(l.mod.Funcs, &ir.Func{
		Name:    wrapper,
		Params:  params,
		Results: results,
		Body:    body,
	})
	return nil
}

func irStructHasField(mod *ir.Module, stName, field string) bool {
	if mod == nil || stName == "" || field == "" {
		return false
	}
	td := mod.LookupType(stName)
	if td == nil || td.Kind != ir.TypeStruct {
		return false
	}
	for _, f := range td.Fields {
		if f.Name == field {
			return true
		}
	}
	return false
}

// mexprEmbedZero builds a zero of an embed type omitted from the outer IR
// struct (zero-sized fields). Empty structs are struct.new with no args.
func (l *pkgLower) mexprEmbedZero(fldIR ir.Type) (ir.Expr, error) {
	r, ok := fldIR.(*ir.Ref)
	if !ok || r.Named == "" {
		return nil, fmt.Errorf("method expression: cannot synthesize zero for %s", fldIR)
	}
	td := l.mod.LookupType(r.Named)
	if td == nil || td.Kind != ir.TypeStruct {
		return &ir.Instr{Op: ir.OpRefNull, Type: fldIR}, nil
	}
	if len(td.Fields) == 0 {
		return &ir.Instr{Op: ir.OpStructNew, Type: fldIR, Args: nil}, nil
	}
	// Non-empty but somehow missing from parent: prefer struct.new_default.
	return &ir.Instr{Op: ir.OpStructNewDefault, Type: fldIR}, nil
}

// ifaceMethodExpr builds a closure for I.M whose wrapper uses OpIfaceCall.
func (fl *funcLower) ifaceMethodExpr(fn *types.Func, ifaceType types.Type) (ir.Expr, []ir.Stmt, error) {
	sig := fn.Type().(*types.Signature)
	fl.pkg.ensureClosBase()
	wrapper := "iface." + sanitizeTypeName(desc.TypeKey(ifaceType)+"."+fn.Name()) + "$clos"
	if fl.mod.LookupFunc(wrapper) == nil {
		if err := fl.pkg.emitIfaceMethodClosWrapper(wrapper, fn, ifaceType); err != nil {
			return nil, nil, err
		}
	}
	funcTy, err := fl.pkg.ensureFuncType(sig, closBaseName)
	if err != nil {
		return nil, nil, err
	}
	return &ir.Instr{
		Op:   ir.OpStructNew,
		Type: &ir.Ref{Named: closBaseName},
		Args: []ir.Expr{
			&ir.Instr{Op: ir.OpRefFunc, Func: wrapper, Type: &ir.Ref{Named: funcTy}},
		},
	}, nil, nil
}

// emitIfaceMethodClosWrapper emits (clos, recv iface, args...) → OpIfaceCall.
func (l *pkgLower) emitIfaceMethodClosWrapper(wrapper string, fn *types.Func, ifaceType types.Type) error {
	sig := fn.Type().(*types.Signature)
	l.ensureClosBase()
	closParam := &ir.Var{Name: "clos", Typ: &ir.Ref{Named: closBaseName}}
	params := []*ir.Var{closParam}
	var args []ir.Expr
	recv := &ir.Var{Name: "recv", Typ: typeIface}
	params = append(params, recv)
	args = append(args, &ir.Name{Raw: recv.Name, Var: recv})
	for i := 0; i < sig.Params().Len(); i++ {
		p := sig.Params().At(i)
		ty, err := l.mapType(p.Type())
		if err != nil {
			return err
		}
		name := p.Name()
		if name == "" {
			name = "a" + strconv.Itoa(i)
		}
		name = uniqueParamName(params, name)
		v := &ir.Var{Name: name, Typ: ty}
		params = append(params, v)
		args = append(args, &ir.Name{Raw: v.Name, Var: v})
	}
	var results []ir.Type
	for i := 0; i < sig.Results().Len(); i++ {
		ty, err := l.mapType(sig.Results().At(i).Type())
		if err != nil {
			return err
		}
		results = append(results, ty)
	}
	var res ir.Type
	if len(results) > 0 {
		res = results[0]
	}
	call := makeIfaceCall(fn, ifaceType, args, res)
	body := wrapperCallBody(call, results)
	l.mod.Funcs = append(l.mod.Funcs, &ir.Func{
		Name:    wrapper,
		Params:  params,
		Results: results,
		Body:    body,
	})
	_, err := l.ensureFuncType(sig, closBaseName)
	return err
}

// callFuncValue emits call_ref through a func value.
func (fl *funcLower) callFuncValue(e *ast.CallExpr, sig *types.Signature) (ir.Expr, []ir.Stmt, error) {
	fl.pkg.ensureClosBase()
	clos, stmts, err := fl.expr(e.Fun, &ir.Ref{Null: true, Named: closBaseName})
	if err != nil {
		return nil, nil, err
	}
	closT := fl.newTemp(&ir.Ref{Null: true, Named: closBaseName})
	stmts = append(stmts, fl.assignTemp(closT, clos))
	// Nil check → panic (runtime.panicNil boxes the message with a real itab).
	stmts = append(stmts, &ir.If{
		Cond: &ir.Instr{Op: ir.OpRefIsNull, Args: []ir.Expr{fl.useTemp(closT)}},
		Then: &ir.Seq{Stmts: []ir.Stmt{
			&ir.ExprStmt{X: &ir.Instr{Op: ir.OpCall, Func: "runtime.panicNil"}},
			&ir.Unreachable{},
		}},
	})
	funcTy, err := fl.pkg.ensureFuncType(sig, closBaseName)
	if err != nil {
		return nil, nil, err
	}
	fnField := &ir.Instr{
		Op:    ir.OpStructGet,
		Type:  &ir.Ref{Named: closBaseName},
		Field: "fn",
		Args:  []ir.Expr{&ir.Instr{Op: ir.OpRefAsNonNull, Args: []ir.Expr{fl.useTemp(closT)}}},
	}
	fnT := fl.newTemp(&ir.Ref{Null: true, Heap: ir.HeapFunc})
	stmts = append(stmts, fl.assignTemp(fnT, fnField))
	castFn := &ir.Instr{Op: ir.OpRefCast, Type: &ir.Ref{Named: funcTy}, Args: []ir.Expr{fl.useTemp(fnT)}}
	callArgs := []ir.Expr{
		&ir.Instr{Op: ir.OpRefAsNonNull, Args: []ir.Expr{fl.useTemp(closT)}},
	}
	argExprs, astmts, err := fl.lowerArgsWithSig(e, sig)
	if err != nil {
		return nil, nil, err
	}
	stmts = append(stmts, astmts...)
	callArgs = append(callArgs, argExprs...)
	callArgs = append(callArgs, castFn)
	return &ir.Instr{Op: ir.OpCallRef, Type: &ir.Ref{Named: funcTy}, Args: callArgs}, stmts, nil
}

// varNeedsCell reports whether obj must be boxed for capture-by-reference.
// Set on the package after analyzing assignment; default true when assigned.
func (l *pkgLower) varNeedsCell(obj types.Object) bool {
	if l.meta != nil && l.meta.cellVars != nil {
		if v, ok := l.meta.cellVars[obj]; ok {
			return v
		}
	}
	// Conservative: box when the object is addressable and may be mutated.
	// Params and vars that are assigned anywhere in the package scope of the
	// enclosing function are marked during lowerFunc.
	return true
}

func (fl *funcLower) markAssigned(obj types.Object) {
	if fl.pkg.meta == nil {
		fl.pkg.meta = metaOf(fl.mod)
	}
	if fl.pkg.meta.cellVars == nil {
		fl.pkg.meta.cellVars = map[types.Object]bool{}
	}
	fl.pkg.meta.cellVars[obj] = true
	fl.noteAssignObj(obj)
}

// markRangeIterVar records a for/range key or value for Go 1.22 per-iteration
// capture-by-value (see planCaptures).
func (fl *funcLower) markRangeIterVar(obj types.Object) {
	if obj == nil {
		return
	}
	if fl.rangeIterVars == nil {
		fl.rangeIterVars = map[types.Object]bool{}
	}
	fl.rangeIterVars[obj] = true
}

// preinstallClosureCells boxes this function's locals that are captured by-ref
// by any nested func lit or range-over-func yield body, before statement
// lowering. Assignments like `xe := export.Encoder(out)` then update the cell
// via writeVar. Without this, a capture discovered only while lowering a
// later closure/range leaves earlier stores on the plain local; a loop-end
// cell→plain sync then restores the stale cell (issue69507: `all = all[:k]`
// then `continue` before `for c := range Keys(bestM)`).
func (fl *funcLower) preinstallClosureCells(body *ast.BlockStmt) error {
	if body == nil {
		return nil
	}
	fl.premarkIterVarsForCapture(body)
	bodyDefs := defsOutsideFuncLits(body, fl.info)
	var first error
	box := func(obj types.Object) {
		// Only box locals of this function (params already in fl.vars, or
		// defs in this body outside nested FuncLits). Nested-lit locals are
		// handled when emitClosBody preinstalls on the child.
		if obj == nil || (fl.vars[obj] == nil && !bodyDefs[obj]) {
			return
		}
		if err := fl.ensureCaptureCellEarly(obj); err != nil && first == nil {
			first = err
		}
	}
	ast.Inspect(body, func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.FuncLit:
			if n.Body == nil {
				return true
			}
			for _, obj := range freeVarsLoose(n.Body, fl.info) {
				box(obj)
			}
		case *ast.RangeStmt:
			// Range-over-func bodies compile to yield closures, which are not
			// ast.FuncLits, so the walk above never sees their captures.
			if n.Body == nil || !fl.rangeOverFunc(n) {
				return true
			}
			for _, obj := range freeVarsLoose(n.Body, fl.info) {
				box(obj)
			}
			if n.Tok != token.DEFINE {
				box(rangeIdentObj(fl.info, n.Key))
				box(rangeIdentObj(fl.info, n.Value))
			}
		}
		return true
	})
	return first
}

func (fl *funcLower) rangeOverFunc(s *ast.RangeStmt) bool {
	if fl == nil || s == nil || s.X == nil {
		return false
	}
	t := fl.typeOf(s.X)
	if t == nil {
		return false
	}
	sig, ok := t.Underlying().(*types.Signature)
	return ok && sig.Params().Len() == 1
}

func rangeIdentObj(info *types.Info, e ast.Expr) types.Object {
	if info == nil || e == nil {
		return nil
	}
	id, ok := e.(*ast.Ident)
	if !ok || id.Name == "_" {
		return nil
	}
	if obj := info.Defs[id]; obj != nil {
		return obj
	}
	return info.Uses[id]
}

// preinstallAddrTakenCells boxes locals whose address is taken (&x) or that
// are used as the value receiver of a pointer-method call (x.M with *T recv)
// before statement lowering. That way writeVar updates the cell from the first
// assignment, and addrOf never needs a site-local plain→cell sync inside a
// loop (which would wipe *h appends — chan/sieve2 / container/heap).
func (fl *funcLower) preinstallAddrTakenCells(body *ast.BlockStmt) error {
	if body == nil {
		return nil
	}
	var first error
	box := func(obj types.Object) {
		if obj == nil {
			return
		}
		fl.markAssigned(obj)
		if err := fl.ensureCellEarly(obj, true); err != nil && first == nil {
			first = err
		}
	}
	ast.Inspect(body, func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.FuncLit:
			// Nested lits run their own preinstallAddrTakenCells. Walking
			// into them here would box their params into this function's
			// vars map, then freeVars would capture those params as outer
			// cells — duplicate var vs the lit's real param (time_test
			// GetMono(&tt) / mono_test yes/no closures).
			return false
		case *ast.UnaryExpr:
			if n.Op != token.AND {
				return true
			}
			x := ast.Expr(n.X)
			for {
				if p, ok := x.(*ast.ParenExpr); ok {
					x = p.X
					continue
				}
				break
			}
			if id, ok := x.(*ast.Ident); ok {
				obj := fl.info.Uses[id]
				if obj == nil {
					obj = fl.info.Defs[id]
				}
				box(obj)
			}
		case *ast.CallExpr:
			sel, ok := n.Fun.(*ast.SelectorExpr)
			if !ok {
				return true
			}
			s := fl.info.Selections[sel]
			if s == nil || s.Kind() != types.MethodVal {
				return true
			}
			recv := s.Recv()
			if recv == nil || !isPointer(recv) {
				return true
			}
			xt := fl.typeOf(sel.X)
			if xt == nil || isPointer(xt) {
				return true
			}
			// Value used as pointer receiver: &sel.X is implied.
			x := ast.Expr(sel.X)
			for {
				if p, ok := x.(*ast.ParenExpr); ok {
					x = p.X
					continue
				}
				break
			}
			if id, ok := x.(*ast.Ident); ok {
				obj := fl.info.Uses[id]
				if obj == nil {
					obj = fl.info.Defs[id]
				}
				box(obj)
			}
		}
		return true
	})
	return first
}

// defsOutsideFuncLits collects objects defined in body, not entering FuncLit.
func defsOutsideFuncLits(body *ast.BlockStmt, info *types.Info) map[types.Object]bool {
	out := map[types.Object]bool{}
	var walk func(ast.Node)
	walk = func(n ast.Node) {
		if n == nil {
			return
		}
		if _, ok := n.(*ast.FuncLit); ok {
			return
		}
		switch n := n.(type) {
		case *ast.AssignStmt:
			if n.Tok == token.DEFINE {
				for _, lhs := range n.Lhs {
					if id, ok := lhs.(*ast.Ident); ok {
						if obj := info.Defs[id]; obj != nil {
							out[obj] = true
						}
					}
				}
			}
		case *ast.ValueSpec:
			for _, name := range n.Names {
				if obj := info.Defs[name]; obj != nil {
					out[obj] = true
				}
			}
		case *ast.RangeStmt:
			if n.Tok == token.DEFINE {
				if id, ok := n.Key.(*ast.Ident); ok {
					if obj := info.Defs[id]; obj != nil {
						out[obj] = true
					}
				}
				if id, ok := n.Value.(*ast.Ident); ok {
					if obj := info.Defs[id]; obj != nil {
						out[obj] = true
					}
				}
			}
		case *ast.CaseClause:
			// Type-switch binds live in Implicits, not Defs. Without this,
			// preinstall skips them and a capturing closure sees a zero cell
			// (go/types MapType: e becomes nil after later()).
			if obj := info.Implicits[n]; obj != nil {
				out[obj] = true
			}
		}
		for _, c := range childrenOf(n) {
			walk(c)
		}
	}
	for _, s := range body.List {
		walk(s)
	}
	return out
}

// childrenOf returns direct AST children; used to skip FuncLit interiors.
func childrenOf(n ast.Node) []ast.Node {
	var out []ast.Node
	ast.Inspect(n, func(c ast.Node) bool {
		if c == nil || c == n {
			return true
		}
		out = append(out, c)
		return false // only direct children
	})
	return out
}

// premarkIterVarsForCapture marks for/range DEFINE iteration vars (and
// unassigned body locals) so preinstallClosureCells does not cell-box them.
func (fl *funcLower) premarkIterVarsForCapture(body *ast.BlockStmt) {
	ast.Inspect(body, func(n ast.Node) bool {
		switch s := n.(type) {
		case *ast.RangeStmt:
			if s.Tok == token.DEFINE {
				if id, ok := s.Key.(*ast.Ident); ok {
					if obj := fl.info.Defs[id]; obj != nil {
						fl.markRangeIterVar(obj)
					}
				}
				if id, ok := s.Value.(*ast.Ident); ok {
					if obj := fl.info.Defs[id]; obj != nil {
						fl.markRangeIterVar(obj)
					}
				}
			}
			fl.markForBodyIterVars(s.Body)
		case *ast.ForStmt:
			fl.markForBodyIterVars(s.Body)
		}
		return true
	})
}

// freeVarsLoose lists variables used in body but not declared there, excluding
// package-level names. Unlike freeVars, it does not require the outer fl.vars
// map — used before body locals are defineLocal'd.
func freeVarsLoose(body *ast.BlockStmt, info *types.Info) []types.Object {
	declared := map[types.Object]bool{}
	ast.Inspect(body, func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.AssignStmt:
			if n.Tok == token.DEFINE {
				for _, lhs := range n.Lhs {
					if id, ok := lhs.(*ast.Ident); ok {
						if obj := info.Defs[id]; obj != nil {
							declared[obj] = true
						}
					}
				}
			}
		case *ast.ValueSpec:
			for _, name := range n.Names {
				if obj := info.Defs[name]; obj != nil {
					declared[obj] = true
				}
			}
		case *ast.RangeStmt:
			if n.Tok == token.DEFINE {
				if id, ok := n.Key.(*ast.Ident); ok {
					if obj := info.Defs[id]; obj != nil {
						declared[obj] = true
					}
				}
				if id, ok := n.Value.(*ast.Ident); ok {
					if obj := info.Defs[id]; obj != nil {
						declared[obj] = true
					}
				}
			}
		}
		return true
	})
	seen := map[types.Object]bool{}
	var out []types.Object
	ast.Inspect(body, func(n ast.Node) bool {
		id, ok := n.(*ast.Ident)
		if !ok {
			return true
		}
		obj := info.Uses[id]
		if obj == nil || declared[obj] || seen[obj] {
			return true
		}
		v, ok := obj.(*types.Var)
		if !ok {
			return true
		}
		if v.Pkg() != nil && v.Parent() == v.Pkg().Scope() {
			return true
		}
		seen[obj] = true
		out = append(out, obj)
		return true
	})
	return out
}

// paramVarByName returns a function parameter IR var with the given name.
func (fl *funcLower) paramVarByName(name string) *ir.Var {
	if name == "" || name == "_" {
		return nil
	}
	for _, p := range fl.params {
		if p != nil && p.Name == name {
			return p
		}
	}
	return nil
}

func (fl *funcLower) ensureCaptureCellEarly(obj types.Object) error {
	return fl.ensureCellEarly(obj, false)
}

func (fl *funcLower) ensureCellEarly(obj types.Object, addrTaken bool) error {
	if obj == nil {
		return nil
	}
	if !addrTaken && fl.rangeIterVars[obj] {
		return nil
	}
	if !fl.pkg.varNeedsCell(obj) {
		return nil
	}
	v, ok := obj.(*types.Var)
	if !ok {
		return nil
	}
	if v.Pkg() != nil && v.Parent() == v.Pkg().Scope() {
		return nil
	}
	if fl.vars[obj] == nil {
		// Address-taken / captured params are already in fl.params under a
		// possibly different types.Object key (origSig vs Uses). Reuse that
		// IR var — do not allocate a second local named tt (duplicate VarDef
		// vs param: time_test GetMono(&tt) / main.clos).
		if p := fl.paramVarByName(obj.Name()); p != nil {
			fl.vars[obj] = p
		} else {
			objTy := obj.Type()
			if len(fl.pkg.subst) > 0 {
				objTy = fl.pkg.subst.Apply(objTy)
			}
			ty, err := fl.mapType(objTy)
			if err != nil {
				return err
			}
			name := obj.Name()
			base := name
			for i := 0; fl.nameTaken(name); i++ {
				name = base + strconv.Itoa(i+1)
			}
			irv := &ir.Var{Name: name, Typ: ty}
			fl.vars[obj] = irv
			fl.extraLocals = append(fl.extraLocals, irv)
		}
	}
	elem := fl.vars[obj].Typ
	cell, err := fl.pkg.ensureCellType(elem)
	if err != nil {
		return err
	}
	return fl.ensureLocalCell(obj, cell, elem)
}

// markForBodyIterVars marks for-loop body declarations that closures should
// capture by value. Each iteration has a distinct binding; a shared cell would
// make every closure see the last iteration's value (escape.go for_escapes3:
// p := new(int) inside the loop). Skip variables that are assigned after
// declaration — those need a cell so yield/closures share updates (slices
// TestValues: ev := 0; for v := range Values(s) { ev++ }).
func (fl *funcLower) markForBodyIterVars(body *ast.BlockStmt) {
	if body == nil {
		return
	}
	defs := map[types.Object]bool{}
	assigned := map[types.Object]bool{}
	addrTaken := map[types.Object]bool{}
	ast.Inspect(body, func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.FuncLit:
			// Still walk nested lits for assignment uses of outer defs.
			return true
		case *ast.UnaryExpr:
			if n.Op == token.AND {
				if id := identOf(n.X); id != nil {
					if obj := fl.info.Uses[id]; obj != nil {
						addrTaken[obj] = true
					} else if obj := fl.info.Defs[id]; obj != nil {
						addrTaken[obj] = true
					}
				}
			}
		case *ast.AssignStmt:
			for _, lhs := range n.Lhs {
				id, ok := lhs.(*ast.Ident)
				if !ok {
					continue
				}
				if n.Tok == token.DEFINE {
					if obj := fl.info.Defs[id]; obj != nil {
						defs[obj] = true
					}
				}
				if obj := fl.info.Uses[id]; obj != nil {
					assigned[obj] = true
				}
				// Defs on DEFINE also count as the initial assign only; later
				// Uses-as-LHS are tracked above. IncDec handled separately.
			}
		case *ast.IncDecStmt:
			if id, ok := n.X.(*ast.Ident); ok {
				if obj := fl.info.Uses[id]; obj != nil {
					assigned[obj] = true
				}
			}
		case *ast.ValueSpec:
			for _, name := range n.Names {
				if obj := fl.info.Defs[name]; obj != nil {
					defs[obj] = true
				}
			}
		case *ast.RangeStmt:
			if n.Tok == token.DEFINE {
				if id, ok := n.Key.(*ast.Ident); ok {
					if obj := fl.info.Defs[id]; obj != nil {
						defs[obj] = true
					}
				}
				if id, ok := n.Value.(*ast.Ident); ok {
					if obj := fl.info.Defs[id]; obj != nil {
						defs[obj] = true
					}
				}
			}
		}
		return true
	})
	for obj := range defs {
		if assigned[obj] || addrTaken[obj] {
			// Assignment or &x means the parent and the closure share updates.
			// A by-value capture would snapshot the loop local while &x writes
			// a cell (issue11256: atomic.StoreInt32(&done) inside the loop).
			continue
		}
		fl.markRangeIterVar(obj)
	}
}

// ensureRangeAssignCell boxes an assign-form range key/value before the loop
// body is lowered, so iteration writes go through the cell from the first
// assignLocalSync (not only after a nested closure calls ensureLocalCell).

// syncCellsToPlain copies each cell's value into its plain local. Used after
// evaluating expressions that may run closures which write through cells
// without updating the parent plain (nested capture writeVar).
func (fl *funcLower) syncCellsToPlain() []ir.Stmt {
	if fl.cells == nil {
		return nil
	}
	var out []ir.Stmt
	for _, obj := range fl.sortedCellObjs() {
		cv := fl.cells[obj]
		v := fl.vars[obj]
		if v == nil || v == cv {
			continue
		}
		cellTy, ok := cv.Typ.(*ir.Ref)
		if !ok {
			continue
		}
		get := &ir.Instr{
			Op:    ir.OpStructGet,
			Type:  &ir.Ref{Named: cellTy.Named},
			Field: "v",
			Args:  []ir.Expr{fl.useVar(cv)},
		}
		if obj != nil {
			if _, ok := obj.Type().Underlying().(*types.Interface); ok {
				if key := desc.TypeKey(obj.Type()); key != "" {
					get.Global = key
				}
			}
		}
		out = append(out, fl.assignVar(v, get))
	}
	return out
}

// syncPlainToCells copies dirty plain locals into their capture cells. Needed
// before reading through cells when the plain was written without
// assignLocalSync (e.g. i := 1 before assign-form `for i, x[i] = range` —
// cellInit at function start captured the zero value).
//
// Only sync when plainDirty: unconditional plain→cell would wipe cell updates
// from the previous range-body iteration (issue5373: `for a[f()] = range` where
// f closes over x and the body also calls f — sync at the next key eval must
// not restore a stale plain over the body's cell write). Same rule as
// buildClosure's capture sync.
func (fl *funcLower) syncPlainToCells() []ir.Stmt {
	if fl.cells == nil {
		return nil
	}
	var out []ir.Stmt
	for _, obj := range fl.sortedCellObjs() {
		cv := fl.cells[obj]
		v := fl.vars[obj]
		if v == nil || v == cv {
			continue
		}
		if !fl.plainDirty[obj] {
			continue
		}
		cellTy, ok := cv.Typ.(*ir.Ref)
		if !ok {
			continue
		}
		out = append(out, &ir.ExprStmt{X: &ir.Instr{
			Op:    ir.OpStructSet,
			Type:  &ir.Ref{Named: cellTy.Named},
			Field: "v",
			Args:  []ir.Expr{fl.useVar(cv), fl.useVar(v)},
		}})
		delete(fl.plainDirty, obj)
	}
	return out
}

// sortedCellObjs returns capture-cell keys in a stable order so cell↔plain
// syncs emit identical Wasm across compiles (json_roundtrip determinism).
func (fl *funcLower) sortedCellObjs() []types.Object {
	if fl == nil || len(fl.cells) == 0 {
		return nil
	}
	objs := make([]types.Object, 0, len(fl.cells))
	for obj := range fl.cells {
		objs = append(objs, obj)
	}
	sort.Slice(objs, func(i, j int) bool {
		ki, kj := cellObjSortKey(fl, objs[i]), cellObjSortKey(fl, objs[j])
		if ki != kj {
			return ki < kj
		}
		return objSortLess(objs[i], objs[j])
	})
	return objs
}

func cellObjSortKey(fl *funcLower, obj types.Object) string {
	if fl != nil {
		if cv := fl.cells[obj]; cv != nil && cv.Name != "" {
			return cv.Name
		}
		if v := fl.vars[obj]; v != nil && v.Name != "" {
			return v.Name
		}
	}
	if obj != nil {
		return obj.Name()
	}
	return ""
}

func objSortLess(a, b types.Object) bool {
	if a == nil || b == nil {
		return a == nil && b != nil
	}
	if a.Name() != b.Name() {
		return a.Name() < b.Name()
	}
	return a.Pos() < b.Pos()
}

func (fl *funcLower) ensureRangeAssignCell(obj types.Object) {
	if obj == nil || fl.vars[obj] == nil {
		return
	}
	ty, err := fl.mapType(obj.Type())
	if err != nil {
		return
	}
	cell, err := fl.pkg.ensureCellType(ty)
	if err != nil {
		return
	}
	_ = fl.ensureLocalCell(obj, cell, ty)
}

// markPlainDirty records that obj was written via the plain local (not a cell).
func (fl *funcLower) markPlainDirty(obj types.Object) {
	if obj == nil {
		return
	}
	if fl.plainDirty == nil {
		fl.plainDirty = map[types.Object]bool{}
	}
	fl.plainDirty[obj] = true
}

// boxedCell reports whether reads/writes of obj should go through its capture
// cell. 3-clause cond/post skip the cell only when a distinct plain local holds
// the loop counter; captured vars store the cell itself in vars[obj].
func (fl *funcLower) boxedCell(obj types.Object) (*ir.Var, bool) {
	if fl.cells == nil || obj == nil {
		return nil, false
	}
	cv, ok := fl.cells[obj]
	if !ok || cv == nil {
		return nil, false
	}
	if fl.loopCtrlPlain[obj] {
		if v := fl.vars[obj]; v != nil && v != cv {
			return nil, false
		}
	}
	return cv, true
}

// readVar returns the IR expr for reading a local, going through a cell if boxed.
func (fl *funcLower) readVar(obj types.Object) (ir.Expr, error) {
	if cv, ok := fl.boxedCell(obj); ok {
		cellTy := cv.Typ.(*ir.Ref).Named
		get := &ir.Instr{
			Op:    ir.OpStructGet,
			Type:  &ir.Ref{Named: cellTy},
			Field: "v",
			Args:  []ir.Expr{fl.useVar(cv)},
		}
		// Stamp Go interface TypeKey so ReflectReachable can track
		// iface→any through closure capture cell loads (main.Box, …).
		if obj != nil {
			if _, ok := obj.Type().Underlying().(*types.Interface); ok {
				if key := desc.TypeKey(obj.Type()); key != "" {
					get.Global = key
				}
			}
		}
		return get, nil
	}
	v, ok := fl.vars[obj]
	if !ok {
		return nil, fmt.Errorf("no var for %s", obj.Name())
	}
	return fl.useVar(v), nil
}

func (fl *funcLower) writeVar(obj types.Object, rhs ir.Expr) ([]ir.Stmt, error) {
	if cv, ok := fl.boxedCell(obj); ok {
		cellTy := cv.Typ.(*ir.Ref).Named
		delete(fl.plainDirty, obj)
		// Keep the plain local in sync so bare returns / useVar see the
		// same value as the cell (bug293; avoids stale-local loops in sort).
		// Stage rhs into a temp first — the IR value is single-use; dual
		// emission of the same expr caused illegal casts (json / typeparam).
		v := fl.vars[obj]
		if v == nil || v == cv || v.Typ == nil {
			return []ir.Stmt{&ir.ExprStmt{X: &ir.Instr{
				Op:    ir.OpStructSet,
				Type:  &ir.Ref{Named: cellTy},
				Field: "v",
				Args:  []ir.Expr{fl.useVar(cv), rhs},
			}}}, nil
		}
		// Stage in a function-local var (not a region-scoped temp) so the
		// dual write stays valid across block/loop boundaries.
		stg := fl.newVar("", v.Typ)
		return []ir.Stmt{
			fl.assignVar(stg, rhs),
			&ir.ExprStmt{X: &ir.Instr{
				Op:    ir.OpStructSet,
				Type:  &ir.Ref{Named: cellTy},
				Field: "v",
				Args:  []ir.Expr{fl.useVar(cv), fl.useVar(stg)},
			}},
			fl.assignVar(v, fl.useVar(stg)),
		}, nil
	}
	v, ok := fl.vars[obj]
	if !ok {
		return nil, fmt.Errorf("no var for %s", obj.Name())
	}
	return []ir.Stmt{fl.assignVar(v, rhs)}, nil
}

// assignLocalSync writes rhs into a range/loop local, updating the capture cell
// when one exists (so assign-form `for i = range` closures see later iterations).
func (fl *funcLower) assignLocalSync(obj types.Object, v *ir.Var, rhs ir.Expr) []ir.Stmt {
	if _, ok := fl.boxedCell(obj); ok {
		if stmts, err := fl.writeVar(obj, rhs); err == nil {
			return stmts
		}
	}
	if obj != nil {
		fl.markPlainDirty(obj)
	}
	return []ir.Stmt{fl.assignVar(v, rhs)}
}
