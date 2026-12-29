package ir

import "strings"

// PruneNoopCalls removes calls whose callee is a known no-op that discards
// its arguments. Today that is runtime.RegisterPoolCleanup (finalizer/GC-cycle
// pool cleanup is a no-op — decision 3), so the sync.poolCleanup closure and
// its body become unreachable for DCE.
func PruneNoopCalls(m *Module) {
	if m == nil {
		return
	}
	for _, f := range m.Funcs {
		if f.Body != nil {
			f.Body = pruneNoopRegion(f.Body)
		}
	}
}

func pruneNoopRegion(r Region) Region {
	if r == nil {
		return nil
	}
	switch r := r.(type) {
	case *Seq:
		out := make([]Stmt, 0, len(r.Stmts))
		for _, s := range r.Stmts {
			if es, ok := s.(*ExprStmt); ok && isNoopCall(es.X) {
				continue
			}
			if a, ok := s.(*Assign); ok && len(a.Lhs) == 0 && isNoopCall(a.Rhs) {
				continue
			}
			if reg, ok := s.(Region); ok {
				out = append(out, pruneNoopRegion(reg).(Stmt))
				continue
			}
			out = append(out, s)
		}
		r.Stmts = out
		return r
	case *Block:
		r.Body = pruneNoopRegion(r.Body)
		return r
	case *Loop:
		r.Body = pruneNoopRegion(r.Body)
		return r
	case *If:
		r.Then = pruneNoopRegion(r.Then)
		r.Else = pruneNoopRegion(r.Else)
		return r
	case *Switch:
		for i := range r.Cases {
			r.Cases[i].Body = pruneNoopRegion(r.Cases[i].Body)
		}
		r.Default = pruneNoopRegion(r.Default)
		return r
	case *Try:
		r.Body = pruneNoopRegion(r.Body)
		r.Handler = pruneNoopRegion(r.Handler)
		return r
	case *Dispatch:
		for i := range r.Arms {
			r.Arms[i] = pruneNoopRegion(r.Arms[i])
		}
		return r
	}
	return r
}

func isNoopCall(e Expr) bool {
	in, ok := e.(*Instr)
	if !ok || in.Op != OpCall {
		return false
	}
	switch in.Func {
	case "runtime.RegisterPoolCleanup", "runtime.registerPoolCleanup":
		return true
	}
	return false
}

// ScrubDeadGlobalStores deletes global.set to globals that are never read
// outside package inits (or only by scrubbed dead init code), then deletes
// pure assignments and fresh-local composite/map construction that only fed
// those stores. Call after reachability has marked read-globals, or use
// PruneDeadInits which computes the read set itself.
//
// Package inits eagerly build large const tables (strconv pow10Tab, math
// gamma coeffs, unicode RangeTables / Categories maps, …). After fmt
// type-case pruning — or when a program only touches a few unicode tables —
// those values are often write-only; scrubbing them is a major size win.
//
// Soundness: init-only global.gets that solely feed a dead global.set (e.g.
// boxing unicode.Adlam into a dead Categories map) do not keep that global
// live. Mutations of a dead fresh local (makemap + mapAssign, array.set /
// struct.set of a composite lit) are dropped only when they cannot panic or
// observe/mutate live state — see deadLocalMutation / deadAllocRHS.
func ScrubDeadGlobalStores(m *Module) {
	_ = scrubDeadGlobalStores(m)
}

// scrubDeadGlobalStores is the changing variant of ScrubDeadGlobalStores.
// It reports whether any package-init body or the global list was modified.
func scrubDeadGlobalStores(m *Module) bool {
	if m == nil {
		return false
	}
	// Non-init bodies and global Init expressions are never mutated inside
	// the scrub loop — only isPackageInit bodies are. Collect their gets
	// (and non-init get+set refs) once; each round unions that base with
	// gets from the current init bodies.
	baseRead := map[string]bool{}
	baseRefs := map[string]bool{}
	for _, f := range m.Funcs {
		if f == nil || f.Body == nil {
			continue
		}
		if isPackageInit(f.Name) {
			continue
		}
		collectGlobalGets(f.Body, baseRead)
		collectGlobalRefs(f.Body, baseRefs)
	}
	for _, g := range m.Globals {
		collectGlobalGetsExpr(g.Init, baseRead)
	}

	// Iterate: each round rebuilds the read set from the stable base plus
	// whatever global.gets remain in package inits after prior scrubbing.
	// Round 1 drops dead map global.sets and their local mapAssign chains;
	// round 2 then drops RangeTables that were only get'd as those map values.
	// Cross-init readers keep their globals live from round 1 (their gets are
	// still in the init body when the read set is collected).
	var lastRead map[string]bool
	lastUnchanged := false
	lastRoundDrop := false
	anyDrop := false
	for round := 0; round < 8; round++ {
		read := cloneBoolMap(baseRead)
		for _, f := range m.Funcs {
			if f == nil || f.Body == nil || !isPackageInit(f.Name) {
				continue
			}
			collectGlobalGets(f.Body, read)
		}
		// Round continuation still keys off top-level init stmt count —
		// same fixed-point as before (preserves scrubbing semantics).
		// anyDrop tracks nested drops too, for callers that skip a follow-up
		// PruneUnreachable when scrub reported no change.
		changed := false
		roundDrop := false
		for _, f := range m.Funcs {
			if f.Body == nil || !isPackageInit(f.Name) {
				continue
			}
			before := countInitStmts(f.Body)
			dropped := false
			f.Body = scrubRegionChanged(f.Body, read, &dropped)
			beforeLocals := append([]*Var(nil), f.Locals...)
			f.Locals = usedLocals(f)
			if dropped || localsDiffer(beforeLocals, f.Locals) {
				anyDrop = true
				roundDrop = true
			}
			if countInitStmts(f.Body) != before {
				changed = true
			}
		}
		lastRead = read
		lastUnchanged = !changed
		lastRoundDrop = roundDrop
		if !changed {
			break
		}
	}
	// Drop globals that are neither read nor still written outside scrubbed inits.
	// Reuse the final round's pre-scrub read set only when that round dropped
	// nothing (including nested stmts): then it equals base ∪ current init gets.
	// Nested-only drops leave lastRead as a stale superset — recompute.
	var read map[string]bool
	if lastUnchanged && lastRead != nil && !lastRoundDrop {
		read = lastRead
	} else {
		read = cloneBoolMap(baseRead)
		for _, f := range m.Funcs {
			if f == nil || f.Body == nil || !isPackageInit(f.Name) {
				continue
			}
			collectGlobalGets(f.Body, read)
		}
	}
	refs := cloneBoolMap(read)
	for k := range baseRefs {
		refs[k] = true
	}
	for _, f := range m.Funcs {
		if f == nil || f.Body == nil || !isPackageInit(f.Name) {
			continue
		}
		collectGlobalRefs(f.Body, refs) // get + set
	}
	gout := m.Globals[:0]
	for _, g := range m.Globals {
		if refs[g.Name] || read[g.Name] {
			gout = append(gout, g)
		}
	}
	globalsChanged := len(gout) != len(m.Globals)
	m.Globals = gout
	return anyDrop || globalsChanged
}

func localsDiffer(a, b []*Var) bool {
	if len(a) != len(b) {
		return true
	}
	for i := range a {
		if a[i] != b[i] {
			return true
		}
	}
	return false
}

func cloneBoolMap(m map[string]bool) map[string]bool {
	out := make(map[string]bool, len(m))
	for k, v := range m {
		if v {
			out[k] = true
		}
	}
	return out
}

func countInitStmts(r Region) int {
	if r == nil {
		return 0
	}
	seq, ok := r.(*Seq)
	if !ok {
		return 1
	}
	return len(seq.Stmts)
}

// collectGlobalRefs marks globals mentioned by global.get or global.set.
func collectGlobalRefs(r Region, refs map[string]bool) {
	if r == nil {
		return
	}
	switch r := r.(type) {
	case *Seq:
		for _, s := range r.Stmts {
			collectGlobalRefsStmt(s, refs)
		}
	case *Block:
		collectGlobalRefs(r.Body, refs)
	case *Loop:
		collectGlobalRefs(r.Body, refs)
	case *If:
		collectGlobalRefsExprAll(r.Cond, refs)
		collectGlobalRefs(r.Then, refs)
		collectGlobalRefs(r.Else, refs)
	case *Switch:
		collectGlobalRefsExprAll(r.Tag, refs)
		for _, c := range r.Cases {
			collectGlobalRefs(c.Body, refs)
		}
		collectGlobalRefs(r.Default, refs)
	case *Try:
		collectGlobalRefs(r.Body, refs)
		collectGlobalRefs(r.Handler, refs)
	case *Dispatch:
		for _, arm := range r.Arms {
			collectGlobalRefs(arm, refs)
		}
	}
}

func collectGlobalRefsStmt(s Stmt, refs map[string]bool) {
	switch s := s.(type) {
	case *ExprStmt:
		collectGlobalRefsExprAll(s.X, refs)
	case *Assign:
		collectGlobalRefsExprAll(s.Rhs, refs)
	case *Return:
		for _, e := range s.Results {
			collectGlobalRefsExprAll(e, refs)
		}
	case *Br:
		collectGlobalRefsExprAll(s.Cond, refs)
		for _, e := range s.Args {
			collectGlobalRefsExprAll(e, refs)
		}
	case Region:
		collectGlobalRefs(s, refs)
	}
}

func collectGlobalRefsExprAll(e Expr, refs map[string]bool) {
	if e == nil {
		return
	}
	in, ok := e.(*Instr)
	if !ok {
		return
	}
	if (in.Op == OpGlobalGet || in.Op == OpGlobalSet) && in.Global != "" {
		refs[in.Global] = true
	}
	for _, a := range in.Args {
		collectGlobalRefsExprAll(a, refs)
	}
}

func isPackageInit(name string) bool {
	// pkg.init.N or pkg.init
	if strings.HasSuffix(name, ".init") {
		return true
	}
	return strings.Contains(name, ".init.")
}

func collectGlobalGets(r Region, read map[string]bool) {
	if r == nil {
		return
	}
	switch r := r.(type) {
	case *Seq:
		for _, s := range r.Stmts {
			collectGlobalGetsStmt(s, read)
		}
	case *Block:
		collectGlobalGets(r.Body, read)
	case *Loop:
		collectGlobalGets(r.Body, read)
	case *If:
		collectGlobalGetsExpr(r.Cond, read)
		collectGlobalGets(r.Then, read)
		collectGlobalGets(r.Else, read)
	case *Switch:
		collectGlobalGetsExpr(r.Tag, read)
		for _, c := range r.Cases {
			collectGlobalGets(c.Body, read)
		}
		collectGlobalGets(r.Default, read)
	case *Try:
		collectGlobalGets(r.Body, read)
		collectGlobalGets(r.Handler, read)
	case *Dispatch:
		for _, arm := range r.Arms {
			collectGlobalGets(arm, read)
		}
	}
}

func collectGlobalGetsStmt(s Stmt, read map[string]bool) {
	switch s := s.(type) {
	case *ExprStmt:
		collectGlobalGetsExpr(s.X, read)
	case *Assign:
		collectGlobalGetsExpr(s.Rhs, read)
	case *Return:
		for _, e := range s.Results {
			collectGlobalGetsExpr(e, read)
		}
	case *Br:
		collectGlobalGetsExpr(s.Cond, read)
		for _, e := range s.Args {
			collectGlobalGetsExpr(e, read)
		}
	case Region:
		collectGlobalGets(s, read)
	}
}

func collectGlobalGetsExpr(e Expr, read map[string]bool) {
	if e == nil {
		return
	}
	switch e := e.(type) {
	case *Instr:
		if e.Op == OpGlobalGet && e.Global != "" {
			read[e.Global] = true
		}
		// Deliberately ignore OpGlobalSet — a write does not keep the global.
		for _, a := range e.Args {
			collectGlobalGetsExpr(a, read)
		}
	}
}

func scrubRegion(r Region, read map[string]bool) Region {
	return scrubRegionChanged(r, read, nil)
}

func scrubRegionChanged(r Region, read map[string]bool, dropped *bool) Region {
	return scrubRegionMode(r, read, false, dropped)
}

func scrubRegionMode(r Region, read map[string]bool, localsOnlyWithParentLive bool, dropped *bool) Region {
	if r == nil {
		return nil
	}
	switch r := r.(type) {
	case *Seq:
		return scrubSeq(r, read, localsOnlyWithParentLive, dropped)
	case *Block:
		r.Body = scrubRegionMode(r.Body, read, localsOnlyWithParentLive, dropped)
		return r
	case *Loop:
		r.Body = scrubRegionMode(r.Body, read, localsOnlyWithParentLive, dropped)
		return r
	case *If:
		r.Then = scrubRegionMode(r.Then, read, localsOnlyWithParentLive, dropped)
		r.Else = scrubRegionMode(r.Else, read, localsOnlyWithParentLive, dropped)
		return r
	case *Switch:
		for i := range r.Cases {
			r.Cases[i].Body = scrubRegionMode(r.Cases[i].Body, read, localsOnlyWithParentLive, dropped)
		}
		r.Default = scrubRegionMode(r.Default, read, localsOnlyWithParentLive, dropped)
		return r
	case *Try:
		r.Body = scrubRegionMode(r.Body, read, localsOnlyWithParentLive, dropped)
		r.Handler = scrubRegionMode(r.Handler, read, localsOnlyWithParentLive, dropped)
		return r
	case *Dispatch:
		for i := range r.Arms {
			r.Arms[i] = scrubRegionMode(r.Arms[i], read, localsOnlyWithParentLive, dropped)
		}
		return r
	}
	return r
}

// scrubSeq removes dead global.set and pure assigns whose results are unused.
// Uses a backward liveness pass over the flat statement list.
//
// Nested If/Block bodies are scrubbed for dead *globals* only when visited
// from a parent: local-assign DCE inside a branch must see live-outs from
// after the If (e.g. append's ncap assigned in Then, used after). Running
// full local DCE on Then/Else in isolation deleted those assigns and broke
// []string append (M9 os.Args).
func scrubSeq(seq *Seq, read map[string]bool, keepLocalAssigns bool, dropped *bool) *Seq {
	// Scrub nested regions for dead global.sets only (keep local assigns).
	for i, s := range seq.Stmts {
		switch s := s.(type) {
		case *Seq:
			// RuntimeOps wraps If preambles as nested Seq stmts; scrub inside.
			seq.Stmts[i] = scrubRegionMode(s, read, true, dropped)
			continue
		case *Block:
			s.Body = scrubRegionMode(s.Body, read, true, dropped)
		case *Loop:
			s.Body = scrubRegionMode(s.Body, read, true, dropped)
		case *If:
			s.Then = scrubRegionMode(s.Then, read, true, dropped)
			s.Else = scrubRegionMode(s.Else, read, true, dropped)
		case *Switch:
			for j := range s.Cases {
				s.Cases[j].Body = scrubRegionMode(s.Cases[j].Body, read, true, dropped)
			}
			s.Default = scrubRegionMode(s.Default, read, true, dropped)
		case *Try:
			s.Body = scrubRegionMode(s.Body, read, true, dropped)
			s.Handler = scrubRegionMode(s.Handler, read, true, dropped)
		case *Dispatch:
			for j := range s.Arms {
				s.Arms[j] = scrubRegionMode(s.Arms[j], read, true, dropped)
			}
		}
		seq.Stmts[i] = s
	}

	// Forward: single-assignment hashable iface locals (whole init including
	// nested if/for/switch/try) + exclusive non-escaping fresh makemap /
	// composite locals (see analyzeExclusiveFresh).
	hashable, _ := collectHashableLocals(seq)
	freshMaps, freshComposites := analyzeExclusiveFresh(seq, read)

	live := map[string]bool{}
	out := make([]Stmt, len(seq.Stmts))
	n := 0
	noteDrop := func() {
		if dropped != nil {
			*dropped = true
		}
	}
	for i := len(seq.Stmts) - 1; i >= 0; i-- {
		s := seq.Stmts[i]
		switch s := s.(type) {
		case *VarDef:
			// Keep all VarDefs here; usedLocals trims Func.Locals after.
			// Dropping a VarDef while an Assign to that var remains breaks codegen.
			out[n] = s
			n++
		case *Assign:
			if canDropDeadGlobalSet(s.Rhs, read) && len(s.Lhs) == 0 {
				// bare global.set as assign-without-lhs — drop (RHS pure)
				noteDrop()
				continue
			}
			if in, ok := s.Rhs.(*Instr); ok && in.Op == OpGlobalSet && !read[in.Global] {
				if canDropDeadGlobalSet(s.Rhs, read) {
					// Drop the store; do not mark RHS names live.
					noteDrop()
					continue
				}
				// Side-effecting / trapping value of a dead global.set must stay.
			}
			keep := false
			if len(s.Lhs) == 0 {
				// Side-effecting statement (call, store, …) — unless it only
				// mutates a dead fresh makemap local (mapAssign / …).
				// Nested regions (keepLocalAssigns) lack parent live-outs, so
				// never treat mutations as dead there — dropping struct.set /
				// array.set into a composite later stored in the parent left
				// nil map fields (json E2E: assignment to entry in nil map).
				if !keepLocalAssigns && deadLocalMutation(s.Rhs, live, hashable, freshMaps, freshComposites) {
					keep = false
				} else {
					keep = true
				}
			} else if keepLocalAssigns {
				// Nested branch: parent live-out not visible; keep local stores.
				keep = true
			} else {
				for _, d := range s.Lhs {
					if name := destKey(d); name != "" && live[name] {
						keep = true
						break
					}
				}
				if !keep {
					// Dead lhs: drop pure values and fresh allocations
					// (makemap, struct/array.new*, …). Keep real side effects.
					if exprHasSideEffects(s.Rhs) && !deadAllocRHS(s.Rhs) {
						keep = true
					}
				}
			}
			if !keep {
				noteDrop()
				continue
			}
			for _, d := range s.Lhs {
				if name := destKey(d); name != "" {
					delete(live, name) // redefined; prior value not needed above
				}
			}
			markExprNames(s.Rhs, live)
			collectGlobalGetsExpr(s.Rhs, read)
			out[n] = s
			n++
		case *ExprStmt:
			if canDropDeadGlobalSet(s.X, read) {
				noteDrop()
				continue
			}
			if !keepLocalAssigns && deadLocalMutation(s.X, live, hashable, freshMaps, freshComposites) {
				noteDrop()
				continue
			}
			markExprNames(s.X, live)
			collectGlobalGetsExpr(s.X, read)
			out[n] = s
			n++
		case *Return:
			for _, e := range s.Results {
				markExprNames(e, live)
				collectGlobalGetsExpr(e, read)
			}
			out[n] = s
			n++
		case *Br:
			markExprNames(s.Cond, live)
			collectGlobalGetsExpr(s.Cond, read)
			for _, e := range s.Args {
				markExprNames(e, live)
				collectGlobalGetsExpr(e, read)
			}
			out[n] = s
			n++
		case *Unreachable:
			out[n] = s
			n++
		default:
			// Nested region or unknown: keep and mark conservatively.
			markStmtNames(s, live)
			collectGlobalGetsStmt(s, read)
			out[n] = s
			n++
		}
	}
	// Reverse back to original order.
	stmts := make([]Stmt, n)
	for i := 0; i < n; i++ {
		stmts[i] = out[n-1-i]
	}
	seq.Stmts = stmts
	return seq
}

// canDropDeadGlobalSet reports a global.set to an unread global whose value
// args are pure (no calls, traps, or other side effects). A dead store of
// sideEffect() must keep the call (func init() { dead = sideEffect() }).
func canDropDeadGlobalSet(e Expr, read map[string]bool) bool {
	in, ok := e.(*Instr)
	if !ok || in.Op != OpGlobalSet || read[in.Global] {
		return false
	}
	for _, a := range in.Args {
		if exprHasSideEffects(a) || !initConstructionPure(a) {
			return false
		}
	}
	return true
}

func destKey(d Dest) string {
	if d.Var != nil {
		return d.Var.Name
	}
	if d.Temp != nil {
		return d.Temp.Name
	}
	return d.Name
}

func markExprNames(e Expr, live map[string]bool) {
	if e == nil {
		return
	}
	switch e := e.(type) {
	case *Name:
		if e.Var != nil {
			live[e.Var.Name] = true
		}
		if e.Temp != nil {
			live[e.Temp.Name] = true
		}
		if e.Raw != "" && e.Var == nil && e.Temp == nil {
			live[e.Raw] = true
		}
	case *Instr:
		for _, a := range e.Args {
			markExprNames(a, live)
		}
	}
}

func markStmtNames(s Stmt, live map[string]bool) {
	switch s := s.(type) {
	case *ExprStmt:
		markExprNames(s.X, live)
	case *Assign:
		markExprNames(s.Rhs, live)
	case *Return:
		for _, e := range s.Results {
			markExprNames(e, live)
		}
	case *Br:
		markExprNames(s.Cond, live)
		for _, e := range s.Args {
			markExprNames(e, live)
		}
	case *Seq:
		// RuntimeOps may nest Seq as a Stmt (If cond string-lit preamble).
		// Without this, locals used only inside that Seq look dead to init DCE
		// (crypto/internal/fips140 init string switch → bug257 validate error).
		markRegionNames(s, live)
	case *Block:
		markRegionNames(s.Body, live)
	case *Loop:
		markRegionNames(s.Body, live)
	case *If:
		markExprNames(s.Cond, live)
		markRegionNames(s.Then, live)
		markRegionNames(s.Else, live)
	case *Switch:
		markExprNames(s.Tag, live)
		for _, c := range s.Cases {
			markRegionNames(c.Body, live)
		}
		markRegionNames(s.Default, live)
	case *Try:
		markRegionNames(s.Body, live)
		markRegionNames(s.Handler, live)
	case *Dispatch:
		for _, arm := range s.Arms {
			markRegionNames(arm, live)
		}
	}
}

func markRegionNames(r Region, live map[string]bool) {
	if r == nil {
		return
	}
	if seq, ok := r.(*Seq); ok {
		for _, s := range seq.Stmts {
			markStmtNames(s, live)
		}
		return
	}
	markStmtNames(r, live)
}

// exprHasSideEffects reports whether e may observe or mutate state that
// scrubbing must preserve. Pure GC allocations and arithmetic are false.
func exprHasSideEffects(e Expr) bool {
	if e == nil {
		return false
	}
	in, ok := e.(*Instr)
	if !ok {
		return false
	}
	switch in.Op {
	case OpCall, OpCallRef, OpThrow, OpThrowRef,
		OpStructSet, OpArraySet, OpArrayCopy, OpArrayFill,
		OpGlobalSet, OpMemoryGrow, OpMemoryCopy, OpMemoryFill,
		OpPanic, OpDefer, OpGo:
		return true
	}
	for _, a := range in.Args {
		if exprHasSideEffects(a) {
			return true
		}
	}
	return false
}

// deadAllocRHS reports whether a side-effecting RHS is still safe to drop when
// its result is stored into a dead local. runtime.makemap only seeds a fresh
// map (and may bump fastrand); discarding an unread map is equivalent to never
// allocating it — same as gc eliminating an unused composite map literal.
func deadAllocRHS(e Expr) bool {
	in, ok := e.(*Instr)
	if !ok {
		return false
	}
	if in.Op == OpCall && in.Func == "runtime.makemap" {
		return true
	}
	return false
}

// deadLocalMutation reports whether e only mutates a freshly allocated map or
// exclusive composite local that is not live after this point — i.e. the
// composite-lit that only fed a scrubbed dead global.set. Locals that alias
// live globals via global.get, or that have been copied to another name
// (p := &x / p = x), are never considered fresh, so mutations that can reach
// a still-live object through another name are preserved (issue23017).
func deadLocalMutation(e Expr, live, hashable, freshMaps, freshComposites map[string]bool) bool {
	in, ok := e.(*Instr)
	if !ok {
		return false
	}
	switch in.Op {
	case OpCall:
		if in.Func != "runtime.mapAssign" || len(in.Args) < 3 {
			return false
		}
		if !isDeadFreshMap(in.Args[0], live, freshMaps) {
			return false
		}
		// Key/val must be pure; key must be a statically hashable iface so we
		// do not drop a would-be "hash of unhashable type" panic.
		if !initConstructionPure(in.Args[1]) || !initConstructionPure(in.Args[2]) {
			return false
		}
		return exprHashableKey(in.Args[1], hashable)
	case OpArraySet:
		if len(in.Args) < 3 || !isDeadFreshComposite(in.Args[0], live, freshComposites) {
			return false
		}
		// Const index only — composite-lit fills; avoids dropping OOB panics.
		if !exprIsI32Const(in.Args[1]) {
			return false
		}
		return initConstructionPure(in.Args[2])
	case OpStructSet:
		if len(in.Args) < 2 || !isDeadFreshComposite(in.Args[0], live, freshComposites) {
			return false
		}
		return initConstructionPure(in.Args[1])
	}
	return false
}

func isDeadFreshMap(e Expr, live, freshMaps map[string]bool) bool {
	n, ok := e.(*Name)
	if !ok {
		return false
	}
	name := nameKey(n)
	return name != "" && !live[name] && freshMaps[name]
}

func isDeadFreshComposite(e Expr, live, freshComposites map[string]bool) bool {
	n, ok := e.(*Name)
	if !ok {
		return false
	}
	name := nameKey(n)
	return name != "" && !live[name] && freshComposites[name]
}

func isFreshCompositeAlloc(e Expr) bool {
	in, ok := e.(*Instr)
	if !ok {
		return false
	}
	switch in.Op {
	case OpStructNew, OpStructNewDefault,
		OpArrayNew, OpArrayNewDefault, OpArrayNewFixed, OpArrayNewData:
		return true
	}
	return false
}

func isMakemapCall(e Expr) bool {
	in, ok := e.(*Instr)
	return ok && in.Op == OpCall && in.Func == "runtime.makemap"
}

// exclusiveFreshKind classifies a single-assignment alloc local.
const (
	freshKindNone = iota
	freshKindMap
	freshKindComposite
)

// analyzeExclusiveFresh finds locals that are assigned exactly once from
// makemap / struct·array.new* and whose every use is only as the mutation
// target of mapAssign / struct.set / array.set, or as the value of a
// droppable dead global.set. Any other appearance (live global.set, call
// arg, copy, struct/array element, return, …) disqualifies the local —
// required so `live = s; s.X = 42` and `live = m; m[k] = v` keep mutations.
func analyzeExclusiveFresh(seq *Seq, read map[string]bool) (freshMaps, freshComposites map[string]bool) {
	freshMaps = map[string]bool{}
	freshComposites = map[string]bool{}
	if seq == nil {
		return freshMaps, freshComposites
	}
	type cand struct {
		assigns int
		kind    int
		bad     bool
	}
	cands := map[string]*cand{}
	noteDef := func(name string, rhs Expr) {
		if name == "" {
			return
		}
		c := cands[name]
		if c == nil {
			c = &cand{}
			cands[name] = c
		}
		c.assigns++
		if c.assigns > 1 {
			c.bad = true
			c.kind = freshKindNone
			return
		}
		switch {
		case isMakemapCall(rhs):
			c.kind = freshKindMap
		case isFreshCompositeAlloc(rhs):
			c.kind = freshKindComposite
		default:
			c.kind = freshKindNone
			c.bad = true
		}
	}
	var walkStmt func(Stmt)
	var walkRegion func(Region)
	var walkExprUses func(Expr, func(string))
	walkExprUses = func(e Expr, use func(string)) {
		if e == nil {
			return
		}
		switch e := e.(type) {
		case *Name:
			if n := nameKey(e); n != "" {
				use(n)
			}
		case *Instr:
			for _, a := range e.Args {
				walkExprUses(a, use)
			}
		}
	}
	markBad := func(name string) {
		if name == "" {
			return
		}
		c := cands[name]
		if c == nil {
			c = &cand{bad: true}
			cands[name] = c
			return
		}
		c.bad = true
	}
	// allowedTargetUse: name appears only as mutation target (map/struct/array set).
	// allowedDeadStoreValue: name is value of global.set to unread global.
	classifyInstrUses := func(in *Instr) {
		if in == nil {
			return
		}
		switch {
		case in.Op == OpCall && in.Func == "runtime.mapAssign" && len(in.Args) >= 1:
			// Arg0 (map) is an allowed target use; other args are ordinary uses.
			for i, a := range in.Args {
				if i == 0 {
					continue
				}
				walkExprUses(a, markBad)
			}
			// Arg0: only OK if this local is a map candidate; recorded later as
			// allowed when we finalize — do not markBad.
		case in.Op == OpStructSet || in.Op == OpArraySet:
			for i, a := range in.Args {
				if i == 0 {
					continue
				}
				walkExprUses(a, markBad)
			}
		case in.Op == OpGlobalSet:
			if in.Global != "" && !read[in.Global] && canDropDeadGlobalSet(in, read) {
				// Value args of a droppable dead store are allowed uses.
				return
			}
			// Live (or impure) global.set: every name in args escapes.
			for _, a := range in.Args {
				walkExprUses(a, markBad)
			}
		default:
			walkExprUses(in, markBad)
		}
	}
	walkStmt = func(s Stmt) {
		switch s := s.(type) {
		case *Assign:
			if len(s.Lhs) == 1 {
				noteDef(destKey(s.Lhs[0]), s.Rhs)
			} else {
				for _, d := range s.Lhs {
					// Multi-assign: treat as disqualifying redef for exclusivity.
					if n := destKey(d); n != "" {
						c := cands[n]
						if c == nil {
							c = &cand{}
							cands[n] = c
						}
						c.assigns++
						c.bad = true
					}
				}
			}
			if in, ok := s.Rhs.(*Instr); ok {
				classifyInstrUses(in)
			} else {
				walkExprUses(s.Rhs, markBad)
			}
		case *ExprStmt:
			if in, ok := s.X.(*Instr); ok {
				classifyInstrUses(in)
			} else {
				walkExprUses(s.X, markBad)
			}
		case *Return:
			for _, e := range s.Results {
				walkExprUses(e, markBad)
			}
		case *Br:
			walkExprUses(s.Cond, markBad)
			for _, e := range s.Args {
				walkExprUses(e, markBad)
			}
		case *VarDef, *Unreachable:
			// no uses
		case Region:
			walkRegion(s)
		default:
			// Unknown stmt: mark every name mentioned as escaped.
			mentioned := map[string]bool{}
			markStmtNames(s, mentioned)
			for n := range mentioned {
				markBad(n)
			}
		}
	}
	walkRegion = func(r Region) {
		if r == nil {
			return
		}
		switch r := r.(type) {
		case *Seq:
			for _, s := range r.Stmts {
				walkStmt(s)
			}
		case *Block:
			walkRegion(r.Body)
		case *Loop:
			walkRegion(r.Body)
		case *If:
			walkExprUses(r.Cond, markBad)
			walkRegion(r.Then)
			walkRegion(r.Else)
		case *Switch:
			walkExprUses(r.Tag, markBad)
			for _, c := range r.Cases {
				walkRegion(c.Body)
			}
			walkRegion(r.Default)
		case *Try:
			walkRegion(r.Body)
			walkRegion(r.Handler)
		case *Dispatch:
			for _, arm := range r.Arms {
				walkRegion(arm)
			}
		}
	}
	walkRegion(seq)

	for name, c := range cands {
		if c.bad || c.assigns != 1 {
			continue
		}
		switch c.kind {
		case freshKindMap:
			freshMaps[name] = true
		case freshKindComposite:
			freshComposites[name] = true
		}
	}
	return freshMaps, freshComposites
}

// collectHashableLocals walks an entire init body (including nested If / Loop /
// Block / Switch / Try / Dispatch) and returns locals that are assigned exactly
// once to a statically hashable iface/itab. A reassignment anywhere — even
// inside `if flag { k = []int{1} }` — disqualifies the name so mapAssign DCE
// cannot drop a would-be "hash of unhashable type" panic.
func collectHashableLocals(seq *Seq) (hashable, itabOf map[string]bool) {
	hashable = map[string]bool{}
	itabOf = map[string]bool{}
	if seq == nil {
		return hashable, itabOf
	}
	type info struct {
		assigns int
		rhs     Expr // RHS of the sole assignment, if assigns==1
	}
	infos := map[string]*info{}
	noteAssign := func(name string, rhs Expr) {
		if name == "" {
			return
		}
		inf := infos[name]
		if inf == nil {
			inf = &info{}
			infos[name] = inf
		}
		inf.assigns++
		if inf.assigns == 1 {
			inf.rhs = rhs
		} else {
			inf.rhs = nil
		}
	}
	var walkStmt func(Stmt)
	var walkRegion func(Region)
	walkStmt = func(s Stmt) {
		switch s := s.(type) {
		case *Assign:
			if len(s.Lhs) == 1 {
				noteAssign(destKey(s.Lhs[0]), s.Rhs)
			} else {
				for _, d := range s.Lhs {
					// Multi-assign counts as a write; disqualify exclusivity.
					noteAssign(destKey(d), nil)
				}
			}
		case *Seq:
			walkRegion(s)
		case *Block:
			walkRegion(s.Body)
		case *Loop:
			walkRegion(s.Body)
		case *If:
			walkRegion(s.Then)
			walkRegion(s.Else)
		case *Switch:
			for _, c := range s.Cases {
				walkRegion(c.Body)
			}
			walkRegion(s.Default)
		case *Try:
			walkRegion(s.Body)
			walkRegion(s.Handler)
		case *Dispatch:
			for _, arm := range s.Arms {
				walkRegion(arm)
			}
		case Region:
			walkRegion(s)
		}
	}
	walkRegion = func(r Region) {
		if r == nil {
			return
		}
		if seq, ok := r.(*Seq); ok {
			for _, s := range seq.Stmts {
				walkStmt(s)
			}
			return
		}
		walkStmt(r)
	}
	walkRegion(seq)

	// Fixpoint: only sole assignments may gain hashable/itab proofs; copies of
	// already-proven locals and iface/itab constructions propagate.
	changed := true
	for changed {
		changed = false
		for name, inf := range infos {
			if inf.assigns != 1 || inf.rhs == nil {
				continue
			}
			if !itabOf[name] && exprHashableItab(inf.rhs, itabOf) {
				itabOf[name] = true
				changed = true
			}
			if !hashable[name] && (exprHashableKey(inf.rhs, hashable) || ifaceNewWithHashableItab(inf.rhs, itabOf)) {
				hashable[name] = true
				changed = true
			}
		}
	}
	return hashable, itabOf
}

func ifaceNewWithHashableItab(e Expr, itabOf map[string]bool) bool {
	in, ok := e.(*Instr)
	if !ok || in.Op != OpStructNew || len(in.Args) < 1 {
		return false
	}
	r, ok := in.Type.(*Ref)
	if !ok || !strings.Contains(r.Named, "iface") {
		return false
	}
	return exprHashableItab(in.Args[0], itabOf)
}

func isDeadLocalName(e Expr, live map[string]bool) bool {
	n, ok := e.(*Name)
	if !ok {
		return false
	}
	name := nameKey(n)
	return name != "" && !live[name]
}

func exprIsI32Const(e Expr) bool {
	c, ok := e.(*Const)
	return ok && c.Op == OpI32Const
}

// initConstructionPure reports expressions safe to drop with a dead sink:
// no calls, traps, or live-state writes. global.get is allowed (read-only);
// the scrub pass separately decides whether that global stays live.
func initConstructionPure(e Expr) bool {
	if e == nil {
		return true
	}
	switch e := e.(type) {
	case *Const, *Name:
		return true
	case *Instr:
		switch e.Op {
		case OpCall, OpCallRef, OpThrow, OpThrowRef,
			OpStructSet, OpArraySet, OpArrayCopy, OpArrayFill,
			OpGlobalSet, OpMemoryGrow, OpMemoryCopy, OpMemoryFill,
			OpPanic, OpDefer, OpGo,
			OpI32DivS, OpI32DivU, OpI32RemS, OpI32RemU,
			OpI64DivS, OpI64DivU, OpI64RemS, OpI64RemU,
			OpArrayGet, OpArrayGetU, OpArrayGetS,
			OpStructGet, OpStructGetU, OpStructGetS,
			// ref.cast / ref.as_non_null can trap — never treat as pure.
			OpRefCast, OpRefAsNonNull:
			return false
		case OpGlobalGet, OpRefNull, OpRefFunc,
			OpRefIsNull, OpRefEq,
			OpStructNew, OpStructNewDefault,
			OpArrayNew, OpArrayNewDefault, OpArrayNewFixed, OpArrayNewData,
			OpStringLit,
			OpI32Const, OpI64Const, OpF32Const, OpF64Const,
			OpI32Add, OpI32Sub, OpI32Mul, OpI32And, OpI32Or, OpI32Xor,
			OpI32Shl, OpI32ShrS, OpI32ShrU, OpI32Rotl, OpI32Rotr,
			OpI32Eqz, OpI32Eq, OpI32Ne, OpI32LtS, OpI32LtU, OpI32GtS, OpI32GtU,
			OpI32LeS, OpI32LeU, OpI32GeS, OpI32GeU,
			OpI64Add, OpI64Sub, OpI64Mul, OpI64And, OpI64Or, OpI64Xor,
			OpI64Shl, OpI64ShrS, OpI64ShrU,
			OpI64Eqz, OpI64Eq, OpI64Ne,
			OpI32WrapI64, OpI64ExtendI32S, OpI64ExtendI32U,
			OpF32Add, OpF32Sub, OpF32Mul, OpF64Add, OpF64Sub, OpF64Mul:
			// ok
		default:
			// Unknown / potentially trapping — keep.
			return false
		}
		for _, a := range e.Args {
			if !initConstructionPure(a) {
				return false
			}
		}
		return true
	default:
		return false
	}
}

func exprHashableKey(e Expr, hashableLocals map[string]bool) bool {
	switch e := e.(type) {
	case *Name:
		if hashableLocals == nil {
			return false
		}
		name := nameKey(e)
		return name != "" && hashableLocals[name]
	case *Instr:
		// struct.new $go.iface itab, data — itab often global.get of $go.itab.*
		if e.Op == OpStructNew && len(e.Args) >= 1 {
			if r, ok := e.Type.(*Ref); ok && strings.Contains(r.Named, "iface") {
				return exprHashableItab(e.Args[0], hashableLocals)
			}
		}
		if e.Op == OpRefCast {
			for _, a := range e.Args {
				if exprHashableKey(a, hashableLocals) {
					return true
				}
			}
		}
	}
	return false
}

func exprHashableItab(e Expr, hashableLocals map[string]bool) bool {
	switch e := e.(type) {
	case *Name:
		if hashableLocals == nil {
			return false
		}
		name := nameKey(e)
		return name != "" && hashableLocals[name]
	case *Instr:
		if e.Op == OpGlobalGet {
			return itabGlobalHashable(e.Global)
		}
		if e.Op == OpRefCast && len(e.Args) == 1 {
			return exprHashableItab(e.Args[0], hashableLocals)
		}
	}
	return false
}

// itabGlobalHashable reports whether an itab global name denotes a dynamic
// type that mapKeyHash always accepts without panicking.
func itabGlobalHashable(g string) bool {
	const mark = ".@."
	i := strings.LastIndex(g, mark)
	if i < 0 || !strings.Contains(g, "itab") {
		return false
	}
	typ := g[i+len(mark):]
	switch typ {
	case "string", "bool",
		"int", "int8", "int16", "int32", "int64",
		"uint", "uint8", "uint16", "uint32", "uint64", "uintptr",
		"float32", "float64", "complex64", "complex128",
		"byte", "rune":
		return true
	}
	// Pointers (including *T) are always comparable / hashable.
	return strings.HasPrefix(typ, "*")
}

func usedLocals(f *Func) []*Var {
	if f == nil || len(f.Locals) == 0 {
		return f.Locals
	}
	used := map[string]bool{}
	markRegionNames(f.Body, used)
	for _, p := range f.Params {
		if p != nil {
			used[p.Name] = true // params stay even if unread
		}
	}
	out := f.Locals[:0]
	for _, v := range f.Locals {
		if v != nil && used[v.Name] {
			out = append(out, v)
		}
	}
	return out
}

// PruneUnusedData drops passive data segments not referenced by array.new_data.
func PruneUnusedData(m *Module) {
	if m == nil || len(m.Data) == 0 {
		return
	}
	used := map[string]bool{}
	markData := func(e Expr) {
		walkDataRefs(e, used)
	}
	for _, f := range m.Funcs {
		walkDataRegion(f.Body, used)
	}
	for _, g := range m.Globals {
		markData(g.Init)
	}
	out := m.Data[:0]
	for _, d := range m.Data {
		if used[d.Name] {
			out = append(out, d)
		}
	}
	m.Data = out
}

func walkDataRegion(r Region, used map[string]bool) {
	if r == nil {
		return
	}
	switch r := r.(type) {
	case *Seq:
		for _, s := range r.Stmts {
			walkDataStmt(s, used)
		}
	case *Block:
		walkDataRegion(r.Body, used)
	case *Loop:
		walkDataRegion(r.Body, used)
	case *If:
		walkDataRefs(r.Cond, used)
		walkDataRegion(r.Then, used)
		walkDataRegion(r.Else, used)
	case *Switch:
		walkDataRefs(r.Tag, used)
		for _, c := range r.Cases {
			walkDataRegion(c.Body, used)
		}
		walkDataRegion(r.Default, used)
	case *Try:
		walkDataRegion(r.Body, used)
		walkDataRegion(r.Handler, used)
	case *Dispatch:
		for _, arm := range r.Arms {
			walkDataRegion(arm, used)
		}
	}
}

func walkDataStmt(s Stmt, used map[string]bool) {
	switch s := s.(type) {
	case *ExprStmt:
		walkDataRefs(s.X, used)
	case *Assign:
		walkDataRefs(s.Rhs, used)
	case *Return:
		for _, e := range s.Results {
			walkDataRefs(e, used)
		}
	case *Br:
		walkDataRefs(s.Cond, used)
		for _, e := range s.Args {
			walkDataRefs(e, used)
		}
	case Region:
		walkDataRegion(s, used)
	}
}

func walkDataRefs(e Expr, used map[string]bool) {
	if e == nil {
		return
	}
	in, ok := e.(*Instr)
	if !ok {
		return
	}
	if in.Op == OpArrayNewData && in.Data != "" {
		used[in.Data] = true
	}
	for _, a := range in.Args {
		walkDataRefs(a, used)
	}
}

// PruneEmptyInits removes call sites in main.run for init functions whose
// body is only a return (after scrubbing). The init funcs themselves are
// dropped by a subsequent PruneUnreachable.
func PruneEmptyInits(m *Module) {
	_ = pruneEmptyInits(m)
}

// pruneEmptyInits is the changing variant of PruneEmptyInits.
func pruneEmptyInits(m *Module) bool {
	if m == nil {
		return false
	}
	empty := map[string]bool{}
	for _, f := range m.Funcs {
		if strings.Contains(f.Name, ".init.") && isEmptyInit(f) {
			empty[f.Name] = true
		}
	}
	if len(empty) == 0 {
		return false
	}
	run := m.LookupExport("run")
	if run == nil || run.Body == nil {
		return false
	}
	changed := false
	run.Body = dropEmptyInitCallsChanged(run.Body, empty, &changed)
	return changed
}

// dropArgsPure reports whether every operand of a drop is a constant or a
// local/temp name (non-trapping, no side effects). Calls, div, field/index
// loads, and other ops keep the enclosing init live.
func dropArgsPure(in *Instr) bool {
	if in == nil {
		return false
	}
	for _, a := range in.Args {
		if !exprPureNonTrapping(a) {
			return false
		}
	}
	return true
}

func exprPureNonTrapping(e Expr) bool {
	switch e := e.(type) {
	case *Const:
		return true
	case *Name:
		return true
	case *Instr:
		// Lowering emits string.lit as *Instr rather than *Const.
		if e.Op == OpStringLit {
			return true
		}
		return false
	default:
		return false
	}
}

func isEmptyInit(f *Func) bool {
	if f == nil || f.Body == nil {
		return false
	}
	seq, ok := f.Body.(*Seq)
	if !ok {
		return false
	}
	for _, s := range seq.Stmts {
		switch s := s.(type) {
		case *Return:
			continue
		case *VarDef:
			continue
		case *ExprStmt:
			// Scrubbed write-only stores leave `drop` of a pure value; treat
			// those as empty. `_ = sideEffect()` also lowers to drop(call),
			// which must keep the init live.
			if in, ok := s.X.(*Instr); ok && in.Op == OpDrop && dropArgsPure(in) {
				continue
			}
			return false
		default:
			return false
		}
	}
	return true
}

func dropEmptyInitCalls(r Region, empty map[string]bool) Region {
	changed := false
	return dropEmptyInitCallsChanged(r, empty, &changed)
}

func dropEmptyInitCallsChanged(r Region, empty map[string]bool, changed *bool) Region {
	seq, ok := r.(*Seq)
	if !ok {
		// EH-wrapped run: walk into try body.
		switch r := r.(type) {
		case *Try:
			r.Body = dropEmptyInitCallsChanged(r.Body, empty, changed)
			return r
		case *Block:
			r.Body = dropEmptyInitCallsChanged(r.Body, empty, changed)
			return r
		}
		return r
	}
	out := seq.Stmts[:0]
	for _, s := range seq.Stmts {
		if es, ok := s.(*ExprStmt); ok {
			if in, ok := es.X.(*Instr); ok && in.Op == OpCall && empty[in.Func] {
				if changed != nil {
					*changed = true
				}
				continue
			}
		}
		out = append(out, s)
	}
	seq.Stmts = out
	return seq
}

// PruneDeadInits is the combined post-DCE cleanup: scrub write-only globals,
// drop unused data, drop empty package inits from main.run. Call after
// PruneUnreachable (or after PruneDeadFmtTypeCases + a reachability pass).
func PruneDeadInits(m *Module) {
	_ = scrubDeadGlobalStores(m)
	PruneUnusedData(m)
	_ = pruneEmptyInits(m)
}
