package lower

import (
	"go/ast"
	"go/token"
	"go/types"

	"github.com/achille-roussel/wasmgc-go/internal/ir"
)

// markNonNull records that obj is known non-null in the current region.
// Only plain function locals that are not address-taken and not closure-
// captured are eligible — globals / &p / cells can be mutated behind our back.
func (fl *funcLower) markNonNull(obj types.Object) {
	if !fl.eligibleNonNull(obj) {
		return
	}
	if fl.nonNullVars == nil {
		fl.nonNullVars = map[types.Object]bool{}
	}
	fl.nonNullVars[obj] = true
}

// eligibleNonNull reports whether obj may participate in non-null proofs.
func (fl *funcLower) eligibleNonNull(obj types.Object) bool {
	if obj == nil || fl == nil {
		return false
	}
	// Locals only — never package globals.
	if fl.vars == nil {
		return false
	}
	if _, ok := fl.vars[obj]; !ok {
		return false
	}
	// Closure-captured (by-ref cell) — callee may assign nil.
	if fl.cells != nil && fl.cells[obj] != nil {
		return false
	}
	// Address-taken anywhere in the function — *(&p) = nil.
	if fl.proofAddrTaken != nil && fl.proofAddrTaken[obj] {
		return false
	}
	return true
}

// isKnownNonNull reports a dominated non-null proof for obj.
func (fl *funcLower) isKnownNonNull(obj types.Object) bool {
	return fl.eligibleNonNull(obj) && fl.nonNullVars != nil && fl.nonNullVars[obj]
}

// clearNonNullProofs drops all non-null facts (control-flow join / loop entry).
func (fl *funcLower) clearNonNullProofs() {
	if fl.nonNullVars != nil {
		clear(fl.nonNullVars)
	}
}

// snapshotNonNull copies the current non-null set.
func (fl *funcLower) snapshotNonNull() map[types.Object]bool {
	if fl.nonNullVars == nil || len(fl.nonNullVars) == 0 {
		return nil
	}
	out := make(map[types.Object]bool, len(fl.nonNullVars))
	for k, v := range fl.nonNullVars {
		if v {
			out[k] = true
		}
	}
	return out
}

// restoreNonNull replaces the live set with snap (nil → empty).
func (fl *funcLower) restoreNonNull(snap map[types.Object]bool) {
	if fl.nonNullVars == nil {
		if len(snap) == 0 {
			return
		}
		fl.nonNullVars = map[types.Object]bool{}
	} else {
		clear(fl.nonNullVars)
	}
	for k, v := range snap {
		if v {
			fl.nonNullVars[k] = true
		}
	}
}

// intersectNonNull keeps only objects present in every snapshot.
func (fl *funcLower) intersectNonNull(snaps ...map[types.Object]bool) {
	if len(snaps) == 0 {
		fl.clearNonNullProofs()
		return
	}
	var base map[types.Object]bool
	for _, s := range snaps {
		if s == nil {
			fl.clearNonNullProofs()
			return
		}
		if base == nil {
			base = make(map[types.Object]bool, len(s))
			for k, v := range s {
				if v {
					base[k] = true
				}
			}
			continue
		}
		for k := range base {
			if !s[k] {
				delete(base, k)
			}
		}
	}
	fl.restoreNonNull(base)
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

// initProofAddrTaken scans the function body for &obj / &obj.f so non-null
// and BCE refuse locals that can be mutated through a pointer.
func (fl *funcLower) initProofAddrTaken(body *ast.BlockStmt) {
	fl.proofAddrTaken = map[types.Object]bool{}
	if body == nil || fl.info == nil {
		return
	}
	ast.Inspect(body, func(n ast.Node) bool {
		u, ok := n.(*ast.UnaryExpr)
		if !ok || u.Op != token.AND {
			return true
		}
		var markAddr func(e ast.Expr)
		markAddr = func(e ast.Expr) {
			obj := fl.objectOfExpr(e)
			if obj != nil {
				fl.proofAddrTaken[obj] = true
			}
			// &s.f / &s[i] observes s.
			switch x := e.(type) {
			case *ast.SelectorExpr:
				markAddr(x.X)
			case *ast.IndexExpr:
				markAddr(x.X)
			case *ast.ParenExpr:
				markAddr(x.X)
			case *ast.StarExpr:
				// &*p — address of deref; p itself is not address-taken as a local slot.
			}
		}
		markAddr(u.X)
		return true
	})
}
