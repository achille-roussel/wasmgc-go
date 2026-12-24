package lower

import (
	"go/ast"
	"go/constant"
	"go/token"
	"go/types"

	"github.com/achille-roussel/wasmgc-go/internal/ir"
)

// irSkipBounds marks OpSliceGet / OpArrayGet* as already proven in-range so
// RuntimeOps skips the redundant panicIndex check.
const irSkipBounds int32 = 1

// bceLoop describes an active loop where s[i] is proven in-range for the
// compiler's induction variable, provided neither the slice nor the index is
// reassigned or address-taken inside the loop.
type bceLoop struct {
	sliceObj types.Object // ranged / indexed slice or array (may be nil for *[N]T)
	indexObj types.Object // induction / range key object
	sliceVar *ir.Var      // IR local holding the slice (range xv)
	indexVar *ir.Var      // IR local holding the index (range ri)
	lenVar   *ir.Var      // captured length at loop entry (range rlen)
	mutable  bool         // set when slice/index is assigned or addr-taken in body
}

// markInstrSkipBounds sets the SkipBounds immediate on an index load.
func markInstrSkipBounds(e ir.Expr) {
	if in, ok := e.(*ir.Instr); ok {
		switch in.Op {
		case ir.OpSliceGet, ir.OpArrayGet, ir.OpArrayGetU, ir.OpArrayGetS, ir.OpStringGet:
			in.I32 = irSkipBounds
		}
	}
}

func instrSkipBounds(in *ir.Instr) bool {
	return in != nil && in.I32 == irSkipBounds
}

// pushBCE / popBCE manage the active BCE loop stack.
func (fl *funcLower) pushBCE(b bceLoop) {
	fl.bceLoops = append(fl.bceLoops, b)
}

func (fl *funcLower) popBCE() {
	if len(fl.bceLoops) > 0 {
		fl.bceLoops = fl.bceLoops[:len(fl.bceLoops)-1]
	}
}

func (fl *funcLower) activeBCE() *bceLoop {
	if n := len(fl.bceLoops); n > 0 {
		return &fl.bceLoops[n-1]
	}
	return nil
}

// bceEligibleObj reports whether obj may participate in BCE: function-local,
// not address-taken, not closure-captured. Package globals and escaped locals
// can be mutated without a direct assign in the loop body.
func (fl *funcLower) bceEligibleObj(obj types.Object) bool {
	if obj == nil || fl == nil {
		return false
	}
	if fl.vars == nil {
		return false
	}
	if _, ok := fl.vars[obj]; !ok {
		return false
	}
	if fl.cells != nil && fl.cells[obj] != nil {
		return false
	}
	if fl.proofAddrTaken != nil && fl.proofAddrTaken[obj] {
		return false
	}
	return true
}

// bceAllowsIndex reports whether e.X[e.Index] is proven in-range by an active
// BCE loop (range or C-style for) whose slice and index are still immutable.
func (fl *funcLower) bceAllowsIndex(x, index ast.Expr) bool {
	b := fl.activeBCE()
	if b == nil || b.mutable {
		return false
	}
	xObj := fl.objectOfExpr(x)
	iObj := fl.objectOfExpr(index)
	if xObj == nil || iObj == nil {
		return false
	}
	if !fl.bceEligibleObj(xObj) || !fl.bceEligibleObj(iObj) {
		return false
	}
	if b.sliceObj != nil && xObj == b.sliceObj && b.indexObj != nil && iObj == b.indexObj {
		return true
	}
	return false
}

func (fl *funcLower) objectOfExpr(e ast.Expr) types.Object {
	for {
		if p, ok := e.(*ast.ParenExpr); ok {
			e = p.X
			continue
		}
		break
	}
	id, ok := e.(*ast.Ident)
	if !ok || fl.info == nil {
		return nil
	}
	if obj := fl.info.Uses[id]; obj != nil {
		return obj
	}
	return fl.info.Defs[id]
}

// noteAssignObj invalidates BCE / non-null proofs when obj is reassigned.
func (fl *funcLower) noteAssignObj(obj types.Object) {
	if obj == nil {
		return
	}
	if fl.nonNullVars != nil {
		delete(fl.nonNullVars, obj)
	}
	for i := range fl.bceLoops {
		b := &fl.bceLoops[i]
		if b.sliceObj == obj || b.indexObj == obj {
			b.mutable = true
		}
	}
}

// noteAddrTakenObj invalidates BCE when &obj or &obj.f is taken in a loop.
func (fl *funcLower) noteAddrTakenObj(obj types.Object) {
	if obj == nil {
		return
	}
	for i := range fl.bceLoops {
		b := &fl.bceLoops[i]
		if b.sliceObj == obj || b.indexObj == obj {
			b.mutable = true
		}
	}
}

// scanBCEMutations marks the active BCE loop mutable if body assigns or
// address-takes the slice or index objects.
func (fl *funcLower) scanBCEMutations(body ast.Node, sliceObj, indexObj types.Object) {
	if body == nil || (sliceObj == nil && indexObj == nil) {
		return
	}
	b := fl.activeBCE()
	if b == nil {
		return
	}
	ast.Inspect(body, func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.AssignStmt:
			for _, lhs := range n.Lhs {
				if obj := fl.objectOfExpr(lhs); obj != nil && (obj == sliceObj || obj == indexObj) {
					b.mutable = true
					return false
				}
				if id, ok := lhs.(*ast.Ident); ok {
					obj := fl.info.Uses[id]
					if obj == nil {
						obj = fl.info.Defs[id]
					}
					if obj == sliceObj || obj == indexObj {
						b.mutable = true
						return false
					}
				}
			}
			if n.Tok != token.ASSIGN && n.Tok != token.DEFINE {
				for _, lhs := range n.Lhs {
					if obj := fl.objectOfExpr(lhs); obj == indexObj || obj == sliceObj {
						b.mutable = true
						return false
					}
				}
			}
		case *ast.IncDecStmt:
			if obj := fl.objectOfExpr(n.X); obj == indexObj {
				// i++ in C-style post is expected; only flag if it's not the
				// canonical post-inc. Conservative: range index should not be
				// user-incremented; C-style post is outside body scan.
				b.mutable = true
				return false
			}
		case *ast.UnaryExpr:
			if n.Op == token.AND {
				if obj := fl.objectOfExpr(n.X); obj == sliceObj || obj == indexObj {
					b.mutable = true
					return false
				}
				if sel, ok := n.X.(*ast.SelectorExpr); ok {
					if obj := fl.objectOfExpr(sel.X); obj == sliceObj || obj == indexObj {
						b.mutable = true
						return false
					}
				}
			}
		case *ast.RangeStmt:
			// Inner `for s = range …` / `for i = range …` assigns Key/Value.
			for _, kv := range []ast.Expr{n.Key, n.Value} {
				if kv == nil {
					continue
				}
				if obj := fl.objectOfExpr(kv); obj == sliceObj || obj == indexObj {
					b.mutable = true
					return false
				}
				if id, ok := kv.(*ast.Ident); ok {
					obj := fl.info.Uses[id]
					if obj == nil {
						obj = fl.info.Defs[id]
					}
					if obj == sliceObj || obj == indexObj {
						b.mutable = true
						return false
					}
				}
			}
		}
		return true
	})
}

// matchCStyleBCE reports whether a for-loop is `for i := 0; i < len(s); i++`
// (or i += 1) with non-negative start, suitable for BCE on s[i] in the body.
func (fl *funcLower) matchCStyleBCE(s *ast.ForStmt) (sliceObj, indexObj types.Object, ok bool) {
	if s == nil || s.Init == nil || s.Cond == nil || s.Post == nil {
		return nil, nil, false
	}
	// Init: i := 0 or i = 0
	as, ok := s.Init.(*ast.AssignStmt)
	if !ok || len(as.Lhs) != 1 || len(as.Rhs) != 1 {
		return nil, nil, false
	}
	idxID, ok := as.Lhs[0].(*ast.Ident)
	if !ok {
		return nil, nil, false
	}
	if !isNonNegIntLit(as.Rhs[0]) {
		return nil, nil, false
	}
	indexObj = fl.info.Defs[idxID]
	if indexObj == nil {
		indexObj = fl.info.Uses[idxID]
	}
	if indexObj == nil || !fl.bceEligibleObj(indexObj) {
		return nil, nil, false
	}
	// Cond: i < len(s) or i < len(s) with parens
	cond := s.Cond
	bin, ok := cond.(*ast.BinaryExpr)
	if !ok || bin.Op != token.LSS {
		return nil, nil, false
	}
	condIdx, ok := bin.X.(*ast.Ident)
	if !ok || fl.objectOfExpr(condIdx) != indexObj {
		return nil, nil, false
	}
	lenCall, ok := bin.Y.(*ast.CallExpr)
	if !ok || len(lenCall.Args) != 1 {
		return nil, nil, false
	}
	fun, ok := lenCall.Fun.(*ast.Ident)
	if !ok {
		return nil, nil, false
	}
	// Must be the builtin len — a shadowed len() must keep bounds checks.
	b, ok := fl.info.Uses[fun].(*types.Builtin)
	if !ok || b.Name() != "len" {
		return nil, nil, false
	}
	sliceObj = fl.objectOfExpr(lenCall.Args[0])
	if sliceObj == nil || !fl.bceEligibleObj(sliceObj) {
		return nil, nil, false
	}
	// Post: i++ or i += 1
	switch p := s.Post.(type) {
	case *ast.IncDecStmt:
		if p.Tok != token.INC {
			return nil, nil, false
		}
		if fl.objectOfExpr(p.X) != indexObj {
			return nil, nil, false
		}
	case *ast.AssignStmt:
		if p.Tok != token.ADD_ASSIGN || len(p.Lhs) != 1 || len(p.Rhs) != 1 {
			return nil, nil, false
		}
		if fl.objectOfExpr(p.Lhs[0]) != indexObj || !isIntLit(p.Rhs[0], 1) {
			return nil, nil, false
		}
	default:
		return nil, nil, false
	}
	return sliceObj, indexObj, true
}

func isNonNegIntLit(e ast.Expr) bool {
	bl, ok := e.(*ast.BasicLit)
	if !ok || bl.Kind != token.INT {
		return false
	}
	// Accept 0 and positive decimal/hex ints; reject negatives (Unary SUB).
	if len(bl.Value) == 0 || bl.Value[0] == '-' {
		return false
	}
	return true
}

func isIntLit(e ast.Expr, want int64) bool {
	bl, ok := e.(*ast.BasicLit)
	if !ok || bl.Kind != token.INT {
		return false
	}
	var v int64
	for _, c := range bl.Value {
		if c < '0' || c > '9' {
			return false
		}
		v = v*10 + int64(c-'0')
		if v > want {
			return false
		}
	}
	return v == want
}

// constIndexInArray reports whether index is a constant k with 0 <= k < N
// for array (or *[N]T) type arrTy.
func constIndexInArray(fl *funcLower, index ast.Expr, arrTy types.Type) bool {
	n, ok := arrayRangeLen(arrTy)
	if !ok || n <= 0 {
		return false
	}
	tv, ok := fl.info.Types[index]
	if !ok || tv.Value == nil {
		return false
	}
	i, acc := constant.Int64Val(constant.ToInt(tv.Value))
	return acc && i >= 0 && i < n
}
