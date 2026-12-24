package lower

import (
	"go/ast"
	"go/token"
	"go/types"
	"strings"

	"github.com/achille-roussel/wasmgc-go/internal/ir"
)

// appendLocalZeroInits prepends Go-semantic zero assignments for locals that
// Wasm leaves null or unset. Shared by mono / pkg / closure / defer prologues.
//
// Policy (Round 7):
//   - Scratch temps and capture-bound locals are skipped (assigned before read).
//   - Capture cells ($go.cell.*) are skipped (initialized separately).
//   - Locals with a Go type use goZeroValue: *T / slices / maps stay null;
//     value structs / strings / arrays get a real zero.
//   - Locals without a Go type only get needsZeroInit (non-defaultable refs
//     such as $go.string). Named-struct IR ($go.struct.*) is NOT allocated:
//     *T and T share that IR shape, and untyped temps are almost always
//     pointer/scratch slots — allocating a full value zero was the Round 7
//     prologue inflation bug (e.g. 46 dead *fmt.pp zeros in printValue).
//   - Value-struct locals that are definitely assigned a whole value on every
//     path before any read/field-access skip the prologue zero (sound DA).
//   - Flat value structs (no non-defaultable nested fields) use
//     struct.new_default instead of a field-by-field struct.new.
func (fl *funcLower) appendLocalZeroInits(dst []ir.Stmt, locals []*ir.Var, skip map[*ir.Var]bool) ([]ir.Stmt, error) {
	needZero := fl.valueStructsNeedingZero()
	for _, v := range locals {
		if v == nil {
			continue
		}
		if skip != nil && skip[v] {
			continue
		}
		if fl.scratch[v] {
			continue
		}
		if r, ok := v.Typ.(*ir.Ref); ok && strings.HasPrefix(r.Named, "$go.cell.") {
			continue
		}
		if goTy := fl.goTypeOfLocal(v); goTy != nil {
			// Pointer / slice / map / chan / iface / func: Wasm null is correct.
			if z, ok := fl.goZeroValue(goTy, v.Typ); ok {
				// Value struct / array / string zero.
				if isStruct(goTy) || isNamedStruct(goTy) {
					obj := fl.objectOfLocal(v)
					if obj != nil && !needZero[obj] {
						continue
					}
					if flat, ok := fl.flatStructNewDefault(v.Typ); ok {
						dst = append(dst, fl.assignVar(v, flat))
						continue
					}
				}
				dst = append(dst, fl.assignVar(v, z))
			} else if needsZeroInit(v.Typ) {
				z, err := fl.zeroValue(v.Typ)
				if err != nil {
					return nil, err
				}
				dst = append(dst, fl.assignVar(v, z))
			}
			continue
		}
		// No Go type: only non-defaultable IR. Do not allocate $go.struct.*.
		if needsZeroInit(v.Typ) {
			z, err := fl.zeroValue(v.Typ)
			if err != nil {
				return nil, err
			}
			dst = append(dst, fl.assignVar(v, z))
		}
	}
	return dst, nil
}

func isNamedStruct(t types.Type) bool {
	if t == nil {
		return false
	}
	n, ok := types.Unalias(t).(*types.Named)
	if !ok {
		return false
	}
	_, ok = n.Underlying().(*types.Struct)
	return ok
}

// objectOfLocal reverse-maps an IR local to its types.Object (defineLocal only).
func (fl *funcLower) objectOfLocal(v *ir.Var) types.Object {
	if fl == nil || v == nil {
		return nil
	}
	for obj, lv := range fl.vars {
		if lv == v {
			return obj
		}
	}
	return nil
}

// flatStructNewDefault returns struct.new_default when every field of the
// named struct is Wasm-defaultable (no $go.string / non-null refs / nested
// value structs that themselves need allocation). Nested fixed arrays of
// numeric/defaultable elems are OK (array.new_default).
func (fl *funcLower) flatStructNewDefault(irTy ir.Type) (ir.Expr, bool) {
	r, ok := irTy.(*ir.Ref)
	if !ok || !strings.HasPrefix(r.Named, "$go.struct.") {
		return nil, false
	}
	td := fl.mod.LookupType(r.Named)
	if td == nil || td.Kind != ir.TypeStruct {
		return nil, false
	}
	if !structFieldsDefaultable(fl.mod, td, map[string]bool{}) {
		return nil, false
	}
	return &ir.Instr{Op: ir.OpStructNewDefault, Type: irTy}, true
}

func structFieldsDefaultable(mod *ir.Module, td *ir.TypeDef, seen map[string]bool) bool {
	if td == nil || seen[td.Name] {
		return false
	}
	seen[td.Name] = true
	for _, f := range td.Fields {
		if !fieldDefaultable(mod, f, seen) {
			return false
		}
	}
	delete(seen, td.Name)
	return true
}

func fieldDefaultable(mod *ir.Module, f ir.Field, seen map[string]bool) bool {
	switch t := f.Type.(type) {
	case *ir.NumType:
		return true
	case *ir.Ref:
		if t.Named == "$go.string" || t.Named == "$go.iface" || t.Named == "$go.any" {
			// Non-defaultable or semantically wrong as null for value slots.
			if t.Named == "$go.string" {
				return false
			}
			// Nullable iface/any: null is the Go zero.
			return t.Null
		}
		if strings.HasPrefix(t.Named, "$go.struct.") {
			if f.Ptr {
				return true // *T zero is null
			}
			ntd := mod.LookupType(t.Named)
			if ntd == nil || ntd.Kind != ir.TypeStruct {
				return false
			}
			return structFieldsDefaultable(mod, ntd, seen)
		}
		if f.Len > 0 {
			// Fixed array field: defaultable if element is numeric / defaultable ref.
			switch t.Named {
			case "$go.bytes", "$go.i16s":
				return true
			}
			if strings.HasPrefix(t.Named, "$go.array.") {
				at := mod.LookupType(t.Named)
				if at == nil || at.Kind != ir.TypeArray {
					return false
				}
				switch e := at.Elem.(type) {
				case *ir.NumType:
					return true
				case *ir.Ref:
					return e.Null && e.Named != "$go.string"
				}
			}
			return false
		}
		// Nullable refs (slices, maps, chans, *T fat ptrs): null is fine.
		return t.Null
	default:
		return false
	}
}

// valueStructsNeedingZero returns defineLocal'd value-struct objects that
// still need a prologue zero: address-taken, or possibly read / field-updated
// before a whole-value assignment on some path. Objects absent from the map
// (or mapped false) may skip the alloc.
func (fl *funcLower) valueStructsNeedingZero() map[types.Object]bool {
	need := map[types.Object]bool{}
	if fl == nil || fl.info == nil {
		return need
	}
	candidates := map[types.Object]bool{}
	for obj, v := range fl.vars {
		if obj == nil || v == nil {
			continue
		}
		goTy := obj.Type()
		if fl.pkg != nil && len(fl.pkg.subst) > 0 {
			goTy = fl.pkg.subst.Apply(goTy)
		}
		if goTy == nil || isPointer(goTy) {
			continue
		}
		if !isStruct(goTy) && !isNamedStruct(goTy) {
			continue
		}
		candidates[obj] = true
		need[obj] = true // conservative default; DA may clear
	}
	if len(candidates) == 0 {
		return need
	}
	// Address-taken / cell-backed: always need a concrete zero before &x or cell init.
	for obj := range candidates {
		if fl.cells != nil && fl.cells[obj] != nil {
			need[obj] = true
			continue
		}
		if fl.addrTakenRoots != nil && fl.addrTakenRoots[obj] {
			need[obj] = true
			continue
		}
	}
	// Walk AST of the function body when available.
	var body *ast.BlockStmt
	if fl.obj != nil {
		// Syntax is not stored on funcLower; DA uses a lightweight scan of
		// recorded assignment marks when body AST is unavailable. Named
		// results always keep zero (may be returned unread).
		for _, v := range fl.namedResults {
			if obj := fl.objectOfLocal(v); obj != nil && candidates[obj] {
				need[obj] = true
			}
		}
	}
	_ = body
	// AST DA: scan package syntax for this function when we have Decl.
	if fl.daBody != nil {
		for obj := range candidates {
			if fl.cells != nil && fl.cells[obj] != nil {
				continue
			}
			if fl.addrTakenRoots != nil && fl.addrTakenRoots[obj] {
				continue
			}
			if wholeAssignBeforeUse(fl, fl.daBody, obj) {
				need[obj] = false
			}
		}
	}
	return need
}

// daBody is the function's statement list for definite-assignment analysis.
// Set by lowerFunc / mono before building the prologue.
func (fl *funcLower) setDABody(body *ast.BlockStmt) {
	if fl == nil {
		return
	}
	fl.daBody = body
}

// wholeAssignBeforeUse reports whether every path that reaches a use of obj
// first assigns a whole value to obj (not a field write). Conservative: any
// uncertainty keeps the prologue zero (returns false).
func wholeAssignBeforeUse(fl *funcLower, body *ast.BlockStmt, obj types.Object) bool {
	if body == nil || obj == nil || fl == nil || fl.info == nil {
		return false
	}
	// Reject if address is taken anywhere in the body.
	if addrTakenIn(fl, body, obj) {
		return false
	}
	st := daState{assigned: false}
	ok, _ := daBlock(fl, body.List, obj, st)
	return ok
}

type daState struct {
	assigned bool
}

// daBlock walks stmts. Returns (allPathsOK, assignedOnAllExits).
// allPathsOK means no use of obj was observed before a whole assign on that path.
func daBlock(fl *funcLower, stmts []ast.Stmt, obj types.Object, st daState) (ok bool, assignedOut daState) {
	for _, s := range stmts {
		var good bool
		good, st = daStmt(fl, s, obj, st)
		if !good {
			return false, st
		}
	}
	return true, st
}

func daStmt(fl *funcLower, s ast.Stmt, obj types.Object, st daState) (bool, daState) {
	switch s := s.(type) {
	case *ast.AssignStmt:
		// RHS evaluated first: uses before this assign still see old state.
		if !daExprs(fl, s.Rhs, obj, st.assigned) {
			return false, st
		}
		// Field / index LHS is a use unless already assigned.
		for _, lhs := range s.Lhs {
			if id, ok := lhs.(*ast.Ident); ok {
				if fl.info.Defs[id] == obj || fl.info.Uses[id] == obj {
					// Whole assign to obj.
					if s.Tok == token.DEFINE || s.Tok == token.ASSIGN {
						st.assigned = true
						continue
					}
				}
			}
			if !daExpr(fl, lhs, obj, st.assigned) {
				return false, st
			}
			// x.f = … or x[i] = … counts as use of x.
			if !st.assigned && refersToObj(fl, lhs, obj) {
				return false, st
			}
		}
		return true, st
	case *ast.DeclStmt:
		if gen, ok := s.Decl.(*ast.GenDecl); ok && gen.Tok == token.VAR {
			for _, sp := range gen.Specs {
				vs, ok := sp.(*ast.ValueSpec)
				if !ok {
					continue
				}
				if !daExprs(fl, vs.Values, obj, st.assigned) {
					return false, st
				}
				for _, name := range vs.Names {
					if fl.info.Defs[name] == obj {
						if len(vs.Values) > 0 {
							st.assigned = true
						}
						// bare var x T: still unassigned (needs zero)
					}
				}
			}
		}
		return true, st
	case *ast.ExprStmt:
		return daExpr(fl, s.X, obj, st.assigned), st
	case *ast.ReturnStmt:
		return daExprs(fl, s.Results, obj, st.assigned), st
	case *ast.IncDecStmt:
		return daExpr(fl, s.X, obj, st.assigned), st
	case *ast.SendStmt:
		if !daExpr(fl, s.Chan, obj, st.assigned) || !daExpr(fl, s.Value, obj, st.assigned) {
			return false, st
		}
		return true, st
	case *ast.DeferStmt:
		return daExpr(fl, s.Call, obj, st.assigned), st
	case *ast.GoStmt:
		return daExpr(fl, s.Call, obj, st.assigned), st
	case *ast.BlockStmt:
		return daBlock(fl, s.List, obj, st)
	case *ast.IfStmt:
		before := st
		if s.Init != nil {
			var good bool
			good, st = daStmt(fl, s.Init, obj, st)
			if !good {
				return false, st
			}
		}
		if !daExpr(fl, s.Cond, obj, st.assigned) {
			return false, st
		}
		okT, stT := daBlock(fl, s.Body.List, obj, st)
		if !okT {
			return false, before
		}
		if s.Else == nil {
			// Join(before-if, then): assigned on all exits only if already
			// assigned entering the if (then-only assign is not universal).
			return true, daState{assigned: st.assigned}
		}
		okE, stE := daStmt(fl, s.Else, obj, st)
		if !okE {
			return false, before
		}
		return true, daState{assigned: stT.assigned && stE.assigned}
	case *ast.ForStmt:
		// Loops: require assigned before entry; body/post may use freely after.
		if s.Init != nil {
			var good bool
			good, st = daStmt(fl, s.Init, obj, st)
			if !good {
				return false, st
			}
		}
		if s.Cond != nil && !daExpr(fl, s.Cond, obj, st.assigned) {
			return false, st
		}
		if s.Body != nil {
			okB, _ := daBlock(fl, s.Body.List, obj, st)
			if !okB {
				return false, st
			}
		}
		if s.Post != nil {
			if good, _ := daStmt(fl, s.Post, obj, st); !good {
				return false, st
			}
		}
		return true, st
	case *ast.RangeStmt:
		if !daExpr(fl, s.X, obj, st.assigned) {
			return false, st
		}
		if s.Body != nil {
			okB, _ := daBlock(fl, s.Body.List, obj, st)
			if !okB {
				return false, st
			}
		}
		return true, st
	case *ast.SwitchStmt:
		if s.Init != nil {
			var good bool
			good, st = daStmt(fl, s.Init, obj, st)
			if !good {
				return false, st
			}
		}
		if s.Tag != nil && !daExpr(fl, s.Tag, obj, st.assigned) {
			return false, st
		}
		allAssigned := true
		sawCase := false
		for _, c := range s.Body.List {
			cc, ok := c.(*ast.CaseClause)
			if !ok {
				continue
			}
			sawCase = true
			if !daExprs(fl, cc.List, obj, st.assigned) {
				return false, st
			}
			okC, stC := daBlock(fl, cc.Body, obj, st)
			if !okC {
				return false, st
			}
			allAssigned = allAssigned && stC.assigned
		}
		if !sawCase {
			return true, st
		}
		return true, daState{assigned: st.assigned || allAssigned}
	case *ast.TypeSwitchStmt:
		if s.Init != nil {
			var good bool
			good, st = daStmt(fl, s.Init, obj, st)
			if !good {
				return false, st
			}
		}
		if s.Assign != nil {
			var good bool
			good, st = daStmt(fl, s.Assign, obj, st)
			if !good {
				return false, st
			}
		}
		for _, c := range s.Body.List {
			cc, ok := c.(*ast.CaseClause)
			if !ok {
				continue
			}
			okC, _ := daBlock(fl, cc.Body, obj, st)
			if !okC {
				return false, st
			}
		}
		return true, st
	case *ast.SelectStmt:
		for _, c := range s.Body.List {
			cc, ok := c.(*ast.CommClause)
			if !ok {
				continue
			}
			if cc.Comm != nil {
				if good, st2 := daStmt(fl, cc.Comm, obj, st); !good {
					return false, st
				} else {
					_ = st2
				}
			}
			okC, _ := daBlock(fl, cc.Body, obj, st)
			if !okC {
				return false, st
			}
		}
		return true, st
	case *ast.BranchStmt, *ast.EmptyStmt, *ast.LabeledStmt:
		if ls, ok := s.(*ast.LabeledStmt); ok {
			return daStmt(fl, ls.Stmt, obj, st)
		}
		return true, st
	default:
		// Unknown statement: conservative.
		return !astRefersTo(fl, s, obj) || st.assigned, st
	}
}

func daExprs(fl *funcLower, exprs []ast.Expr, obj types.Object, assigned bool) bool {
	for _, e := range exprs {
		if !daExpr(fl, e, obj, assigned) {
			return false
		}
	}
	return true
}

func daExpr(fl *funcLower, e ast.Expr, obj types.Object, assigned bool) bool {
	if e == nil {
		return true
	}
	if assigned {
		return true
	}
	// Unassigned: any reference to obj is a failing use.
	return !refersToObj(fl, e, obj)
}

func refersToObj(fl *funcLower, e ast.Expr, obj types.Object) bool {
	found := false
	ast.Inspect(e, func(n ast.Node) bool {
		id, ok := n.(*ast.Ident)
		if !ok {
			return true
		}
		if fl.info.Uses[id] == obj || fl.info.Defs[id] == obj {
			found = true
			return false
		}
		return true
	})
	return found
}

func astRefersTo(fl *funcLower, s ast.Stmt, obj types.Object) bool {
	found := false
	ast.Inspect(s, func(n ast.Node) bool {
		id, ok := n.(*ast.Ident)
		if !ok {
			return true
		}
		if fl.info.Uses[id] == obj || fl.info.Defs[id] == obj {
			found = true
			return false
		}
		return true
	})
	return found
}

func addrTakenIn(fl *funcLower, body *ast.BlockStmt, obj types.Object) bool {
	found := false
	ast.Inspect(body, func(n ast.Node) bool {
		u, ok := n.(*ast.UnaryExpr)
		if !ok || u.Op != token.AND {
			return true
		}
		id, ok := u.X.(*ast.Ident)
		if !ok {
			// &x.f still observes identity of x
			if refersToObj(fl, u.X, obj) {
				found = true
				return false
			}
			return true
		}
		if fl.info.Uses[id] == obj || fl.info.Defs[id] == obj {
			found = true
			return false
		}
		return true
	})
	return found
}
