package lower

import (
	"go/ast"
	"go/token"
	"go/types"

	"github.com/achille-roussel/wasmgc-go/internal/ir"
)

type framePosSnap struct {
	file  string
	line  int
	known bool
}

func (fl *funcLower) snapshotFramePos() framePosSnap {
	return framePosSnap{file: fl.frameFile, line: fl.frameLine, known: fl.framePosKnown}
}

func (fl *funcLower) restoreFramePos(s framePosSnap) {
	fl.frameFile = s.file
	fl.frameLine = s.line
	fl.framePosKnown = s.known
}

// invalidateFramePos marks the live file:line as unknown (control-flow join,
// loop header, or label). The next observing site must re-emit setFramePos.
func (fl *funcLower) invalidateFramePos() {
	fl.framePosKnown = false
	fl.frameFile = ""
	fl.frameLine = 0
}

// initCallerFramePos records the pushFrame file:line so the body can prefer
// setFrameLine and same-line dedup against the defer-return PC.
func (fl *funcLower) initCallerFramePos(file string, line int) {
	fl.callerFile = file
	fl.frameFile = file
	fl.frameLine = line
	fl.framePosKnown = line > 0
}

// emitSetFramePos returns a runtime.setFramePos / setFrameLine stmt for
// file:line, or nil when Caller tracing is off or the live line is already
// file:line on this straight-line path.
func (fl *funcLower) emitSetFramePos(file string, line int) ir.Stmt {
	if fl.pkg == nil || !fl.pkg.traceCaller || line <= 0 {
		return nil
	}
	if fl.framePosKnown && fl.frameFile == file && fl.frameLine == line {
		return nil
	}
	var stmt ir.Stmt
	// When the live frame file already matches, only the line needs updating.
	// setFrameLine is a 1-arg call (no string global.get) — much smaller.
	if fl.framePosKnown && fl.frameFile == file {
		stmt = &ir.ExprStmt{X: &ir.Instr{
			Op:   ir.OpCall,
			Func: "runtime.setFrameLine",
			Args: []ir.Expr{
				&ir.Const{Op: ir.OpI32Const, I64: int64(line)},
			},
		}}
	} else {
		stmt = &ir.ExprStmt{X: &ir.Instr{
			Op:   ir.OpCall,
			Func: "runtime.setFramePos",
			Args: []ir.Expr{
				&ir.Instr{Op: ir.OpStringLit, Str: file},
				&ir.Const{Op: ir.OpI32Const, I64: int64(line)},
			},
		}}
	}
	fl.frameFile = file
	fl.frameLine = line
	fl.framePosKnown = true
	return stmt
}

// setFramePosAt emits frame position for pos when Caller tracing is on.
// Used for indexing/slice //line sites. Updates straight-line tracking when
// the stmt is placed on the mainline; panic-only callers should not rely on
// tracking (they emit into cold then-branches).
func (fl *funcLower) setFramePosAt(pos token.Pos) ir.Stmt {
	if fl.pkg == nil || !fl.pkg.traceCaller || fl.fset == nil || !pos.IsValid() {
		return nil
	}
	p := fl.fset.Position(pos)
	if p.Line <= 0 {
		return nil
	}
	return fl.emitSetFramePos(p.Filename, p.Line)
}

// setFramePosAtCold builds a setFramePos/setFrameLine for a panic-only path
// without updating straight-line tracking (the cold branch does not run on
// the fallthrough path).
func (fl *funcLower) setFramePosAtCold(pos token.Pos) ir.Stmt {
	if fl.pkg == nil || !fl.pkg.traceCaller || fl.fset == nil || !pos.IsValid() {
		return nil
	}
	p := fl.fset.Position(pos)
	if p.Line <= 0 {
		return nil
	}
	// Prefer setFrameLine when we know the live file matches; otherwise full pos.
	if fl.framePosKnown && fl.frameFile == p.Filename {
		return &ir.ExprStmt{X: &ir.Instr{
			Op:   ir.OpCall,
			Func: "runtime.setFrameLine",
			Args: []ir.Expr{
				&ir.Const{Op: ir.OpI32Const, I64: int64(p.Line)},
			},
		}}
	}
	return &ir.ExprStmt{X: &ir.Instr{
		Op:   ir.OpCall,
		Func: "runtime.setFramePos",
		Args: []ir.Expr{
			&ir.Instr{Op: ir.OpStringLit, Str: p.Filename},
			&ir.Const{Op: ir.OpI32Const, I64: int64(p.Line)},
		},
	}}
}

// stmtFramePos returns the file:line this statement should attribute to, or
// line 0 when no frame update is wanted for this statement kind.
func (fl *funcLower) stmtFramePos(s ast.Stmt) (file string, line int) {
	if fl.fset == nil || s == nil {
		return "", 0
	}
	switch s.(type) {
	case *ast.DeferStmt, *ast.GoStmt, *ast.BranchStmt, *ast.EmptyStmt, *ast.DeclStmt:
		return "", 0
	}
	pos := fl.fset.Position(s.Pos())
	// Select panic sites are attributed to the case clause (bug347).
	if sel, ok := s.(*ast.SelectStmt); ok && sel.Body != nil {
		for _, stmt := range sel.Body.List {
			if cc, ok := stmt.(*ast.CommClause); ok && cc.Comm != nil {
				if p := fl.fset.Position(cc.Comm.Pos()); p.Line > 0 {
					pos = p
					break
				}
			}
		}
	}
	// Method/func calls: attribute to the selector/func name, not the
	// receiver (devirtualization_nil_panics: `v.\n\tA()` → line of A).
	if es, ok := s.(*ast.ExprStmt); ok {
		if call, ok := es.X.(*ast.CallExpr); ok {
			callPos := call.Pos()
			if sel, ok := call.Fun.(*ast.SelectorExpr); ok && sel.Sel != nil {
				callPos = sel.Sel.Pos()
			} else if call.Fun != nil {
				callPos = call.Fun.Pos()
			}
			if p := fl.fset.Position(callPos); p.Line > 0 {
				pos = p
			}
		}
	}
	if pos.Line <= 0 {
		return "", 0
	}
	return pos.Filename, pos.Line
}

// stmtNeedsFramePos reports whether s can observe or change the live frame
// line before a later statement (calls, traps, or control that must re-bind
// the line at its header). Pure local assigns / arithmetic / simple returns
// return false — nothing can read the line before the next observing stmt.
func (fl *funcLower) stmtNeedsFramePos(s ast.Stmt) bool {
	if s == nil {
		return false
	}
	switch s := s.(type) {
	case *ast.BranchStmt, *ast.EmptyStmt, *ast.DeferStmt, *ast.GoStmt:
		return false
	case *ast.DeclStmt:
		// Const/type decls are compile-time; var decls may init with calls/traps.
		return fl.stmtMayObserveFrame(s)
	case *ast.ForStmt:
		// Loop headers re-bind inside the loop each iteration; init/post
		// statements get their own setFramePos via fl.stmt. Skip the outer
		// prefix so we do not emit a dead setFramePos before the loop.
		return false
	case *ast.RangeStmt:
		// The range expression is evaluated *before* the loop header rebind.
		// A panic there (bug348: `range *x`) or a range-over-func iterator
		// call must see this statement's line, not the previous statement.
		if fl.rangeOverFunc(s) {
			return true
		}
		return s.X != nil && fl.exprMayObserveFrame(s.X)
	case *ast.IfStmt, *ast.SwitchStmt, *ast.TypeSwitchStmt, *ast.SelectStmt:
		// Headers may panic in conditions; bodies handle their own sites.
		return fl.stmtMayObserveFrame(s)
	}
	return fl.stmtMayObserveFrame(s)
}

func (fl *funcLower) stmtMayObserveFrame(s ast.Stmt) bool {
	if s == nil {
		return false
	}
	return fl.nodeMayObserveFrame(s)
}

func (fl *funcLower) exprMayObserveFrame(e ast.Expr) bool {
	if e == nil {
		return false
	}
	return fl.nodeMayObserveFrame(e)
}

func (fl *funcLower) nodeMayObserveFrame(n ast.Node) bool {
	found := false
	ast.Inspect(n, func(n ast.Node) bool {
		if found || n == nil {
			return false
		}
		// Nested function literals are separate frames; their bodies are
		// lowered elsewhere. Only the literal expression itself is visited.
		if _, ok := n.(*ast.FuncLit); ok {
			return false
		}
		switch n := n.(type) {
		case *ast.CallExpr:
			found = true
			return false
		case *ast.IndexExpr, *ast.IndexListExpr, *ast.SliceExpr, *ast.TypeAssertExpr:
			found = true
			return false
		case *ast.StarExpr:
			found = true
			return false
		case *ast.UnaryExpr:
			if n.Op == token.ARROW {
				found = true
				return false
			}
		case *ast.BinaryExpr:
			if fl.binaryMayPanic(n) {
				found = true
				return false
			}
		case *ast.SwitchStmt:
			// Tagged switch case compares are implicit == and can panic
			// on uncomparable interface dynamic types.
			if fl.switchMayPanicEq(n) {
				found = true
				return false
			}
		case *ast.AssignStmt:
			switch n.Tok {
			case token.QUO_ASSIGN, token.REM_ASSIGN, token.SHL_ASSIGN, token.SHR_ASSIGN:
				found = true
				return false
			}
		case *ast.SendStmt:
			found = true
			return false
		case *ast.SelectorExpr:
			// p.f / p.M on a pointer may nil-check; value-struct field get is safe.
			if fl.selectorMayNilCheck(n) {
				found = true
				return false
			}
		}
		return true
	})
	return found
}

func (fl *funcLower) binaryMayPanic(n *ast.BinaryExpr) bool {
	if n == nil {
		return false
	}
	switch n.Op {
	case token.QUO, token.REM, token.SHL, token.SHR:
		return true
	case token.EQL, token.NEQ:
		// Interface ==/!= panics when the dynamic type is uncomparable.
		// Structs/arrays containing interfaces inherit that panic.
		return fl.compareMayPanic(fl.typeOf(n.X)) || fl.compareMayPanic(fl.typeOf(n.Y))
	}
	return false
}

// compareMayPanic reports whether ==/!= on t can panic at runtime.
func (fl *funcLower) compareMayPanic(t types.Type) bool {
	if t == nil {
		return true // conservative
	}
	t = types.Unalias(t)
	switch u := t.Underlying().(type) {
	case *types.Interface:
		return true
	case *types.Struct:
		for i := 0; i < u.NumFields(); i++ {
			if fl.compareMayPanic(u.Field(i).Type()) {
				return true
			}
		}
	case *types.Array:
		return fl.compareMayPanic(u.Elem())
	}
	return false
}

// switchMayPanicEq reports whether a tagged switch can panic while comparing
// the tag to a case value (interface ==, or structs/arrays containing one).
func (fl *funcLower) switchMayPanicEq(s *ast.SwitchStmt) bool {
	if s == nil || s.Tag == nil {
		return false
	}
	if fl.compareMayPanic(fl.typeOf(s.Tag)) {
		return true
	}
	if s.Body == nil {
		return false
	}
	for _, stmt := range s.Body.List {
		cc, ok := stmt.(*ast.CaseClause)
		if !ok {
			continue
		}
		for _, e := range cc.List {
			if fl.compareMayPanic(fl.typeOf(e)) {
				return true
			}
		}
	}
	return false
}

func (fl *funcLower) selectorMayNilCheck(sel *ast.SelectorExpr) bool {
	if fl.info == nil || sel == nil {
		return true // conservative
	}
	// Promoted field/method through an embedded pointer: Selection.Indirect
	// is true whenever any step of the embedding chain dereferences a pointer.
	if seln := fl.info.Selections[sel]; seln != nil && seln.Indirect() {
		return true
	}
	// Method value / call receivers are handled via CallExpr. Field selection
	// on a pointer (or pointer-typed named) nil-checks.
	if obj := fl.info.Uses[sel.Sel]; obj != nil {
		if _, ok := obj.(*types.Func); ok {
			return true
		}
	}
	tx := fl.typeOf(sel.X)
	if tx == nil {
		return true
	}
	tx = types.Unalias(tx)
	if _, ok := tx.Underlying().(*types.Pointer); ok {
		return true
	}
	return false
}

// loopHeaderFramePos emits setFramePos for a for/range header so each
// iteration re-establishes the line after the body/post may have changed it.
func (fl *funcLower) loopHeaderFramePos(s ast.Stmt) ir.Stmt {
	if fl.pkg == nil || !fl.pkg.traceCaller || fl.fset == nil || s == nil {
		return nil
	}
	pos := s.Pos()
	switch s := s.(type) {
	case *ast.ForStmt:
		if s.Cond != nil {
			pos = s.Cond.Pos()
		}
	case *ast.RangeStmt:
		pos = s.Range
		if !pos.IsValid() {
			pos = s.Pos()
		}
	}
	p := fl.fset.Position(pos)
	if p.Line <= 0 {
		return nil
	}
	return fl.emitSetFramePos(p.Filename, p.Line)
}

// funcBodyNeedsCallerFrame reports whether the function body can observe its
// own frame (calls, traps, or recover). Pure leaves skip push/pop/setFrame*.
func (fl *funcLower) funcBodyNeedsCallerFrame(body *ast.BlockStmt) bool {
	if body == nil {
		return false
	}
	if fl.hasDefer || fl.needsRecoverPrologue {
		return true
	}
	found := false
	ast.Inspect(body, func(n ast.Node) bool {
		if found || n == nil {
			return false
		}
		if _, ok := n.(*ast.FuncLit); ok {
			// Nested literals get their own frames when traced.
			return false
		}
		switch n := n.(type) {
		case *ast.CallExpr:
			found = true
			return false
		case *ast.IndexExpr, *ast.IndexListExpr, *ast.SliceExpr, *ast.TypeAssertExpr:
			found = true
			return false
		case *ast.StarExpr:
			found = true
			return false
		case *ast.UnaryExpr:
			if n.Op == token.ARROW {
				found = true
				return false
			}
		case *ast.BinaryExpr:
			if fl.binaryMayPanic(n) {
				found = true
				return false
			}
		case *ast.SwitchStmt:
			if fl.switchMayPanicEq(n) {
				found = true
				return false
			}
		case *ast.AssignStmt:
			switch n.Tok {
			case token.QUO_ASSIGN, token.REM_ASSIGN, token.SHL_ASSIGN, token.SHR_ASSIGN:
				found = true
				return false
			}
		case *ast.RangeStmt:
			// Iterator call / panicking range expr inside a leaf body.
			if fl.rangeOverFunc(n) || (n.X != nil && fl.exprMayObserveFrame(n.X)) {
				found = true
				return false
			}
		case *ast.SendStmt:
			found = true
			return false
		case *ast.SelectorExpr:
			if fl.selectorMayNilCheck(n) {
				found = true
				return false
			}
		case *ast.GoStmt, *ast.DeferStmt:
			found = true
			return false
		}
		return true
	})
	return found
}
