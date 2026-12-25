package ir

import (
	"strings"
)

// DedupIdenticalFuncs merges functions that share the same Wasm signature and
// an equivalent body (including self-recursive calls), rewriting call /
// ref.func targets to the canonical function and dropping duplicates.
//
// Exported functions are never merged with a differently-named export (each
// export name must remain distinct). Go function values are only comparable to
// nil, so non-exported helpers and monomorphized clones are safe to merge when
// their Wasm types and bodies match — distinct Wasm GC type indices in the
// body naturally prevent unsound merges.
func DedupIdenticalFuncs(m *Module) {
	if m == nil || len(m.Funcs) < 2 {
		return
	}
	// Iterate to a fixpoint so bodies that only differ by calls to already
	// merged callees collapse on later rounds.
	for round := 0; round < 8; round++ {
		if !dedupFuncsOnce(m) {
			return
		}
	}
}

func dedupFuncsOnce(m *Module) bool {
	type sigKey string
	groups := map[sigKey][]int{}
	for i, f := range m.Funcs {
		if f == nil || f.Body == nil {
			continue
		}
		if f.Export != "" {
			continue // keep each export identity
		}
		// Body-less / trivial stubs are codegen or host-import placeholders
		// (runtime.readFile, HostReadFile, …). Merging them drops distinct
		// names that emitImports / fill* still look up by IR name.
		if trivialDedupBody(f) {
			continue
		}
		k := sigKey(funcSigKey(f))
		groups[k] = append(groups[k], i)
	}

	canonOf := map[string]string{} // duplicate name → canonical name
	drop := map[string]bool{}
	for _, idxs := range groups {
		if len(idxs) < 2 {
			continue
		}
		alive := make([]int, 0, len(idxs))
		for _, i := range idxs {
			if !drop[m.Funcs[i].Name] {
				alive = append(alive, i)
			}
		}
		for a := 0; a < len(alive); a++ {
			fa := m.Funcs[alive[a]]
			if drop[fa.Name] {
				continue
			}
			for b := a + 1; b < len(alive); b++ {
				fb := m.Funcs[alive[b]]
				if drop[fb.Name] {
					continue
				}
				if equalFuncBodiesForDedup(fa, fb) {
					canonOf[fb.Name] = fa.Name
					drop[fb.Name] = true
				}
			}
		}
	}
	if len(canonOf) == 0 {
		return false
	}

	// Rewrite call / ref.func targets across the whole module.
	for _, f := range m.Funcs {
		if f == nil || drop[f.Name] {
			continue
		}
		rewriteFuncTargets(f.Body, canonOf)
	}
	for _, g := range m.Globals {
		if g != nil && g.Init != nil {
			rewriteExprTargets(g.Init, canonOf)
		}
	}

	out := m.Funcs[:0]
	for _, f := range m.Funcs {
		if f == nil || drop[f.Name] {
			continue
		}
		out = append(out, f)
	}
	m.Funcs = out
	return true
}

// trivialDedupBody reports a body-less codegen/host placeholder (empty Seq).
// Many distinct fills share that shape; merging them drops IR names that
// emitImports and ensurePrintStubs still look up.
func trivialDedupBody(f *Func) bool {
	if f == nil || f.Body == nil {
		return true
	}
	seq, ok := f.Body.(*Seq)
	return ok && len(seq.Stmts) == 0
}

func funcSigKey(f *Func) string {
	var b strings.Builder
	b.WriteByte('(')
	for i, p := range f.Params {
		if i > 0 {
			b.WriteByte(',')
		}
		if p != nil && p.Typ != nil {
			b.WriteString(p.Typ.String())
		}
	}
	b.WriteByte(')')
	b.WriteByte('>')
	for i, r := range f.Results {
		if i > 0 {
			b.WriteByte(',')
		}
		if r != nil {
			b.WriteString(r.String())
		}
	}
	return b.String()
}

func equalFuncBodiesForDedup(a, b *Func) bool {
	if len(a.Params) != len(b.Params) || !TypeListEqual(a.Results, b.Results) {
		return false
	}
	for i := range a.Params {
		if !TypesEqual(a.Params[i].Typ, b.Params[i].Typ) {
			return false
		}
	}
	if len(a.Locals) != len(b.Locals) {
		return false
	}
	for i := range a.Locals {
		if a.Locals[i] == nil || b.Locals[i] == nil {
			return false
		}
		if !TypesEqual(a.Locals[i].Typ, b.Locals[i].Typ) {
			return false
		}
		// Local names need not match; equalRegionUnder renames via param/local maps.
	}
	return equalRegionUnder(a.Body, b.Body, a, b)
}

// equalRegionUnder compares regions treating a's self-calls as equal to b's
// and comparing names by slot (params/locals by index) when possible.
func equalRegionUnder(ra, rb Region, fa, fb *Func) bool {
	rename := buildLocalRename(fa, fb)
	return equalRegionRenamed(ra, rb, fa.Name, fb.Name, rename)
}

func buildLocalRename(fa, fb *Func) map[string]string {
	// Map b's local/param names → a's names for structural compare.
	out := map[string]string{}
	for i := 0; i < len(fa.Params) && i < len(fb.Params); i++ {
		if fa.Params[i] != nil && fb.Params[i] != nil {
			out[fb.Params[i].Name] = fa.Params[i].Name
		}
	}
	for i := 0; i < len(fa.Locals) && i < len(fb.Locals); i++ {
		if fa.Locals[i] != nil && fb.Locals[i] != nil {
			out[fb.Locals[i].Name] = fa.Locals[i].Name
		}
	}
	return out
}

func equalRegionRenamed(a, b Region, selfA, selfB string, rename map[string]string) bool {
	if a == nil || b == nil {
		return a == b
	}
	switch a := a.(type) {
	case *Seq:
		b, ok := b.(*Seq)
		if !ok || len(a.Stmts) != len(b.Stmts) {
			return false
		}
		for i := range a.Stmts {
			if !equalStmtRenamed(a.Stmts[i], b.Stmts[i], selfA, selfB, rename) {
				return false
			}
		}
		return true
	case *Block:
		b, ok := b.(*Block)
		return ok && a.Name == b.Name && TypeListEqual(a.Results, b.Results) &&
			equalVarListTypes(a.Params, b.Params) &&
			equalRegionRenamed(a.Body, b.Body, selfA, selfB, rename)
	case *Loop:
		b, ok := b.(*Loop)
		return ok && a.Name == b.Name && equalVarListTypes(a.Params, b.Params) &&
			equalRegionRenamed(a.Body, b.Body, selfA, selfB, rename)
	case *If:
		b, ok := b.(*If)
		return ok && equalExprRenamed(a.Cond, b.Cond, selfA, selfB, rename) &&
			equalRegionRenamed(a.Then, b.Then, selfA, selfB, rename) &&
			equalRegionRenamed(a.Else, b.Else, selfA, selfB, rename)
	case *Switch:
		b, ok := b.(*Switch)
		if !ok || len(a.Cases) != len(b.Cases) || !equalExprRenamed(a.Tag, b.Tag, selfA, selfB, rename) {
			return false
		}
		for i := range a.Cases {
			if a.Cases[i].Value != b.Cases[i].Value ||
				!equalRegionRenamed(a.Cases[i].Body, b.Cases[i].Body, selfA, selfB, rename) {
				return false
			}
		}
		return equalRegionRenamed(a.Default, b.Default, selfA, selfB, rename)
	case *Try:
		b, ok := b.(*Try)
		return ok && a.Name == b.Name && a.Tag == b.Tag &&
			equalVarListTypes(a.Params, b.Params) &&
			equalRegionRenamed(a.Body, b.Body, selfA, selfB, rename) &&
			equalRegionRenamed(a.Handler, b.Handler, selfA, selfB, rename)
	case *Dispatch:
		b, ok := b.(*Dispatch)
		if !ok || a.Name != b.Name || len(a.Arms) != len(b.Arms) {
			return false
		}
		if (a.State == nil) != (b.State == nil) {
			return false
		}
		if a.State != nil && rename[b.State.Name] != a.State.Name && b.State.Name != a.State.Name {
			return false
		}
		for i := range a.Arms {
			if !equalRegionRenamed(a.Arms[i], b.Arms[i], selfA, selfB, rename) {
				return false
			}
		}
		return true
	default:
		return false
	}
}

func equalStmtRenamed(a, b Stmt, selfA, selfB string, rename map[string]string) bool {
	if a == nil || b == nil {
		return a == b
	}
	if ar, ok := a.(Region); ok {
		br, ok := b.(Region)
		return ok && equalRegionRenamed(ar, br, selfA, selfB, rename)
	}
	switch a := a.(type) {
	case *VarDef:
		b, ok := b.(*VarDef)
		if !ok || a.Var == nil || b.Var == nil || !TypesEqual(a.Var.Typ, b.Var.Typ) {
			return false
		}
		// Names may differ; slot mapping is via Locals order.
		return true
	case *Assign:
		b, ok := b.(*Assign)
		if !ok || len(a.Lhs) != len(b.Lhs) || !equalExprRenamed(a.Rhs, b.Rhs, selfA, selfB, rename) {
			return false
		}
		for i := range a.Lhs {
			if !equalDestRenamed(a.Lhs[i], b.Lhs[i], rename) {
				return false
			}
		}
		return true
	case *ExprStmt:
		b, ok := b.(*ExprStmt)
		return ok && equalExprRenamed(a.X, b.X, selfA, selfB, rename)
	case *Return:
		b, ok := b.(*Return)
		if !ok || len(a.Results) != len(b.Results) {
			return false
		}
		for i := range a.Results {
			if !equalExprRenamed(a.Results[i], b.Results[i], selfA, selfB, rename) {
				return false
			}
		}
		return true
	case *Br:
		b, ok := b.(*Br)
		if !ok || a.Label != b.Label || len(a.Args) != len(b.Args) {
			return false
		}
		if !equalExprRenamed(a.Cond, b.Cond, selfA, selfB, rename) {
			return false
		}
		for i := range a.Args {
			if !equalExprRenamed(a.Args[i], b.Args[i], selfA, selfB, rename) {
				return false
			}
		}
		return true
	case *Unreachable:
		_, ok := b.(*Unreachable)
		return ok
	default:
		return false
	}
}

func equalDestRenamed(a, b Dest, rename map[string]string) bool {
	an := destKey(a)
	bn := destKey(b)
	if an == "" && bn == "" {
		return true
	}
	if rename[bn] == an || an == bn {
		return true
	}
	return false
}

func equalExprRenamed(a, b Expr, selfA, selfB string, rename map[string]string) bool {
	if a == nil || b == nil {
		return a == b
	}
	switch a := a.(type) {
	case *Const:
		b, ok := b.(*Const)
		return ok && a.Op == b.Op && a.I64 == b.I64 && a.F64 == b.F64
	case *Name:
		b, ok := b.(*Name)
		if !ok {
			return false
		}
		an, bn := nameKey(a), nameKey(b)
		return an == bn || rename[bn] == an
	case *Instr:
		b, ok := b.(*Instr)
		if !ok || a.Op != b.Op || a.Field != b.Field || a.Str != b.Str ||
			a.Data != b.Data || a.Global != b.Global || a.Label != b.Label ||
			a.I32 != b.I32 || !TypesEqual(a.Type, b.Type) || !TypesEqual(a.Type2, b.Type2) {
			return false
		}
		if a.Op == OpCall || a.Op == OpRefFunc {
			af, bf := a.Func, b.Func
			if af == selfA && bf == selfB {
				// self-recursive equivalence
			} else if af != bf {
				return false
			}
		} else if a.Func != b.Func {
			return false
		}
		if len(a.Args) != len(b.Args) {
			return false
		}
		for i := range a.Args {
			if !equalExprRenamed(a.Args[i], b.Args[i], selfA, selfB, rename) {
				return false
			}
		}
		return true
	default:
		return false
	}
}

func equalVarListTypes(a, b []*Var) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if (a[i] == nil) != (b[i] == nil) {
			return false
		}
		if a[i] != nil && !TypesEqual(a[i].Typ, b[i].Typ) {
			return false
		}
	}
	return true
}

func rewriteFuncTargets(r Region, canon map[string]string) {
	if r == nil {
		return
	}
	switch r := r.(type) {
	case *Seq:
		for _, s := range r.Stmts {
			rewriteStmtTargets(s, canon)
		}
	case *Block:
		rewriteFuncTargets(r.Body, canon)
	case *Loop:
		rewriteFuncTargets(r.Body, canon)
	case *If:
		rewriteExprTargets(r.Cond, canon)
		rewriteFuncTargets(r.Then, canon)
		rewriteFuncTargets(r.Else, canon)
	case *Switch:
		rewriteExprTargets(r.Tag, canon)
		for i := range r.Cases {
			rewriteFuncTargets(r.Cases[i].Body, canon)
		}
		rewriteFuncTargets(r.Default, canon)
	case *Try:
		rewriteFuncTargets(r.Body, canon)
		rewriteFuncTargets(r.Handler, canon)
	case *Dispatch:
		for i := range r.Arms {
			rewriteFuncTargets(r.Arms[i], canon)
		}
	}
}

func rewriteStmtTargets(s Stmt, canon map[string]string) {
	switch s := s.(type) {
	case *ExprStmt:
		rewriteExprTargets(s.X, canon)
	case *Assign:
		rewriteExprTargets(s.Rhs, canon)
	case *Return:
		for _, e := range s.Results {
			rewriteExprTargets(e, canon)
		}
	case *Br:
		rewriteExprTargets(s.Cond, canon)
		for _, e := range s.Args {
			rewriteExprTargets(e, canon)
		}
	case Region:
		rewriteFuncTargets(s, canon)
	}
}

func rewriteExprTargets(e Expr, canon map[string]string) {
	if e == nil {
		return
	}
	in, ok := e.(*Instr)
	if !ok {
		return
	}
	if in.Op == OpCall || in.Op == OpRefFunc {
		if c, ok := canon[in.Func]; ok {
			in.Func = c
		}
	}
	for _, a := range in.Args {
		rewriteExprTargets(a, canon)
	}
}

