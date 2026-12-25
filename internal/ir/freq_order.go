package ir

import "sort"

// OrderFuncsByCallFrequency reorders defined functions so the hottest call
// targets receive the lowest Wasm function indices (after imports). Imports
// and host-imported names are left for the codegen import phase; this only
// sorts mod.Funcs. Stable by name on ties.
//
// Call sites counted: OpCall and OpRefFunc. Exports / start get a boost so
// they stay relatively early.
func OrderFuncsByCallFrequency(mod *Module) {
	if mod == nil || len(mod.Funcs) < 2 {
		return
	}
	counts := map[string]int{}
	for _, f := range mod.Funcs {
		if f == nil || f.Body == nil {
			continue
		}
		countCalls(f.Body, counts)
	}
	for _, f := range mod.Funcs {
		if f == nil {
			continue
		}
		if f.Export != "" {
			counts[f.Name] += 1000
		}
	}
	sort.SliceStable(mod.Funcs, func(i, j int) bool {
		ci, cj := counts[mod.Funcs[i].Name], counts[mod.Funcs[j].Name]
		if ci != cj {
			return ci > cj
		}
		return mod.Funcs[i].Name < mod.Funcs[j].Name
	})
}

func countCalls(r Region, counts map[string]int) {
	if r == nil {
		return
	}
	switch s := r.(type) {
	case *Seq:
		for _, st := range s.Stmts {
			countCallsStmt(st, counts)
		}
	case *Block:
		countCalls(s.Body, counts)
	case *Loop:
		countCalls(s.Body, counts)
	case *If:
		countCallsExpr(s.Cond, counts)
		countCalls(s.Then, counts)
		countCalls(s.Else, counts)
	case *Try:
		countCalls(s.Body, counts)
		countCalls(s.Handler, counts)
	case *Switch:
		countCallsExpr(s.Tag, counts)
		for _, c := range s.Cases {
			countCalls(c.Body, counts)
		}
		countCalls(s.Default, counts)
	case *Dispatch:
		for _, a := range s.Arms {
			countCalls(a, counts)
		}
	}
}

func countCallsStmt(st Stmt, counts map[string]int) {
	switch s := st.(type) {
	case *ExprStmt:
		countCallsExpr(s.X, counts)
	case *Assign:
		countCallsExpr(s.Rhs, counts)
	case *Return:
		for _, e := range s.Results {
			countCallsExpr(e, counts)
		}
	case *Br:
		countCallsExpr(s.Cond, counts)
	case Region:
		countCalls(s, counts)
	}
}

func countCallsExpr(e Expr, counts map[string]int) {
	if e == nil {
		return
	}
	in, ok := e.(*Instr)
	if !ok {
		return
	}
	switch in.Op {
	case OpCall, OpRefFunc:
		if in.Func != "" {
			counts[in.Func]++
		}
	}
	for _, a := range in.Args {
		countCallsExpr(a, counts)
	}
}

// CountNamedTypeRefs tallies static uses of named heap types across func bodies
// and global inits (struct/array ops, ref casts, make.*, call_ref, …).
func CountNamedTypeRefs(mod *Module) map[string]int {
	counts := map[string]int{}
	if mod == nil {
		return counts
	}
	for _, f := range mod.Funcs {
		if f == nil || f.Body == nil {
			continue
		}
		countTypeRefsRegion(f.Body, counts)
	}
	for _, g := range mod.Globals {
		if g != nil && g.Init != nil {
			countTypeRefsExpr(g.Init, counts)
		}
	}
	return counts
}

// OrderGlobalsByReferenceFrequency reorders module globals so the most
// referenced names get lower Wasm indices. Globals referenced from another
// global's const initializer must appear earlier (topological constraint).
// Ties break by lexicographic global name.
func OrderGlobalsByReferenceFrequency(mod *Module) {
	if mod == nil || len(mod.Globals) < 2 {
		return
	}
	counts := map[string]int{}
	for _, f := range mod.Funcs {
		if f == nil || f.Body == nil {
			continue
		}
		countGlobalRefsRegion(f.Body, counts)
	}
	for _, g := range mod.Globals {
		if g != nil && g.Init != nil {
			countGlobalRefsExpr(g.Init, counts)
		}
	}

	names := make([]string, 0, len(mod.Globals))
	byName := map[string]*Global{}
	for _, g := range mod.Globals {
		if g == nil || g.Name == "" {
			continue
		}
		byName[g.Name] = g
		names = append(names, g.Name)
	}
	sort.Strings(names)

	deps := map[string][]string{}
	seenEdge := map[string]map[string]bool{}
	for _, name := range names {
		gl := byName[name]
		refs := globalGetsInInit(gl.Init)
		for _, to := range refs {
			if to == name || byName[to] == nil {
				continue
			}
			if seenEdge[name] == nil {
				seenEdge[name] = map[string]bool{}
			}
			if seenEdge[name][to] {
				continue
			}
			seenEdge[name][to] = true
			deps[name] = append(deps[name], to)
		}
		if _, ok := deps[name]; !ok {
			deps[name] = nil
		}
	}
	for _, tos := range deps {
		sort.Strings(tos)
	}

	// from depends on to → to must be emitted before from → edge to→from.
	edges := map[string][]string{}
	indeg := map[string]int{}
	for _, n := range names {
		indeg[n] = len(deps[n])
	}
	for from, tos := range deps {
		for _, to := range tos {
			edges[to] = append(edges[to], from)
		}
	}
	for _, tos := range edges {
		sort.Strings(tos)
	}

	var ready []string
	for _, n := range names {
		if indeg[n] == 0 {
			ready = append(ready, n)
		}
	}
	sortReadyGlobals := func(list []string) {
		sort.Slice(list, func(i, j int) bool {
			ci, cj := counts[list[i]], counts[list[j]]
			if ci != cj {
				return ci > cj
			}
			return list[i] < list[j]
		})
	}
	sortReadyGlobals(ready)

	var ordered []*Global
	seen := map[string]bool{}
	for len(ready) > 0 {
		n := ready[0]
		ready = ready[1:]
		if seen[n] {
			continue
		}
		seen[n] = true
		ordered = append(ordered, byName[n])
		var newly []string
		for _, succ := range edges[n] {
			indeg[succ]--
			if indeg[succ] == 0 {
				newly = append(newly, succ)
			}
		}
		if len(newly) > 0 {
			ready = append(ready, newly...)
			sortReadyGlobals(ready)
		}
	}
	var rest []string
	for _, n := range names {
		if !seen[n] {
			rest = append(rest, n)
		}
	}
	sort.Strings(rest)
	for _, n := range rest {
		ordered = append(ordered, byName[n])
	}
	placed := map[*Global]bool{}
	for _, g := range ordered {
		placed[g] = true
	}
	for _, g := range mod.Globals {
		if g != nil && !placed[g] {
			ordered = append(ordered, g)
		}
	}
	mod.Globals = ordered
}

func globalGetsInInit(e Expr) []string {
	seen := map[string]bool{}
	collectGlobalGetsInit(e, seen)
	out := make([]string, 0, len(seen))
	for g := range seen {
		out = append(out, g)
	}
	sort.Strings(out)
	return out
}

func collectGlobalGetsInit(e Expr, seen map[string]bool) {
	if e == nil {
		return
	}
	in, ok := e.(*Instr)
	if !ok {
		return
	}
	if in.Op == OpGlobalGet && in.Global != "" {
		seen[in.Global] = true
	}
	for _, a := range in.Args {
		collectGlobalGetsInit(a, seen)
	}
}

func countGlobalRefsRegion(r Region, counts map[string]int) {
	if r == nil {
		return
	}
	switch s := r.(type) {
	case *Seq:
		for _, st := range s.Stmts {
			countGlobalRefsStmt(st, counts)
		}
	case *Block:
		countGlobalRefsRegion(s.Body, counts)
	case *Loop:
		countGlobalRefsRegion(s.Body, counts)
	case *If:
		countGlobalRefsExpr(s.Cond, counts)
		countGlobalRefsRegion(s.Then, counts)
		countGlobalRefsRegion(s.Else, counts)
	case *Try:
		countGlobalRefsRegion(s.Body, counts)
		countGlobalRefsRegion(s.Handler, counts)
	case *Switch:
		countGlobalRefsExpr(s.Tag, counts)
		for _, c := range s.Cases {
			countGlobalRefsRegion(c.Body, counts)
		}
		countGlobalRefsRegion(s.Default, counts)
	case *Dispatch:
		for _, a := range s.Arms {
			countGlobalRefsRegion(a, counts)
		}
	}
}

func countGlobalRefsStmt(st Stmt, counts map[string]int) {
	switch s := st.(type) {
	case *ExprStmt:
		countGlobalRefsExpr(s.X, counts)
	case *Assign:
		countGlobalRefsExpr(s.Rhs, counts)
	case *Return:
		for _, e := range s.Results {
			countGlobalRefsExpr(e, counts)
		}
	case *Br:
		countGlobalRefsExpr(s.Cond, counts)
	case Region:
		countGlobalRefsRegion(s, counts)
	}
}

func countGlobalRefsExpr(e Expr, counts map[string]int) {
	if e == nil {
		return
	}
	in, ok := e.(*Instr)
	if !ok {
		return
	}
	switch in.Op {
	case OpGlobalGet, OpGlobalSet:
		if in.Global != "" {
			counts[in.Global]++
		}
	}
	for _, a := range in.Args {
		countGlobalRefsExpr(a, counts)
	}
}

func countTypeRefsRegion(r Region, counts map[string]int) {
	if r == nil {
		return
	}
	switch s := r.(type) {
	case *Seq:
		for _, st := range s.Stmts {
			countTypeRefsStmt(st, counts)
		}
	case *Block:
		countTypeRefsRegion(s.Body, counts)
	case *Loop:
		countTypeRefsRegion(s.Body, counts)
	case *If:
		countTypeRefsExpr(s.Cond, counts)
		countTypeRefsRegion(s.Then, counts)
		countTypeRefsRegion(s.Else, counts)
	case *Try:
		countTypeRefsRegion(s.Body, counts)
		countTypeRefsRegion(s.Handler, counts)
	case *Switch:
		countTypeRefsExpr(s.Tag, counts)
		for _, c := range s.Cases {
			countTypeRefsRegion(c.Body, counts)
		}
		countTypeRefsRegion(s.Default, counts)
	case *Dispatch:
		for _, a := range s.Arms {
			countTypeRefsRegion(a, counts)
		}
	}
}

func countTypeRefsStmt(st Stmt, counts map[string]int) {
	switch s := st.(type) {
	case *ExprStmt:
		countTypeRefsExpr(s.X, counts)
	case *Assign:
		countTypeRefsExpr(s.Rhs, counts)
	case *Return:
		for _, e := range s.Results {
			countTypeRefsExpr(e, counts)
		}
	case *Br:
		countTypeRefsExpr(s.Cond, counts)
	case Region:
		countTypeRefsRegion(s, counts)
	}
}

func countTypeRefsExpr(e Expr, counts map[string]int) {
	if e == nil {
		return
	}
	in, ok := e.(*Instr)
	if !ok {
		return
	}
	if countsTypeOp(in.Op) {
		bumpNamedType(in.Type, counts)
		bumpNamedType(in.Type2, counts)
	}
	for _, a := range in.Args {
		countTypeRefsExpr(a, counts)
	}
}

func countsTypeOp(op Op) bool {
	switch op {
	case OpRefNull, OpRefCast, OpRefTest, OpRefAsNonNull,
		OpStructNew, OpStructNewDefault, OpStructGet, OpStructGetS, OpStructGetU, OpStructSet,
		OpArrayNew, OpArrayNewDefault, OpArrayNewFixed, OpArrayNewData,
		OpArrayGet, OpArrayGetS, OpArrayGetU, OpArraySet, OpArrayLen, OpArrayCopy, OpArrayFill,
		OpMakeSlice, OpMapMake, OpChanMake, OpCallRef, OpBrOnCast, OpBrOnNull,
		OpIfaceMake, OpIfaceCall, OpIfaceAssert, OpLiteral:
		return true
	default:
		return false
	}
}

func bumpNamedType(t Type, counts map[string]int) {
	if t == nil {
		return
	}
	name := namedTypeString(t)
	if name != "" {
		counts[name]++
	}
}

func namedTypeString(t Type) string {
	switch t := t.(type) {
	case *TypeDef:
		return t.Name
	case *Ref:
		if t.Named != "" {
			return t.Named
		}
		if t.Func != nil {
			return t.Func.Name
		}
	}
	s := TypeString(t)
	if len(s) > 0 && s[0] == '$' {
		return s
	}
	return ""
}
