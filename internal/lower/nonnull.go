package lower

import (
	"go/ast"
	"go/token"
	"go/types"

	"github.com/achille-roussel/wasmgc-go/internal/ir"
)

// markNonNull records that obj is known non-null in the current region.
func (fl *funcLower) markNonNull(obj types.Object) {
	if obj == nil {
		return
	}
	if fl.nonNullVars == nil {
		fl.nonNullVars = map[types.Object]bool{}
	}
	fl.nonNullVars[obj] = true
}

// isKnownNonNull reports a dominated non-null proof for obj.
func (fl *funcLower) isKnownNonNull(obj types.Object) bool {
	return obj != nil && fl.nonNullVars != nil && fl.nonNullVars[obj]
}

// clearNonNullProofs drops all non-null facts (control-flow join / loop entry).
func (fl *funcLower) clearNonNullProofs() {
	if fl.nonNullVars != nil {
		clear(fl.nonNullVars)
	}
}

// ptrBaseIsLocalName reports whether base is already an IR Name of a local
// (or temp) — safe to nil-check / field-access without copying into a scratch.
func ptrBaseIsLocalName(base ir.Expr) bool {
	_, ok := base.(*ir.Name)
	return ok
}

// maybeSkipNilCheck returns true when a nil check on obj can be omitted
// because it was proven non-null in a dominating region and not reassigned.
func (fl *funcLower) maybeSkipNilCheck(obj types.Object) bool {
	return fl.isKnownNonNull(obj)
}

// noteNilCheck proves obj non-null after a successful panicIfNilRef.
func (fl *funcLower) noteNilCheck(obj types.Object) {
	fl.markNonNull(obj)
}

// exprObject returns the types.Object for a simple identifier expression.
func (fl *funcLower) exprObject(e ast.Expr) types.Object {
	return fl.objectOfExpr(e)
}

// isFreshNonNullExpr reports allocations that are never nil: &T{}, new(T), &x.
func isFreshNonNullExpr(e ast.Expr) bool {
	switch e := e.(type) {
	case *ast.UnaryExpr:
		return e.Op == token.AND
	case *ast.CallExpr:
		if id, ok := e.Fun.(*ast.Ident); ok && id.Name == "new" {
			return true
		}
		if id, ok := e.Fun.(*ast.Ident); ok && id.Name == "make" {
			// make of slice/map/chan returns non-nil (empty) values.
			return true
		}
	case *ast.CompositeLit:
		// Composite lit used as value is non-nil when taking address separately;
		// bare composite lit of pointer type is rare. Treat &T{...} via Unary.
		return false
	}
	return false
}
