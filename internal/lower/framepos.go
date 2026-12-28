package lower

import (
	"go/ast"
	"go/token"

	"github.com/achille-roussel/wasmgc-go/internal/ir"
)

// goPos converts a go/token position into ir.Pos via the FileSet.
// fset.Position honors //line directives, including //line :N (empty Filename).
func (fl *funcLower) goPos(pos token.Pos) ir.Pos {
	if fl == nil || fl.fset == nil || !pos.IsValid() {
		return ir.NoPos
	}
	p := fl.fset.Position(pos)
	return ir.Pos{File: p.Filename, Off: p.Offset, Line: p.Line, Col: p.Column}
}

// goFuncName returns the gc-style name of the function being lowered.
func (fl *funcLower) goFuncName() string {
	if fl.callerGoName != "" {
		return fl.callerGoName
	}
	if name := simplifyFuncName(fl.obj); name != "" {
		return name
	}
	return "main.main"
}

// funcPos returns ir.Pos for a named function's defer-return site.
func (fl *funcLower) funcPos(fd *ast.FuncDecl) ir.Pos {
	if fl == nil || fd == nil {
		return ir.NoPos
	}
	if fd.Body != nil && fd.Body.Rbrace.IsValid() {
		if p := fl.goPos(fd.Body.Rbrace); p.Line > 0 {
			return p
		}
	}
	return fl.goPos(fd.Pos())
}

// litFuncPos returns ir.Pos for a func literal's defer-return site.
func (fl *funcLower) litFuncPos(lit *ast.FuncLit) ir.Pos {
	if fl == nil || lit == nil {
		return ir.NoPos
	}
	if lit.Body != nil && lit.Body.Rbrace.IsValid() {
		if p := fl.goPos(lit.Body.Rbrace); p.Line > 0 {
			return p
		}
	}
	return fl.goPos(lit.Pos())
}

// stmtTopCall returns a call that is the whole statement / RHS / return, if any.
func stmtTopCall(s ast.Stmt) *ast.CallExpr {
	switch s := s.(type) {
	case *ast.ExprStmt:
		c, _ := s.X.(*ast.CallExpr)
		return c
	case *ast.AssignStmt:
		if len(s.Rhs) == 1 {
			c, _ := s.Rhs[0].(*ast.CallExpr)
			return c
		}
	case *ast.ReturnStmt:
		if len(s.Results) == 1 {
			c, _ := s.Results[0].(*ast.CallExpr)
			return c
		}
	case *ast.DeclStmt:
		gd, ok := s.Decl.(*ast.GenDecl)
		if !ok {
			return nil
		}
		for _, spec := range gd.Specs {
			vs, ok := spec.(*ast.ValueSpec)
			if !ok || len(vs.Values) != 1 {
				continue
			}
			if c, ok := vs.Values[0].(*ast.CallExpr); ok {
				return c
			}
		}
	case *ast.GoStmt:
		return s.Call
	case *ast.DeferStmt:
		return s.Call
	}
	return nil
}

// callAttrPos is the source position of a user-visible call: the selector
// or func name, not the receiver (v.\n\tA() → A).
func callAttrPos(e *ast.CallExpr) token.Pos {
	if e == nil {
		return token.NoPos
	}
	if sel, ok := e.Fun.(*ast.SelectorExpr); ok && sel.Sel != nil {
		return sel.Sel.Pos()
	}
	if e.Fun != nil {
		return e.Fun.Pos()
	}
	return e.Pos()
}

// stmtAttrPos is the token.Pos this statement should attribute calls/traps to.
func (fl *funcLower) stmtAttrPos(s ast.Stmt) token.Pos {
	if s == nil {
		return token.NoPos
	}
	if sel, ok := s.(*ast.SelectStmt); ok && sel.Body != nil {
		for _, stmt := range sel.Body.List {
			if cc, ok := stmt.(*ast.CommClause); ok && cc.Comm != nil {
				return cc.Comm.Pos()
			}
		}
	}
	if call := stmtTopCall(s); call != nil {
		return callAttrPos(call)
	}
	if as, ok := s.(*ast.AssignStmt); ok && len(as.Lhs) == 1 {
		if idx, ok := as.Lhs[0].(*ast.IndexExpr); ok && idx.Lbrack.IsValid() {
			return idx.Lbrack
		}
	}
	if rs, ok := s.(*ast.RangeStmt); ok {
		if rs.Range.IsValid() {
			return rs.Range
		}
	}
	return s.Pos()
}

// exprAttrPos is the token.Pos this expression should attribute calls/traps to.
func exprAttrPos(e ast.Expr) token.Pos {
	if e == nil {
		return token.NoPos
	}
	switch e := e.(type) {
	case *ast.CallExpr:
		return callAttrPos(e)
	case *ast.IndexExpr:
		if e.Lbrack.IsValid() {
			return e.Lbrack
		}
	case *ast.SliceExpr:
		if e.Lbrack.IsValid() {
			return e.Lbrack
		}
	case *ast.IndexListExpr:
		if e.Lbrack.IsValid() {
			return e.Lbrack
		}
	case *ast.StarExpr:
		if e.Star.IsValid() {
			return e.Star
		}
	case *ast.SelectorExpr:
		if e.Sel != nil {
			return e.Sel.Pos()
		}
	case *ast.BinaryExpr:
		if e.OpPos.IsValid() {
			return e.OpPos
		}
	case *ast.UnaryExpr:
		if e.OpPos.IsValid() {
			return e.OpPos
		}
	case *ast.TypeAssertExpr:
		return e.Pos()
	}
	return e.Pos()
}

func instrNeedsPos(in *ir.Instr) bool {
	switch in.Op {
	case ir.OpCall, ir.OpCallRef, ir.OpConv, ir.OpRefAsNonNull:
		return true
	}
	return in.Op.IsHigh()
}

func (fl *funcLower) attachPosExpr(e ir.Expr, pos ir.Pos) { attachPosExpr(e, pos) }

func (fl *funcLower) attachPosStmts(stmts []ir.Stmt, pos ir.Pos) { attachPosStmts(stmts, pos) }

// attachPosExpr records pos on every call or high-level op in e that has no
// position yet. Inner expressions are attributed first, so the most specific
// source position wins.
func attachPosExpr(e ir.Expr, pos ir.Pos) {
	if e == nil || pos.Line <= 0 {
		return
	}
	in, ok := e.(*ir.Instr)
	if !ok || in == nil {
		return
	}
	if in.Pos.Line <= 0 && instrNeedsPos(in) {
		in.Pos = pos
	}
	for _, a := range in.Args {
		attachPosExpr(a, pos)
	}
}

func attachPosStmt(s ir.Stmt, pos ir.Pos) {
	switch s := s.(type) {
	case *ir.Assign:
		attachPosExpr(s.Rhs, pos)
	case *ir.ExprStmt:
		attachPosExpr(s.X, pos)
	case *ir.Return:
		for _, r := range s.Results {
			attachPosExpr(r, pos)
		}
	case *ir.Br:
		attachPosExpr(s.Cond, pos)
		for _, a := range s.Args {
			attachPosExpr(a, pos)
		}
	case *ir.Seq:
		if s != nil {
			attachPosStmts(s.Stmts, pos)
		}
	case *ir.Block:
		attachPosStmt(s.Body, pos)
	case *ir.Loop:
		attachPosStmt(s.Body, pos)
	case *ir.If:
		attachPosExpr(s.Cond, pos)
		attachPosStmt(s.Then, pos)
		attachPosStmt(s.Else, pos)
	case *ir.Switch:
		attachPosExpr(s.Tag, pos)
		for _, c := range s.Cases {
			attachPosStmt(c.Body, pos)
		}
		attachPosStmt(s.Default, pos)
	case *ir.Try:
		attachPosStmt(s.Body, pos)
		attachPosStmt(s.Handler, pos)
	case *ir.Dispatch:
		for _, arm := range s.Arms {
			attachPosStmt(arm, pos)
		}
	}
}

func attachPosStmts(stmts []ir.Stmt, pos ir.Pos) {
	if pos.Line <= 0 {
		return
	}
	for _, s := range stmts {
		attachPosStmt(s, pos)
	}
}
