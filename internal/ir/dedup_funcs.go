package ir

import (
	"math"
	"sort"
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
//
// Local/param/temp names are compared via a strict bijective rename map (never
// by bare string equality): two functions that reuse names in different slots
// (e.g. simpleFirst(x,y) vs simpleSecond(y,x)) must not merge.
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
	traced := m.LookupFunc("runtime.stackLookup") != nil
	var refs map[string]bool
	if traced && len(m.FuncPCRefs) > 0 {
		refs = make(map[string]bool, len(m.FuncPCRefs))
		for _, n := range m.FuncPCRefs {
			refs[n] = true
		}
	}
	for i, f := range m.Funcs {
		if f == nil || f.Body == nil {
			continue
		}
		if traced && stackObservable(f, refs) {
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
	// Visit signature groups in sorted key order so the pass is deterministic
	// even when map iteration order varies (groups themselves already list
	// Funcs indices in ascending order from the scan above).
	sigKeys := make([]sigKey, 0, len(groups))
	for k := range groups {
		sigKeys = append(sigKeys, k)
	}
	sort.Slice(sigKeys, func(i, j int) bool { return sigKeys[i] < sigKeys[j] })
	for _, k := range sigKeys {
		idxs := groups[k]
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

// stackObservable reports whether f's Go identity can be observed through
// stack traces or function-value PCs, so it must not be merged away.
func stackObservable(f *Func, refs map[string]bool) bool {
	if f.GoName == "" {
		return false
	}
	if refs[f.GoName] {
		return true
	}
	if strings.HasPrefix(f.GoName, "runtime.") {
		switch f.Name {
		case "runtime.Caller", "runtime.Callers", "runtime.CallersFrames", "runtime.FuncForPC", "runtime.Stack":
			return true
		}
		return false
	}
	calls := false
	walkRegionVals(f.Body, func(e Expr) {
		if in, ok := e.(*Instr); ok && (in.Op == OpCall || in.Op == OpCallRef) {
			calls = true
		}
	})
	return calls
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
	}
	ren := newDedupRename(a, b)
	return equalRegionRenamed(a.Body, b.Body, a.Name, b.Name, ren)
}

// dedupRename is a bijective mapping of b's local/param/temp names onto a's.
// Local names are NEVER compared by bare string equality — overlapping names
// in different slots (simpleFirst(x,y) vs simpleSecond(y,x)) must not match.
type dedupRename struct {
	bToA   map[string]string
	aToB   map[string]string
	localA map[string]bool
	localB map[string]bool
}

func newDedupRename(fa, fb *Func) *dedupRename {
	r := &dedupRename{
		bToA:   map[string]string{},
		aToB:   map[string]string{},
		localA: map[string]bool{},
		localB: map[string]bool{},
	}
	for _, p := range fa.Params {
		if p != nil && p.Name != "" {
			r.localA[p.Name] = true
		}
	}
	for _, p := range fb.Params {
		if p != nil && p.Name != "" {
			r.localB[p.Name] = true
		}
	}
	for _, v := range fa.Locals {
		if v != nil && v.Name != "" {
			r.localA[v.Name] = true
		}
	}
	for _, v := range fb.Locals {
		if v != nil && v.Name != "" {
			r.localB[v.Name] = true
		}
	}
	for i := 0; i < len(fa.Params) && i < len(fb.Params); i++ {
		if fa.Params[i] == nil || fb.Params[i] == nil {
			continue
		}
		if !r.bind(fa.Params[i].Name, fb.Params[i].Name) {
			// Conflicting bind — leave unbound; name compares will fail.
		}
	}
	for i := 0; i < len(fa.Locals) && i < len(fb.Locals); i++ {
		if fa.Locals[i] == nil || fb.Locals[i] == nil {
			continue
		}
		if !r.bind(fa.Locals[i].Name, fb.Locals[i].Name) {
			// Conflicting bind.
		}
	}
	return r
}

// bind records that b's name corresponds to a's name. Returns false if that
// would break bijectivity (same b-name → two a-names, or vice versa).
func (r *dedupRename) bind(aName, bName string) bool {
	if aName == "" || bName == "" {
		return aName == bName
	}
	r.localA[aName] = true
	r.localB[bName] = true
	if prev, ok := r.bToA[bName]; ok && prev != aName {
		return false
	}
	if prev, ok := r.aToB[aName]; ok && prev != bName {
		return false
	}
	r.bToA[bName] = aName
	r.aToB[aName] = bName
	return true
}

func (r *dedupRename) bindVarLists(a, b []*Var) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if (a[i] == nil) != (b[i] == nil) {
			return false
		}
		if a[i] == nil {
			continue
		}
		if !TypesEqual(a[i].Typ, b[i].Typ) {
			return false
		}
		if !r.bind(a[i].Name, b[i].Name) {
			return false
		}
	}
	return true
}

func (r *dedupRename) equalNames(an, bn string) bool {
	if an == "" && bn == "" {
		return true
	}
	// Any local/param/temp in either function must go through the bijective map.
	if r.localA[an] || r.localB[bn] || r.localA[bn] || r.localB[an] {
		mapped, ok := r.bToA[bn]
		return ok && mapped == an
	}
	// Non-local (should be rare on *Name): exact match only.
	return an == bn
}

func equalRegionRenamed(a, b Region, selfA, selfB string, ren *dedupRename) bool {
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
			if !equalStmtRenamed(a.Stmts[i], b.Stmts[i], selfA, selfB, ren) {
				return false
			}
		}
		return true
	case *Block:
		b, ok := b.(*Block)
		if !ok || a.Name != b.Name || !TypeListEqual(a.Results, b.Results) {
			return false
		}
		if !ren.bindVarLists(a.Params, b.Params) {
			return false
		}
		return equalRegionRenamed(a.Body, b.Body, selfA, selfB, ren)
	case *Loop:
		b, ok := b.(*Loop)
		if !ok || a.Name != b.Name {
			return false
		}
		if !ren.bindVarLists(a.Params, b.Params) {
			return false
		}
		return equalRegionRenamed(a.Body, b.Body, selfA, selfB, ren)
	case *If:
		b, ok := b.(*If)
		return ok && equalExprRenamed(a.Cond, b.Cond, selfA, selfB, ren) &&
			equalRegionRenamed(a.Then, b.Then, selfA, selfB, ren) &&
			equalRegionRenamed(a.Else, b.Else, selfA, selfB, ren)
	case *Switch:
		b, ok := b.(*Switch)
		if !ok || len(a.Cases) != len(b.Cases) || !equalExprRenamed(a.Tag, b.Tag, selfA, selfB, ren) {
			return false
		}
		for i := range a.Cases {
			if a.Cases[i].Value != b.Cases[i].Value ||
				!equalRegionRenamed(a.Cases[i].Body, b.Cases[i].Body, selfA, selfB, ren) {
				return false
			}
		}
		return equalRegionRenamed(a.Default, b.Default, selfA, selfB, ren)
	case *Try:
		b, ok := b.(*Try)
		if !ok || a.Name != b.Name || a.Tag != b.Tag {
			return false
		}
		if !ren.bindVarLists(a.Params, b.Params) {
			return false
		}
		return equalRegionRenamed(a.Body, b.Body, selfA, selfB, ren) &&
			equalRegionRenamed(a.Handler, b.Handler, selfA, selfB, ren)
	case *Dispatch:
		b, ok := b.(*Dispatch)
		if !ok || a.Name != b.Name || len(a.Arms) != len(b.Arms) {
			return false
		}
		if (a.State == nil) != (b.State == nil) {
			return false
		}
		if a.State != nil {
			if !ren.equalNames(a.State.Name, b.State.Name) {
				return false
			}
		}
		for i := range a.Arms {
			if !equalRegionRenamed(a.Arms[i], b.Arms[i], selfA, selfB, ren) {
				return false
			}
		}
		return true
	default:
		return false
	}
}

func equalStmtRenamed(a, b Stmt, selfA, selfB string, ren *dedupRename) bool {
	if a == nil || b == nil {
		return a == b
	}
	if ar, ok := a.(Region); ok {
		br, ok := b.(Region)
		return ok && equalRegionRenamed(ar, br, selfA, selfB, ren)
	}
	switch a := a.(type) {
	case *VarDef:
		b, ok := b.(*VarDef)
		if !ok || a.Var == nil || b.Var == nil || !TypesEqual(a.Var.Typ, b.Var.Typ) {
			return false
		}
		return ren.bind(a.Var.Name, b.Var.Name)
	case *Assign:
		b, ok := b.(*Assign)
		if !ok || len(a.Lhs) != len(b.Lhs) || !equalExprRenamed(a.Rhs, b.Rhs, selfA, selfB, ren) {
			return false
		}
		for i := range a.Lhs {
			if !equalDestRenamed(a.Lhs[i], b.Lhs[i], ren) {
				return false
			}
		}
		return true
	case *ExprStmt:
		b, ok := b.(*ExprStmt)
		return ok && equalExprRenamed(a.X, b.X, selfA, selfB, ren)
	case *Return:
		b, ok := b.(*Return)
		if !ok || len(a.Results) != len(b.Results) {
			return false
		}
		for i := range a.Results {
			if !equalExprRenamed(a.Results[i], b.Results[i], selfA, selfB, ren) {
				return false
			}
		}
		return true
	case *Br:
		b, ok := b.(*Br)
		if !ok || a.Label != b.Label || len(a.Args) != len(b.Args) {
			return false
		}
		if !equalExprRenamed(a.Cond, b.Cond, selfA, selfB, ren) {
			return false
		}
		for i := range a.Args {
			if !equalExprRenamed(a.Args[i], b.Args[i], selfA, selfB, ren) {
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

func equalDestRenamed(a, b Dest, ren *dedupRename) bool {
	an := destKey(a)
	bn := destKey(b)
	if an == "" && bn == "" {
		return true
	}
	// Defining assign of a temp/local not yet in Locals: bind on first sight.
	if an != "" && bn != "" {
		if !ren.localA[an] && !ren.localB[bn] {
			// Both unknown — treat as fresh temps and bind bijectively.
			if !ren.bind(an, bn) {
				return false
			}
			return true
		}
	}
	return ren.equalNames(an, bn)
}

func equalExprRenamed(a, b Expr, selfA, selfB string, ren *dedupRename) bool {
	if a == nil || b == nil {
		return a == b
	}
	switch a := a.(type) {
	case *Const:
		b, ok := b.(*Const)
		if !ok || a.Op != b.Op || a.I64 != b.I64 || a.Str != b.Str {
			return false
		}
		// Bit-compare floats so -0.0 and +0.0 stay distinct.
		return math.Float64bits(a.F64) == math.Float64bits(b.F64)
	case *Name:
		b, ok := b.(*Name)
		if !ok {
			return false
		}
		return ren.equalNames(nameKey(a), nameKey(b))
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
			if !equalExprRenamed(a.Args[i], b.Args[i], selfA, selfB, ren) {
				return false
			}
		}
		return true
	default:
		return false
	}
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
