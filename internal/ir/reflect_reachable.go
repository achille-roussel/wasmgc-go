package ir

import (
	"strings"
)

// Round 11: ReflectReachable is the closed-world set of concrete types whose
// reflect.Type / reflect.Value can be observed at runtime. It is NOT every
// Instantiated type: time.Now() Instantiates time.Time without exposing it to
// any/reflect/json, and internal json maps Instantiated as values likewise
// stay out unless they escape into any/reflect.
//
// Seeding (no stdlib package-name hacks):
//  1. Concrete T boxed into any ($go.itab.any.@.T), excluding typed-nils
//  2. Concrete T whose non-any itab is passed to an any-sink (fmt / reflect.ValueOf
//     / TypeOf / panic) — ...any keeps the original itab
//  3. Escaped TypeFor[T] → T and *T
//  4. Inspected TypeFor[T] (NumField/Field/Name/String/Kind/…) → T
//  5. Structural closure (fields, elems, keys, params) — all fields, exported
//     or not; bufferish []uint8 fields of stdlib parents are kept for metadata
//     but do not pin makeBytesArshaler (see hasReflectUint8Elem)

// ifaceKeyFromItab extracts the interface type key from $go.itab.IFACE.@.CONC.
func ifaceKeyFromItab(global string) string {
	rest := strings.TrimPrefix(global, "$go.itab.")
	if i := strings.Index(rest, ".@."); i >= 0 {
		return rest[:i]
	}
	if i := strings.Index(rest, "@"); i >= 0 {
		return rest[:i]
	}
	return ""
}

func ifaceIsAny(iface string) bool {
	switch iface {
	case "", "any", "interface{}", "interface":
		return true
	}
	return false
}

// analyzeIfaceCanReachAny returns interface keys whose values can flow into
// any. Starts with any; adds I when a value of I is widened/asserted toward
// any, passed to an any-sink, returned into an any-consuming caller, or passed
// as an argument whose callee parameter itself reaches any. Tracks iface keys
// on params, locals, and package globals so I → J → any across //go:noinline
// calls and package-level vars is visible. Channel receives, slice/map loads,
// and similar sites resolve iface identity from static TypeKeys on IR instrs.
// When a widening to any cannot resolve the source iface key in app/test code,
// all non-empty interfaces from module itabs are marked (fail-safe).
func analyzeIfaceCanReachAny(m *Module, liveFn map[string]bool, scanAll bool) map[string]bool {
	can := map[string]bool{"any": true, "interface{}": true}
	if m == nil {
		return can
	}
	live := func(name string) bool {
		if name == "" {
			return false
		}
		if strings.HasPrefix(name, "reflect.TypeFor$") || isReflectTypeTableFunc(name) {
			return false
		}
		if scanAll || liveFn == nil {
			return true
		}
		return liveFn[name]
	}
	// paramAny[f][i]: parameter i of f can flow into any.
	// resultAny[f]: some caller consumes f's result as any.
	paramAny := map[string][]bool{}
	resultAny := map[string]bool{}
	for _, f := range m.Funcs {
		if f == nil {
			continue
		}
		paramAny[f.Name] = make([]bool, len(f.Params))
	}

	globalIface := ifaceKeysHeldByGlobals(m)
	allIfaces := nonEmptyIfaceKeysFromItabs(m)
	testPkgs := packagesWithGoTests(m)
	failSafe := false

	type fnInfo struct {
		f       *Func
		holders map[string]map[string]bool
		params  map[string]int
		copies  map[string][]int
		app     bool
	}
	var infos []fnInfo
	infoIdx := map[string]int{} // func name → index in infos
	for _, f := range m.Funcs {
		if f == nil || f.Body == nil || !live(f.Name) {
			continue
		}
		params := paramNameIndex(f)
		infoIdx[f.Name] = len(infos)
		infos = append(infos, fnInfo{
			f:       f,
			holders: ifaceLocalHolders(f, globalIface),
			params:  params,
			copies:  namesCopiedFromParams(f.Body, params),
			app:     allowIfaceFailSafe(f.Name, testPkgs),
		})
	}

	// Reverse call graph: callers[callee] → info indices that OpCall callee.
	// Used to dirty-enqueue callers when paramAny[callee] gains a bit.
	callers := map[string][]int{}
	callerSeen := map[string]map[int]bool{}
	// assertDst[iface] → info indices with OpIfaceAssert to iface (non-any).
	// Dirty-enqueued when can[iface] flips true.
	assertDst := map[string][]int{}
	assertSeen := map[string]map[int]bool{}
	for i, info := range infos {
		walkRegionVals(info.f.Body, func(e Expr) {
			in, ok := e.(*Instr)
			if !ok {
				return
			}
			switch in.Op {
			case OpCall:
				if in.Func == "" {
					return
				}
				seen := callerSeen[in.Func]
				if seen == nil {
					seen = map[int]bool{}
					callerSeen[in.Func] = seen
				}
				if seen[i] {
					return
				}
				seen[i] = true
				callers[in.Func] = append(callers[in.Func], i)
			case OpIfaceAssert:
				dst := strings.TrimPrefix(in.Global, "$go.type.")
				if dst == "" {
					dst = in.Str
				}
				if dst == "" || ifaceIsAny(dst) {
					return
				}
				seen := assertSeen[dst]
				if seen == nil {
					seen = map[int]bool{}
					assertSeen[dst] = seen
				}
				if seen[i] {
					return
				}
				seen[i] = true
				assertDst[dst] = append(assertDst[dst], i)
			}
		})
	}

	// Dirty-function worklist: seed with every info, then only re-process
	// infos whose cross-function inputs (paramAny / resultAny / can) changed.
	// Sets only grow, so the queue drains at the unique least fixed point —
	// the same result the old "16 full rounds" loop converged to in practice.
	dirty := make([]bool, len(infos))
	var q []int
	enqueue := func(i int) {
		if i < 0 || i >= len(infos) || dirty[i] {
			return
		}
		dirty[i] = true
		q = append(q, i)
	}
	for i := range infos {
		enqueue(i)
	}

	markParam := func(fn string, pi int) {
		bits := paramAny[fn]
		if pi < 0 || pi >= len(bits) || bits[pi] {
			return
		}
		bits[pi] = true
		for _, ci := range callers[fn] {
			enqueue(ci)
		}
	}
	markResult := func(fn string) {
		if fn == "" || resultAny[fn] {
			return
		}
		resultAny[fn] = true
		if i, ok := infoIdx[fn]; ok {
			enqueue(i)
		}
	}
	markCan := func(iface string) {
		if iface == "" || ifaceIsAny(iface) || can[iface] {
			return
		}
		can[iface] = true
		for _, ai := range assertDst[iface] {
			enqueue(ai)
		}
	}

	for len(q) > 0 {
		i := q[0]
		q = q[1:]
		dirty[i] = false

		info := infos[i]
		f := info.f
		consumed := namesConsumedAsAny(f, paramAny, resultAny)

		// allowFailSafe: unresolved iface→any (not error→panic) in app code.
		consumeAny := func(e Expr, allowFailSafe bool) {
			keys := ifaceKeysHeld(e, info.holders, globalIface)
			if len(keys) == 0 {
				if allowFailSafe && info.app && exprMayHoldIface(e) {
					failSafe = true
				}
				return
			}
			for iface := range keys {
				markCan(iface)
			}
		}
		markParamsOf := func(e Expr) {
			for _, pi := range paramIndexesHeldCached(e, info.params, info.copies) {
				markParam(f.Name, pi)
			}
		}

		walkRegionStmts(f.Body, func(s Stmt) {
			if ret, ok := s.(*Return); ok && resultAny[f.Name] {
				for _, e := range ret.Results {
					consumeAny(e, true)
					markParamsOf(e)
				}
			}
			as, ok := s.(*Assign)
			if !ok || as.Rhs == nil {
				return
			}
			in, ok := as.Rhs.(*Instr)
			if !ok {
				return
			}
			switch in.Op {
			case OpCall:
				if resultAny[in.Func] || isAnySinkCall(in.Func) {
					return
				}
				for _, d := range as.Lhs {
					if consumed[destKey(d)] {
						markResult(in.Func)
						return
					}
				}
			case OpCallRef:
				// Closure call_ref whose result flows into any: markResult
				// every RefFunc packed into closures in this function so
				// their returns (capture cell TypeKeys) are consumeAny'd.
				for _, d := range as.Lhs {
					if !consumed[destKey(d)] {
						continue
					}
					for _, name := range refFuncsInRegion(f.Body) {
						markResult(name)
					}
					return
				}
			}
		})

		walkRegionVals(f.Body, func(e Expr) {
			in, ok := e.(*Instr)
			if !ok {
				return
			}
			switch in.Op {
			case OpIfaceMake:
				iface := ifaceKeyFromItab(in.Global)
				if !ifaceIsAny(iface) {
					return
				}
				for _, a := range in.Args {
					consumeAny(a, true)
				}
			case OpIfaceAssert:
				dst := strings.TrimPrefix(in.Global, "$go.type.")
				if dst == "" {
					dst = in.Str
				}
				if ifaceIsAny(dst) || can[dst] {
					for _, a := range in.Args {
						consumeAny(a, true)
						markParamsOf(a)
					}
				}
			case OpCall:
				// panic(err) / throwPanic: do not fail-safe — unresolved
				// error values must not mark every interface in the module.
				if isPanicAnySink(in.Func) {
					for _, a := range in.Args {
						consumeAny(a, false)
						markParamsOf(a)
					}
					return
				}
				calleeAny := isAnySinkCall(in.Func)
				cparams := paramAny[in.Func]
				for i, a := range in.Args {
					argReaches := calleeAny || (i < len(cparams) && cparams[i])
					if !argReaches {
						continue
					}
					consumeAny(a, true)
					markParamsOf(a)
				}
			}
		})
	}
	if failSafe {
		for iface := range allIfaces {
			can[iface] = true
		}
	}
	return can
}

// refFuncsInRegion collects OpRefFunc target names in r (closure bodies packed
// into clos values in the same function as a call_ref).
func refFuncsInRegion(r Region) []string {
	var out []string
	seen := map[string]bool{}
	walkRegionVals(r, func(e Expr) {
		in, ok := e.(*Instr)
		if !ok || in.Op != OpRefFunc || in.Func == "" || seen[in.Func] {
			return
		}
		seen[in.Func] = true
		out = append(out, in.Func)
	})
	return out
}

// nonEmptyIfaceKeysFromItabs collects interface TypeKeys from $go.itab.I.@.C
// globals (excluding any / interface{}).
func nonEmptyIfaceKeysFromItabs(m *Module) map[string]bool {
	out := map[string]bool{}
	if m == nil {
		return out
	}
	for _, g := range m.Globals {
		if g == nil || !strings.HasPrefix(g.Name, "$go.itab.") {
			continue
		}
		iface := ifaceKeyFromItab(g.Name)
		if iface == "" || ifaceIsAny(iface) {
			continue
		}
		out[iface] = true
	}
	return out
}

// exprMayHoldIface is true when e might be an interface value whose concrete
// iface key we failed to resolve. Concrete non-iface typed Names (string,
// structs, …) must not trip the fail-safe — js.FuncOf closures commonly pass
// strings into any-typed DOM APIs without any interface flow.
func exprMayHoldIface(e Expr) bool {
	if e == nil {
		return false
	}
	if isIfaceTyped(e) {
		return true
	}
	switch e := e.(type) {
	case *Name:
		// Typed as a concrete non-iface → cannot hold an unresolved iface key.
		return false
	case *Instr:
		// Known non-iface result type → not an iface carrier.
		if e.Type != nil && !isIfaceTyped(e) {
			return false
		}
		switch e.Op {
		case OpCall:
			// Untyped calls (e.g. $go.eq.*) are not iface carriers; typed
			// iface returns are handled by isIfaceTyped above.
			return false
		case OpCallRef, OpChanRecv, OpMapGet, OpSliceGet,
			OpArrayGet, OpArrayGetU, OpArrayGetS, OpDeref,
			OpStructGet, OpStructGetS, OpStructGetU,
			OpRefCast, OpRefAsNonNull, OpIfaceAssert, OpIfaceMake,
			OpStructNew, OpStructNewDefault:
			return true
		}
	}
	return false
}

func isPanicAnySink(name string) bool {
	if name == "" {
		return false
	}
	return strings.HasPrefix(name, "runtime.throwPanic") ||
		strings.HasPrefix(name, "runtime.gopanic") ||
		strings.HasPrefix(name, "runtime.panic")
}

// allowIfaceFailSafe reports whether unresolved iface→any in name should
// conservatively mark every non-empty interface. App and GOROOT-test packages
// yes; stdlib (including encoding/json/v2 emitted as package "json") and
// compiler-generated $go.* helpers no — those bodies routinely pass opaque
// $go.iface values into any sinks.
func allowIfaceFailSafe(name string, testPkgs map[string]bool) bool {
	if name == "" {
		return false
	}
	if strings.HasPrefix(name, "$go.") || strings.HasPrefix(name, "$") {
		return false
	}
	if funcInPackages(name, testPkgs) || isGoTestFuncName(name) {
		return true
	}
	if isStdlibBufferSeedFunc(name) || isFoldableStdlibSeedFunc(name) {
		return false
	}
	// encoding/json/v2 IR uses package prefix "json." (not "encoding.json.").
	if strings.HasPrefix(name, "json.") || strings.HasPrefix(name, "(*json.") {
		return false
	}
	pkg := irFuncPackage(name)
	if pkg == "" || pkg == "main" {
		return true
	}
	if isStdlibInternalType(pkg + ".X") {
		return false
	}
	return true
}

func namesConsumedAsAny(f *Func, paramAny map[string][]bool, resultAny map[string]bool) map[string]bool {
	out := map[string]bool{}
	if f == nil || f.Body == nil {
		return out
	}
	mark := func(e Expr) {
		collectExprNames(e, out)
	}
	walkRegionVals(f.Body, func(e Expr) {
		in, ok := e.(*Instr)
		if !ok {
			return
		}
		switch in.Op {
		case OpCall:
			sink := isAnySinkCall(in.Func)
			cparams := paramAny[in.Func]
			for i, a := range in.Args {
				if sink || (i < len(cparams) && cparams[i]) {
					mark(a)
				}
			}
		case OpIfaceMake:
			if ifaceIsAny(ifaceKeyFromItab(in.Global)) {
				for _, a := range in.Args {
					mark(a)
				}
			}
		case OpIfaceAssert:
			dst := strings.TrimPrefix(in.Global, "$go.type.")
			if ifaceIsAny(dst) {
				for _, a := range in.Args {
					mark(a)
				}
			}
		}
	})
	if resultAny[f.Name] {
		walkRegionStmts(f.Body, func(s Stmt) {
			ret, ok := s.(*Return)
			if !ok {
				return
			}
			for _, e := range ret.Results {
				mark(e)
			}
		})
	}
	// Close over copies: if a = b and a is consumed, b is consumed.
	changed := true
	for changed {
		changed = false
		walkRegionStmts(f.Body, func(s Stmt) {
			as, ok := s.(*Assign)
			if !ok || as.Rhs == nil {
				return
			}
			dstConsumed := false
			for _, d := range as.Lhs {
				if out[destKey(d)] {
					dstConsumed = true
					break
				}
			}
			if !dstConsumed {
				return
			}
			before := len(out)
			collectExprNames(as.Rhs, out)
			if len(out) != before {
				changed = true
			}
		})
	}
	return out
}

func collectExprNames(e Expr, out map[string]bool) {
	if e == nil || out == nil {
		return
	}
	switch e := e.(type) {
	case *Name:
		for _, n := range []string{e.Raw, varName(e), tempName(e)} {
			if n != "" {
				out[n] = true
			}
		}
	case *Instr:
		for _, a := range e.Args {
			collectExprNames(a, out)
		}
	}
}

func paramIndexesHeldCached(e Expr, params map[string]int, copies map[string][]int) []int {
	if e == nil {
		return nil
	}
	seen := map[int]bool{}
	names := map[string]bool{}
	collectExprNames(e, names)
	for name := range names {
		if i, ok := params[name]; ok {
			seen[i] = true
		}
		for _, i := range copies[name] {
			seen[i] = true
		}
	}
	var out []int
	for i := range seen {
		out = append(out, i)
	}
	return out
}

func paramNameIndex(f *Func) map[string]int {
	out := map[string]int{}
	if f == nil {
		return out
	}
	for i, p := range f.Params {
		if p != nil && p.Name != "" {
			out[p.Name] = i
		}
	}
	return out
}

func namesCopiedFromParams(r Region, params map[string]int) map[string][]int {
	out := map[string][]int{}
	if r == nil {
		return out
	}
	changed := true
	for changed {
		changed = false
		walkRegionStmts(r, func(s Stmt) {
			as, ok := s.(*Assign)
			if !ok || as.Rhs == nil {
				return
			}
			var src []int
			if n, ok := as.Rhs.(*Name); ok {
				for _, name := range []string{n.Raw, varName(n), tempName(n)} {
					if i, ok := params[name]; ok {
						src = append(src, i)
					}
					src = append(src, out[name]...)
				}
			}
			if len(src) == 0 {
				return
			}
			for _, d := range as.Lhs {
				dn := destKey(d)
				if dn == "" {
					continue
				}
				have := map[int]bool{}
				for _, i := range out[dn] {
					have[i] = true
				}
				for _, i := range src {
					if !have[i] {
						out[dn] = append(out[dn], i)
						changed = true
					}
				}
			}
		})
	}
	return out
}

func ifaceKeysHeldByGlobals(m *Module) map[string]map[string]bool {
	out := map[string]map[string]bool{}
	if m == nil {
		return out
	}
	add := func(g, iface string) {
		if g == "" || iface == "" {
			return
		}
		if out[g] == nil {
			out[g] = map[string]bool{}
		}
		out[g][iface] = true
	}
	for _, g := range m.Globals {
		if g == nil || g.Init == nil {
			continue
		}
		for iface := range ifaceKeysHeld(g.Init, nil, nil) {
			add(g.Name, iface)
		}
	}
	for _, f := range m.Funcs {
		if f == nil || f.Body == nil || !isPackageInit(f.Name) {
			continue
		}
		holders := ifaceLocalHolders(f, out)
		walkRegionVals(f.Body, func(e Expr) {
			in, ok := e.(*Instr)
			if !ok || in.Op != OpGlobalSet || in.Global == "" || len(in.Args) == 0 {
				return
			}
			for iface := range ifaceKeysHeld(in.Args[0], holders, out) {
				add(in.Global, iface)
			}
		})
	}
	return out
}

func ifaceLocalHolders(f *Func, globals map[string]map[string]bool) map[string]map[string]bool {
	local := map[string]map[string]bool{}
	if f == nil || f.Body == nil {
		return local
	}
	add := func(n, iface string) bool {
		if n == "" || iface == "" {
			return false
		}
		if local[n] == nil {
			local[n] = map[string]bool{}
		}
		if local[n][iface] {
			return false
		}
		local[n][iface] = true
		return true
	}
	changed := true
	for changed {
		changed = false
		walkRegionStmts(f.Body, func(s Stmt) {
			as, ok := s.(*Assign)
			if !ok || as.Rhs == nil {
				return
			}
			keys := ifaceKeysHeld(as.Rhs, local, globals)
			if len(keys) == 0 {
				return
			}
			for _, d := range as.Lhs {
				n := destKey(d)
				for iface := range keys {
					if add(n, iface) {
						changed = true
					}
				}
			}
		})
	}
	return local
}

func ifaceKeysHeld(e Expr, local, globals map[string]map[string]bool) map[string]bool {
	out := map[string]bool{}
	collectIfaceKeysHeld(e, local, globals, out)
	return out
}

func collectIfaceKeysHeld(e Expr, local, globals map[string]map[string]bool, out map[string]bool) {
	if e == nil || out == nil {
		return
	}
	switch e := e.(type) {
	case *Name:
		for _, n := range []string{e.Raw, varName(e), tempName(e)} {
			for iface := range local[n] {
				out[iface] = true
			}
		}
	case *Instr:
		if iface, ok := ifaceKeyFromItabExpr(e); ok {
			out[iface] = true
		}
		// Static Go interface type on chan.recv / map.get / slice.get / their
		// RuntimeOps expansions (Call Global / ArrayGet Global).
		if iface := ifaceTypeKeyFromInstr(e); iface != "" {
			out[iface] = true
		}
		if e.Op == OpGlobalGet && globals != nil {
			for iface := range globals[e.Global] {
				out[iface] = true
			}
		}
		if e.Op == OpIfaceMake {
			if iface := ifaceKeyFromItab(e.Global); iface != "" {
				out[iface] = true
			}
		}
		if (e.Op == OpRefCast || e.Op == OpRefAsNonNull) && len(e.Args) == 1 {
			collectIfaceKeysHeld(e.Args[0], local, globals, out)
			return
		}
		if e.Op == OpStructNew || e.Op == OpStructNewDefault {
			for _, a := range e.Args {
				collectIfaceKeysHeld(a, local, globals, out)
			}
			return
		}
		if e.Op == OpStructGet || e.Op == OpStructGetS || e.Op == OpStructGetU {
			// Field load result identity comes from ifaceTypeKeyFromInstr /
			// itab above — not from the base object (which may hold other ifaces).
			return
		}
		// Call / CallRef / chan.recv / map.get / slice.get / deref results
		// hold whatever ifaceTypeKeyFromInstr / itab recorded above. Do NOT
		// inherit keys from arguments: foo(ctx) returning []byte must not
		// report holding context.Context.
	}
}

// ifaceTypeKeyFromInstr returns a Go interface TypeKey recorded on an instr
// (chan/map/slice element type, closure-capture cell load) when the result is
// that interface value. RuntimeOps copies Global onto Calls/ArrayGets for
// interface elements; closure lowering stamps it on cell struct.get v.
func ifaceTypeKeyFromInstr(e *Instr) string {
	if e == nil || e.Global == "" || strings.HasPrefix(e.Global, "$") {
		return ""
	}
	switch e.Op {
	case OpChanRecv, OpMapGet, OpSliceGet, OpArrayGet, OpArrayGetU, OpArrayGetS,
		OpDeref, OpCall, OpStructGet, OpStructGetS, OpStructGetU:
		// Reject container spellings mistakenly left on Global; allow named
		// interfaces (main.Box) and synthetic iface.interface{…} keys.
		if strings.HasPrefix(e.Global, "[]") || strings.HasPrefix(e.Global, "map[") {
			return ""
		}
		return e.Global
	}
	return ""
}

func ifaceKeyFromItabExpr(e Expr) (string, bool) {
	in, ok := e.(*Instr)
	if !ok {
		return "", false
	}
	switch in.Op {
	case OpGlobalGet:
		if iface := ifaceKeyFromItab(in.Global); iface != "" {
			return iface, true
		}
	case OpRefCast, OpRefAsNonNull:
		if len(in.Args) == 1 {
			return ifaceKeyFromItabExpr(in.Args[0])
		}
	case OpIfaceMake:
		if iface := ifaceKeyFromItab(in.Global); iface != "" {
			return iface, true
		}
	}
	return "", false
}

func varName(e *Name) string {
	if e != nil && e.Var != nil {
		return e.Var.Name
	}
	return ""
}

func tempName(e *Name) string {
	if e != nil && e.Temp != nil {
		return e.Temp.Name
	}
	return ""
}

func isAnySinkCall(name string) bool {
	if name == "" {
		return false
	}
	switch {
	case name == "reflect.ValueOf" || name == "reflect.TypeOf":
		return true
	case strings.HasPrefix(name, "runtime.throwPanic") || strings.HasPrefix(name, "runtime.gopanic") ||
		strings.HasPrefix(name, "runtime.panic"):
		return true
	case strings.HasPrefix(name, "fmt.") || strings.HasPrefix(name, "(*fmt."):
		return true
	}
	return false
}

// skipReflectReachableSeedFunc skips bodies that operate ON ReflectReachable
// types (arshalers, reflect tables, Value.Interface). Seeding from them is
// circular: makeInterfaceArshaler boxes map[string]any into any, which would
// keep makeInterfaceArshaler alive forever. Same pattern as Instantiated's
// isReflectTypeTableFunc / isTimeArshalerSeedFunc — not a stdlib package hack.
func skipReflectReachableSeedFunc(name string) bool {
	if isReflectTypeTableFunc(name) {
		return true
	}
	if isReflectValueInterface(name) {
		return true
	}
	// Time/bytes factories box time.Time / []byte while handling those kinds.
	// Seeding RR from the factories keeps those descriptors after Kind folds.
	// Do NOT skip encoding.json.v2.clos.*: json v1 nil-marshaler wrappers are
	// constructed and boxed into any inside those closures, and reflect.New /
	// Field must observe them.
	if strings.Contains(name, "makeTimeArshaler") || strings.Contains(name, "timeArshaler") ||
		strings.Contains(name, "makeBytesArshaler") {
		return true
	}
	if strings.HasPrefix(name, "encoding.json.v2.appendTime") ||
		strings.HasPrefix(name, "encoding.json.v2.parseTime") ||
		strings.HasPrefix(name, "encoding.json.v2.makeTime") {
		return true
	}
	// json/v2 kind factories are named *Arshaler; seeding from them is
	// circular (makeInterfaceArshaler boxes map[string]any into any).
	if strings.Contains(name, "Arshaler") {
		return true
	}
	return false
}

// skipReflectValueSeedFunc skips stdlib bodies for ValueReflectReachable
// seeding. Driven by IR package prefixes already used for Instantiated buffer
// suppression (isFoldableStdlibSeedFunc / isStdlibBufferSeedFunc) — not ad-hoc
// type-name lists. Test packages are exempt so GOROOT tests still seed.
func skipReflectValueSeedFunc(name string, testPkgs map[string]bool) bool {
	if name == "" {
		return false
	}
	if funcInPackages(name, testPkgs) || isGoTestFuncName(name) {
		return false
	}
	if isFoldableStdlibSeedFunc(name) || isStdlibBufferSeedFunc(name) {
		return true
	}
	return false
}

func seedStdlibIfaceToFullRR(f *Func, rr, can map[string]bool, conservative bool) {
	if f == nil || f.Body == nil {
		return
	}
	// Stdlib may box many concretes into non-any interfaces (error, io.Reader).
	// Only seed RR when the interface can reach any — otherwise every json
	// internal struct lands in ReflectReachable and undoes Kind/descriptor folds.
	// RuntimeOps lowers IfaceMake to struct.new $go.iface; both forms must seed.
	seed := func(conc, iface string) {
		if conc != "" && (conservative || ifaceIsAny(iface) || can[iface]) {
			rr[conc] = true
		}
	}
	fromIfaceData := namesFromIfaceData(f.Body)
	itabNames := namesHoldingItabGlobals(f.Body)
	localIface := map[string]string{}
	walkRegionStmts(f.Body, func(s Stmt) {
		as, ok := s.(*Assign)
		if !ok || as.Rhs == nil {
			return
		}
		if iface, ok := ifaceKeyFromItabExpr(as.Rhs); ok {
			for _, d := range as.Lhs {
				if n := destKey(d); n != "" {
					localIface[n] = iface
				}
			}
		}
	})
	walkRegionVals(f.Body, func(e Expr) {
		in, ok := e.(*Instr)
		if !ok {
			return
		}
		switch in.Op {
		case OpIfaceMake:
			if in.Global == "" || ifaceMakeIsTypedNil(in) {
				return
			}
			seed(concreteKeyFromItab(in.Global), ifaceKeyFromItab(in.Global))
		case OpStructNew, OpStructNewDefault:
			ref, ok := in.Type.(*Ref)
			if !ok || ref.Named != "$go.iface" || len(in.Args) < 2 {
				return
			}
			if isRefNull(in.Args[1]) || exprFromIfaceData(in.Args[1], fromIfaceData) {
				return
			}
			if g := globalGetName(in.Args[0]); g != "" {
				seed(concreteKeyFromItab(g), ifaceKeyFromItab(g))
				return
			}
			if nm, ok := in.Args[0].(*Name); ok {
				n := nm.Raw
				if nm.Var != nil && nm.Var.Name != "" {
					n = nm.Var.Name
				}
				if nm.Temp != nil && nm.Temp.Name != "" {
					n = nm.Temp.Name
				}
				key := itabNames[n]
				iface := localIface[n]
				if key != "" && key != "<multi>" && iface != "" {
					seed(key, iface)
				}
			}
		}
	})
}

// isReflectValueInterface matches desc.isReflectValueInterface — Value.Interface
// boxes every basic kind and must not seed ReflectReachable.
func isReflectValueInterface(name string) bool {
	return name == "reflect.Value.Interface" ||
		strings.HasSuffix(name, ".Interface") && strings.Contains(name, "reflect.Value")
}

func collectTypeForInspected(r Region, globals typeForKeySet, inspected map[string]bool) {
	if r == nil || inspected == nil {
		return
	}
	local := typeForLocalHolders(r, globals)
	var walkE func(Expr)
	walkE = func(e Expr) {
		if e == nil {
			return
		}
		in, ok := e.(*Instr)
		if !ok {
			return
		}
		inspect := false
		switch in.Op {
		case OpCall:
			inspect = isReflectTypeInspectCall(in.Func) && !isReflectTypeCompareCall(in.Func)
		case OpIfaceCall:
			inspect = isReflectTypeIfaceInspect(in) && !isReflectTypeCompareCall(in.Func)
		case OpCallRef:
			if isReflectTypeCallRefInspect(in) {
				name := refTypeName(in.Type)
				compare := false
				for _, m := range []string{"AssignableTo", "ConvertibleTo", "Implements", "Equal", "Comparable"} {
					if strings.HasSuffix(name, "."+m) || strings.HasSuffix(in.Str, "."+m) {
						compare = true
						break
					}
				}
				inspect = !compare
			}
		}
		if inspect {
			for _, a := range in.Args {
				markEscapedTypeForHeld(inspected, typeForKeysHeld(a, local, globals))
			}
		}
		for _, a := range in.Args {
			walkE(a)
		}
	}
	var walkR func(Region)
	walkR = func(reg Region) {
		if reg == nil {
			return
		}
		switch reg := reg.(type) {
		case *Seq:
			for _, s := range reg.Stmts {
				switch s := s.(type) {
				case *ExprStmt:
					walkE(s.X)
				case *Assign:
					walkE(s.Rhs)
				case *Return:
					for _, e := range s.Results {
						walkE(e)
					}
				case *Br:
					walkE(s.Cond)
					for _, e := range s.Args {
						walkE(e)
					}
				case Region:
					walkR(s)
				}
			}
		case *Block:
			walkR(reg.Body)
		case *Loop:
			walkR(reg.Body)
		case *If:
			walkE(reg.Cond)
			walkR(reg.Then)
			walkR(reg.Else)
		case *Switch:
			walkE(reg.Tag)
			for i := range reg.Cases {
				walkR(reg.Cases[i].Body)
			}
			walkR(reg.Default)
		case *Try:
			walkR(reg.Body)
			walkR(reg.Handler)
		case *Dispatch:
			for i := range reg.Arms {
				walkR(reg.Arms[i])
			}
		}
	}
	walkR(r)
}

// computeReflectReachable fills s.ReflectReachable and s.IfaceCanReachAny.
// conservativeAllIface, when true, seeds every OpIfaceMake concrete (for
// measurement); the default false path only seeds any-boxes and any-sink itabs.
// glHolders / typeForIdx, when non-nil, reuse the caller's full-module TypeFor
// index instead of rebuilding it for escaped/inspected/constructed keys.
func (s *InstantiatedSet) computeReflectReachable(m *Module, liveFn map[string]bool, scanAll bool, conservativeAllIface bool, glHolders typeForKeySet, typeForIdx *typeForFuncIndex) {
	if s == nil {
		return
	}
	s.ReflectReachable = map[string]bool{}
	s.ValueReflectReachable = map[string]bool{}
	s.IfaceCanReachAny = analyzeIfaceCanReachAny(m, liveFn, scanAll)
	if m == nil {
		return
	}
	rr := s.ReflectReachable
	vrr := s.ValueReflectReachable
	can := s.IfaceCanReachAny

	seedConc := func(conc, iface string) {
		if conc == "" {
			return
		}
		// ReflectReachable (metadata): any concrete boxed into ANY interface may
		// later widen/assert to any or pass through reflect.ValueOf(i). Seeding
		// only can-reach-any interfaces missed I→any widenings whose IR reuses
		// the original itab via struct.new $go.iface without a fresh any.@.T make.
		rr[conc] = true
		// ValueReflectReachable (Kind folds): only concretes that flow into any
		// (or an interface already known to reach any). Keeps TypeFor[map] and
		// non-any iface boxes from retaining makeMapArshaler.
		if conservativeAllIface || ifaceIsAny(iface) || can[iface] {
			vrr[conc] = true
		}
	}

	testPkgs := packagesWithGoTests(m)
	for _, f := range m.Funcs {
		if f == nil || f.Body == nil {
			continue
		}
		if !scanAll && liveFn != nil && !liveFn[f.Name] {
			continue
		}
		if strings.HasPrefix(f.Name, "reflect.TypeFor$") || skipReflectReachableSeedFunc(f.Name) {
			continue
		}
		// Value-RR seeds only from app / test packages. Stdlib bodies
		// (json/time/fmt/reflect/…) box map[string]any, time.Time, buffers
		// into any while *handling* reflection — seeding ValueReflectReachable
		// from them is circular and keeps makeMap/makeTime alive. Full
		// ReflectReachable still grows via TypeFor inspect/escape + closure.
		if skipReflectValueSeedFunc(f.Name, testPkgs) {
			// Still seed full RR (descriptor metadata) from any-boxes in
			// stdlib — but not ValueReflectReachable.
			seedStdlibIfaceToFullRR(f, rr, can, conservativeAllIface)
			continue
		}
		fromIfaceData := namesFromIfaceData(f.Body)
		itabNames := namesHoldingItabGlobals(f.Body)
		localIface := map[string]string{}
		walkRegionStmts(f.Body, func(s Stmt) {
			as, ok := s.(*Assign)
			if !ok || as.Rhs == nil {
				return
			}
			if iface, ok := ifaceKeyFromItabExpr(as.Rhs); ok {
				for _, d := range as.Lhs {
					if n := destKey(d); n != "" {
						localIface[n] = iface
					}
				}
			}
		})

		walkRegionVals(f.Body, func(e Expr) {
			in, ok := e.(*Instr)
			if !ok {
				return
			}
			switch in.Op {
			case OpIfaceMake:
				if in.Global == "" || ifaceMakeIsTypedNil(in) {
					return
				}
				seedConc(concreteKeyFromItab(in.Global), ifaceKeyFromItab(in.Global))
			case OpStructNew, OpStructNewDefault:
				ref, ok := in.Type.(*Ref)
				if !ok || ref.Named != "$go.iface" || len(in.Args) < 2 {
					return
				}
				if isRefNull(in.Args[1]) || exprFromIfaceData(in.Args[1], fromIfaceData) {
					return
				}
				if g := globalGetName(in.Args[0]); g != "" {
					seedConc(concreteKeyFromItab(g), ifaceKeyFromItab(g))
					return
				}
				if nm, ok := in.Args[0].(*Name); ok {
					n := nm.Raw
					if nm.Var != nil && nm.Var.Name != "" {
						n = nm.Var.Name
					}
					if nm.Temp != nil && nm.Temp.Name != "" {
						n = nm.Temp.Name
					}
					key := itabNames[n]
					iface := localIface[n]
					if key != "" && key != "<multi>" {
						seedConc(key, iface)
					}
				}
			case OpCall:
				// ...any / ValueOf / panic: seed concretes from itab args
				// even when the itab is error.@.T (not any.@.T).
				if !isAnySinkCall(in.Func) {
					return
				}
				for _, a := range in.Args {
					seedConcFromAnySinkArg(a, itabNames, localIface, rr, vrr, can, conservativeAllIface)
				}
			}
		})
	}

	for _, g := range m.Globals {
		if g == nil || g.Init == nil {
			continue
		}
		collectReflectFromExpr(g.Init, can, conservativeAllIface, rr, vrr)
	}

	if typeForIdx == nil {
		typeForIdx = buildTypeForFuncIndex(m, nil, true)
	}
	if glHolders == nil {
		glHolders = typeForGlobalHoldersWith(m, typeForIdx)
	}
	escaped, inspected := typeForEscapedAndInspectedKeysWith(m, liveFn, scanAll, glHolders, typeForIdx)
	for key := range escaped {
		if key == "" {
			continue
		}
		// Escaped TypeFor needs descriptor metadata (RR) but must NOT seed
		// ValueReflectReachable: TypeFor[map[string]any]() tokens in json
		// arshaler tables would otherwise keep makeMapArshaler alive.
		rr[key] = true
		rr["*"+strings.TrimPrefix(key, "*")] = true
	}
	s.TypeForInspectedKeys = map[string]bool{}
	for key := range inspected {
		if key == "" {
			continue
		}
		// Inspect-only: metadata, not a reflected value for Kind folds.
		rr[key] = true
		s.TypeForInspectedKeys[key] = true
	}
	// TypeFor flowing into New / MakeSlice / MapOf / StructOf constructs a
	// reflected value — seed VRR so Kind folds stay sound for those apps.
	for key := range TypeForValueConstructedKeysWith(m, liveFn, scanAll, glHolders, typeForIdx) {
		if key == "" {
			continue
		}
		rr[key] = true
		rr["*"+strings.TrimPrefix(key, "*")] = true
		vrr[key] = true
		vrr["*"+strings.TrimPrefix(key, "*")] = true
		// MakeMap/MakeSlice/New mint values of these types; Instantiated must
		// include them so map runtime and typed helpers stay live.
		if s.Instantiated != nil {
			s.Instantiated[key] = true
			s.Instantiated[strings.TrimPrefix(key, "*")] = true
		}
	}

	s.ReflectPointerTo = reflectAPIReachable(m, liveFn, scanAll, []string{
		"reflect.PointerTo", "runtime.ReflectPointerTo",
		"reflect.New", "runtime.ReflectNew",
	})
	s.ReflectMethodAPI = reflectAPIReachable(m, liveFn, scanAll, []string{
		"reflect.Value.Method", "reflect.Value.MethodByName",
		"reflect.Type.Method", "reflect.Type.MethodByName",
		"reflect.Type.Implements",
	})
	s.ReflectDynMake = reflectAPIReachable(m, liveFn, scanAll, []string{
		"reflect.SliceOf", "reflect.ArrayOf", "reflect.MapOf", "reflect.ChanOf",
		"reflect.StructOf", "reflect.FuncOf", "runtime.ReflectSliceOf",
		"runtime.ReflectMapOfEmpty", "runtime.ReflectMapOf",
	})
	// Call-site reachability (not mere RefFunc / table presence): json keeps
	// MapOf helpers in the module without ever calling them; gating Kind folds
	// on LookupFunc would retain makeMapArshaler incorrectly.
	s.ReflectArrayOf = reflectAPICalled(m, liveFn, scanAll, []string{
		"reflect.ArrayOf", "runtime.ReflectArrayOf",
	})
	// MapOf inside json/reflect implementation bodies must not set this flag:
	// those calls would keep makeMapArshaler whenever MapOf helpers stay live.
	// App/test call sites of reflect.MapOf still count.
	s.ReflectMapOf = reflectAPICalledSkip(m, liveFn, scanAll, []string{
		"reflect.MapOf", "runtime.ReflectMapOf", "runtime.ReflectMapOfEmpty",
	}, func(name string) bool {
		if skipReflectReachableSeedFunc(name) || skipReflectValueSeedFunc(name, testPkgs) {
			return true
		}
		switch name {
		case "reflect.MapOf", "runtime.ReflectMapOf", "runtime.ReflectMapOfEmpty":
			return true
		}
		return false
	})

	closeReflectReachable(m, s)
	closeTypeKeySet(m, s, s.TypeForInspectedKeys)
	// Close value-seeded set separately (no TypeFor-inspect-only keys).
	// Do not expand stdlib internals: json error structs embed array-kind
	// markers (jsontext.nonComparable) that would keep makeArrayArshaler.
	closeValueReflectSet(m, s, vrr)

	// Dynamic reflect constructors (SliceOf/MapOf/StructOf/…) can mint any
	// container whose element/key types are ReflectReachable. Promote matching
	// Instantiated containers into RR (descriptor / index helpers) but NOT into
	// VRR — otherwise json's Instantiated map[string]T would keep makeMapArshaler
	// alive whenever SliceOf is reachable.
	if s.ReflectDynMake {
		promoteDynReflectContainers(s)
		closeReflectReachable(m, s)
	}
}

func promoteDynReflectContainers(s *InstantiatedSet) {
	if s == nil || s.Instantiated == nil || s.ReflectReachable == nil {
		return
	}
	rr := s.ReflectReachable
	elemOK := func(e string) bool {
		return e == "" || rr[e] || rr["*"+strings.TrimPrefix(e, "*")] ||
			isBasicReflectKey(e)
	}
	for k := range s.Instantiated {
		base := strings.TrimPrefix(k, "*")
		switch {
		case strings.HasPrefix(base, "[]"):
			if elemOK(strings.TrimPrefix(base, "[]")) {
				rr[k] = true
				rr[base] = true
			}
		case strings.HasPrefix(base, "map["):
			inner := strings.TrimPrefix(base, "map[")
			i := strings.Index(inner, "]")
			if i < 0 {
				continue
			}
			key, val := inner[:i], inner[i+1:]
			if elemOK(key) && elemOK(val) {
				rr[k] = true
				rr[base] = true
			}
		case strings.HasPrefix(base, "[") && !strings.HasPrefix(base, "[]"):
			if i := strings.Index(base, "]"); i > 0 {
				if elemOK(base[i+1:]) {
					rr[k] = true
					rr[base] = true
				}
			}
		}
	}
}

func isBasicReflectKey(k string) bool {
	switch strings.TrimPrefix(k, "*") {
	case "bool", "int", "int8", "int16", "int32", "int64",
		"uint", "uint8", "uint16", "uint32", "uint64", "uintptr",
		"byte", "rune", "float32", "float64", "string", "any", "interface{}":
		return true
	}
	return false
}

func seedConcFromAnySinkArg(e Expr, itabNames, localIface map[string]string, rr, vrr, can map[string]bool, conservative bool) {
	switch e := e.(type) {
	case *Name:
		n := e.Raw
		if e.Var != nil && e.Var.Name != "" {
			n = e.Var.Name
		}
		if e.Temp != nil && e.Temp.Name != "" {
			n = e.Temp.Name
		}
		if key := itabNames[n]; key != "" && key != "<multi>" {
			iface := localIface[n]
			if conservative || ifaceIsAny(iface) || can[iface] || iface != "" {
				rr[key] = true
				vrr[key] = true
			}
		}
	case *Instr:
		if e.Op == OpGlobalGet {
			if conc := concreteKeyFromItab(e.Global); conc != "" {
				rr[conc] = true
				vrr[conc] = true
			}
		}
		if e.Op == OpIfaceMake && !ifaceMakeIsTypedNil(e) {
			if conc := concreteKeyFromItab(e.Global); conc != "" {
				rr[conc] = true
				vrr[conc] = true
			}
		}
		if e.Op == OpStructNew {
			for _, a := range e.Args {
				seedConcFromAnySinkArg(a, itabNames, localIface, rr, vrr, can, conservative)
			}
			return
		}
		for _, a := range e.Args {
			seedConcFromAnySinkArg(a, itabNames, localIface, rr, vrr, can, conservative)
		}
	}
}

func collectReflectFromExpr(e Expr, can map[string]bool, conservative bool, rr, vrr map[string]bool) {
	if e == nil {
		return
	}
	in, ok := e.(*Instr)
	if !ok {
		walkExprVals(e, func(e2 Expr) {
			collectReflectFromExpr(e2, can, conservative, rr, vrr)
		})
		return
	}
	seed := func(conc, iface string) {
		if conc != "" && (conservative || ifaceIsAny(iface) || can[iface]) {
			rr[conc] = true
			vrr[conc] = true
		}
	}
	if in.Op == OpIfaceMake && in.Global != "" && !ifaceMakeIsTypedNil(in) {
		seed(concreteKeyFromItab(in.Global), ifaceKeyFromItab(in.Global))
	}
	if in.Op == OpStructNew || in.Op == OpStructNewDefault {
		if ref, ok := in.Type.(*Ref); ok && ref.Named == "$go.iface" && len(in.Args) >= 2 && !isRefNull(in.Args[1]) {
			if g := globalGetName(in.Args[0]); g != "" {
				seed(concreteKeyFromItab(g), ifaceKeyFromItab(g))
			}
		}
	}
	for _, a := range in.Args {
		collectReflectFromExpr(a, can, conservative, rr, vrr)
	}
}

func reflectAPIReachable(m *Module, liveFn map[string]bool, scanAll bool, names []string) bool {
	if m == nil {
		return false
	}
	for _, name := range names {
		if scanAll {
			if m.LookupFunc(name) != nil {
				return true
			}
			continue
		}
		if liveFn[name] {
			return true
		}
	}
	return false
}

// reflectAPICalled is true when a live function contains a call to one of names.
func reflectAPICalled(m *Module, liveFn map[string]bool, scanAll bool, names []string) bool {
	return reflectAPICalledSkip(m, liveFn, scanAll, names, nil)
}

func reflectAPICalledSkip(m *Module, liveFn map[string]bool, scanAll bool, names []string, skip func(string) bool) bool {
	if m == nil {
		return false
	}
	want := map[string]bool{}
	for _, n := range names {
		want[n] = true
	}
	for _, f := range m.Funcs {
		if f == nil || f.Body == nil {
			continue
		}
		if skip != nil && skip(f.Name) {
			continue
		}
		if !scanAll && liveFn != nil && !liveFn[f.Name] {
			continue
		}
		found := false
		walkRegionVals(f.Body, func(e Expr) {
			if found {
				return
			}
			in, ok := e.(*Instr)
			if ok && in.Op == OpCall && want[in.Func] {
				found = true
			}
		})
		if found {
			return true
		}
	}
	return false
}

// closeReflectReachable transitively adds field/elem/key/param types.
func closeReflectReachable(m *Module, s *InstantiatedSet) {
	if s == nil || s.ReflectReachable == nil {
		return
	}
	closeTypeKeySet(m, s, s.ReflectReachable)
}

func closeValueReflectSet(m *Module, s *InstantiatedSet, vrr map[string]bool) {
	if vrr == nil {
		return
	}
	queue := make([]string, 0, len(vrr))
	for k := range vrr {
		queue = append(queue, k)
	}
	seen := map[string]bool{}
	for len(queue) > 0 {
		k := queue[0]
		queue = queue[1:]
		if seen[k] {
			continue
		}
		seen[k] = true
		add := func(c string) {
			if c == "" || vrr[c] {
				return
			}
			vrr[c] = true
			queue = append(queue, c)
		}
		for _, c := range typeKeyConstituents(k) {
			add(c)
		}
		sk := strings.TrimPrefix(k, "*")
		if !isStdlibInternalType(sk) {
			if keys := fieldTypeGoKeys(m, sk); len(keys) > 0 {
				for _, fk := range keys {
					add(fk)
				}
			} else if td := m.LookupType("$go.struct." + sk); td != nil && td.Kind == TypeStruct {
				for _, f := range td.Fields {
					add(typeKeyFromIRType(f.Type))
				}
			}
			for _, c := range typeDescConstituentKeys(m, sk) {
				add(c)
			}
		}
		if s != nil && s.ReflectPointerTo && !bareIfaceToken(k) {
			ptr := "*" + strings.TrimPrefix(k, "*")
			if m != nil && (m.LookupGlobal("$go.type."+ptr) != nil || (s.Instantiated != nil && s.Instantiated[ptr])) {
				add(ptr)
			}
		}
	}
}

func closeTypeKeySet(m *Module, s *InstantiatedSet, rr map[string]bool) {
	if rr == nil {
		return
	}
	queue := make([]string, 0, len(rr))
	for k := range rr {
		queue = append(queue, k)
	}
	seen := map[string]bool{}
	for len(queue) > 0 {
		k := queue[0]
		queue = queue[1:]
		if seen[k] {
			continue
		}
		seen[k] = true
		add := func(c string) {
			if c == "" || rr[c] {
				return
			}
			rr[c] = true
			queue = append(queue, c)
		}
		for _, c := range typeKeyConstituents(k) {
			add(c)
		}
		sk := strings.TrimPrefix(k, "*")
		if keys := fieldTypeGoKeys(m, sk); len(keys) > 0 {
			for _, fk := range keys {
				add(fk)
			}
		} else if td := m.LookupType("$go.struct." + sk); td != nil && td.Kind == TypeStruct {
			for _, f := range td.Fields {
				add(typeKeyFromIRType(f.Type))
			}
		}
		// Named defined types (type NeverSlice []Pair[string]) are opaque to
		// typeKeyConstituents; walk $go.type.* extras for elem/key/fields.
		for _, c := range typeDescConstituentKeys(m, sk) {
			add(c)
		}
		if s != nil && s.ReflectPointerTo && !bareIfaceToken(k) {
			ptr := "*" + strings.TrimPrefix(k, "*")
			if m.LookupGlobal("$go.type."+ptr) != nil || (s.Instantiated != nil && s.Instantiated[ptr]) {
				add(ptr)
			}
		}
	}
}

// typeDescConstituentKeys reads $go.type.KEY extras to recover elem/key/field
// TypeKeys for named defined types (slices, arrays, pointers, maps, chans,
// structs) that typeKeyConstituents cannot parse from the key spelling alone.
func typeDescConstituentKeys(m *Module, key string) []string {
	if m == nil || key == "" {
		return nil
	}
	g := m.LookupGlobal("$go.type." + key)
	if g == nil || g.Init == nil {
		return nil
	}
	in, ok := g.Init.(*Instr)
	if !ok || in.Op != OpStructNew || len(in.Args) < 4 {
		return nil
	}
	kindC, ok := in.Args[1].(*Const)
	if !ok {
		return nil
	}
	extra, ok := in.Args[3].(*Instr)
	if !ok || extra.Op != OpStructNew || len(extra.Args) == 0 {
		return nil
	}
	keyOf := func(e Expr) string {
		gg, ok := e.(*Instr)
		if !ok || gg.Op != OpGlobalGet || !strings.HasPrefix(gg.Global, "$go.type.") {
			return ""
		}
		return strings.TrimPrefix(gg.Global, "$go.type.")
	}
	var out []string
	switch kindC.I64 {
	case reflectKindSlice, reflectKindArray, reflectKindPointer, reflectKindChan:
		if k := keyOf(extra.Args[0]); k != "" {
			out = append(out, k)
		}
	case reflectKindMap:
		if len(extra.Args) >= 2 {
			if k := keyOf(extra.Args[0]); k != "" {
				out = append(out, k)
			}
			if k := keyOf(extra.Args[1]); k != "" {
				out = append(out, k)
			}
		}
	case reflectKindStruct:
		// Prefer fieldTypeGoKeys; extras may still embed $go.type.* globals.
		var walk func(Expr)
		walk = func(e Expr) {
			if e == nil {
				return
			}
			if k := keyOf(e); k != "" && k != key {
				out = append(out, k)
			}
			if in, ok := e.(*Instr); ok {
				for _, a := range in.Args {
					walk(a)
				}
			}
		}
		for _, a := range extra.Args {
			walk(a)
		}
	}
	return out
}

// typeReflectReachable reports whether key is in ReflectReachable. Falls back
// to Instantiated when ReflectReachable was not computed.
func typeReflectReachable(s *InstantiatedSet, key string) bool {
	if s == nil {
		return false
	}
	if s.ReflectReachable == nil {
		return concreteInstantiated(s.Instantiated, key)
	}
	return concreteInstantiated(s.ReflectReachable, key)
}

func timeTypesReflectReachable(s *InstantiatedSet) bool {
	set := valueReflectSet(s)
	for _, k := range []string{"time.Time", "*time.Time", "time.Duration", "*time.Duration"} {
		if concreteInstantiated(set, k) {
			return true
		}
	}
	return false
}

func valueReflectSet(s *InstantiatedSet) map[string]bool {
	if s == nil {
		return nil
	}
	if s.ValueReflectReachable != nil {
		return s.ValueReflectReachable
	}
	return s.ReflectReachable
}

func hasReflectReachableKind(s *InstantiatedSet, m *Module, kind int64) bool {
	set := valueReflectSet(s)
	if s == nil || set == nil {
		return true // conservative: do not fold
	}
	kinds := typeKeyKind(m)
	for k := range set {
		base := strings.TrimPrefix(k, "*")
		switch kind {
		case reflectKindMap:
			if s.ReflectMapOf {
				return true
			}
			if strings.HasPrefix(base, "map[") || kinds[k] == kind || kinds[base] == kind {
				return true
			}
		case reflectKindArray:
			// ArrayOf is not called from json arshalers; call-site is sound here
			// and covers r9_sliceof_byte's [2]uint8 without a Value-RR array key.
			if s.ReflectArrayOf {
				return true
			}
			if (strings.HasPrefix(base, "[") && !strings.HasPrefix(base, "[]")) ||
				kinds[k] == kind || kinds[base] == kind {
				return true
			}
		case reflectKindSlice:
			if strings.HasPrefix(base, "[]") || kinds[k] == kind || kinds[base] == kind {
				return true
			}
		case reflectKindInterface:
			if typeKeyHasInterfaceValue(m, k, kinds) || typeKeyHasInterfaceValue(m, base, kinds) {
				return true
			}
		default:
			if kinds[k] == kind || kinds[base] == kind {
				return true
			}
		}
	}
	// Unmarshal into any / Marshal of []any or map[string]any dynamically
	// allocates map[string]any and []any inside makeInterfaceArshaler.
	if (kind == reflectKindMap || kind == reflectKindSlice) && valueSetHasInterface(s, m) {
		return true
	}
	return false
}

func valueSetHasInterface(s *InstantiatedSet, m *Module) bool {
	set := valueReflectSet(s)
	if set == nil {
		return false
	}
	kinds := typeKeyKind(m)
	for k := range set {
		if typeKeyHasInterfaceValue(m, k, kinds) {
			return true
		}
	}
	return false
}

func typeKeyHasInterface(m *Module, key string, kinds map[string]int64) bool {
	return typeKeyHasInterfaceValue(m, key, kinds)
}

// typeKeyHasInterfaceValue is true when a ValueReflectReachable key is an
// interface-typed value or a compound/struct that contains one (*any, []any,
// map[K]any, chan I, struct { F any }). Bare TypeFor tokens "any"/"error"
// do not count: json MapOf(string, any) would otherwise keep makeInterface
// on every json program.
func typeKeyHasInterfaceValue(m *Module, key string, kinds map[string]int64) bool {
	if key == "" {
		return false
	}
	for _, c := range typeKeyConstituents(key) {
		if ifaceKindKey(c, kinds) || ifaceKindKey(strings.TrimPrefix(c, "*"), kinds) {
			return true
		}
	}
	base := strings.TrimPrefix(key, "*")
	if m != nil {
		sk := strings.TrimPrefix(base, "*")
		// Stdlib error structs (jsontext.SyntacticError.Err) are not json-encoded
		// as user values; counting their interface fields keeps makeInterface on
		// every json program that can panic with those errors.
		if !isStdlibInternalType(sk) {
			for _, fk := range fieldTypeGoKeys(m, sk) {
				if ifaceKindKey(fk, kinds) || ifaceKindKey(strings.TrimPrefix(fk, "*"), kinds) {
					return true
				}
				for _, c := range typeKeyConstituents(fk) {
					if ifaceKindKey(c, kinds) {
						return true
					}
				}
			}
		}
	}
	if bareIfaceToken(key) || bareIfaceToken(base) {
		return false
	}
	return ifaceKindKey(key, kinds) || ifaceKindKey(base, kinds)
}

func bareIfaceToken(key string) bool {
	switch strings.TrimPrefix(key, "*") {
	case "any", "interface{}", "error":
		return true
	}
	return false
}

func ifaceKindKey(key string, kinds map[string]int64) bool {
	if key == "" {
		return false
	}
	switch key {
	case "any", "interface{}", "error":
		return true
	}
	if strings.HasPrefix(key, "iface.") {
		return true
	}
	return kinds[key] == reflectKindInterface
}

// hasReflectUint8Elem is true when a ReflectReachable slice/array has a Uint8
// element that is not an internal stdlib buffer alias. Gates makeBytesArshaler.
func hasReflectUint8Elem(s *InstantiatedSet, m *Module) bool {
	if s == nil {
		return false
	}
	set := s.ReflectReachable
	if set == nil {
		set = s.Instantiated
	}
	return hasUint8ElemType(set) || hasUint8ElemFromTypeDescs(m, set) || hasByteSliceKey(set)
}
