package ir

import "strings"

// typeForKeySet maps a local or global name to the set of TypeFor concrete
// keys that name may hold. Sets only grow, so fixed-point analysis terminates.
type typeForKeySet map[string]map[string]bool

// typeForFuncIndex is a one-pass pre-index of TypeFor$ call sites, GlobalSet
// writers, and GlobalGet readers. Used to drive worklist holder propagation
// and to skip the ~99% of functions that never touch TypeFor tokens.
type typeForFuncIndex struct {
	// directTypeFor is true when the function body contains reflect.TypeFor$.
	directTypeFor map[string]bool
	// hasGlobalSet is true when the function body contains OpGlobalSet.
	hasGlobalSet map[string]bool
	// globalReaders[g] lists functions that OpGlobalGet g (any nesting).
	globalReaders map[string][]*Func
	// funcs is the eligible function list (same filter as the old full scan).
	funcs []*Func
}

// TypeForEscapedKeys returns type keys whose reflect.TypeFor[T]() token
// (or a token global holding it) is used other than as a copy, equality
// comparison, or read-only Type inspection. liveFn nil / scanAll scans
// every function.
func TypeForEscapedKeys(m *Module, liveFn map[string]bool, scanAll bool) map[string]bool {
	escaped := map[string]bool{}
	if m == nil {
		return escaped
	}
	// Holders are computed over the full module (historical behavior); liveFn
	// only restricts which functions are scanned for escapes.
	idx := buildTypeForFuncIndex(m, nil, true)
	globals := typeForGlobalHoldersWith(m, idx)
	typeForEscapedKeysWith(m, liveFn, scanAll, globals, idx, escaped)
	return escaped
}

// TypeForInspectedKeys returns TypeFor[T] keys whose token flows into a
// read-only Type inspection (NumField, Field, Name, String, Kind, Elem, …).
// Pure equality comparison does not count.
func TypeForInspectedKeys(m *Module, liveFn map[string]bool, scanAll bool) map[string]bool {
	inspected := map[string]bool{}
	if m == nil {
		return inspected
	}
	idx := buildTypeForFuncIndex(m, nil, true)
	globals := typeForGlobalHoldersWith(m, idx)
	typeForInspectedKeysWith(m, liveFn, scanAll, globals, idx, inspected)
	return inspected
}

// typeForEscapedAndInspectedKeys computes escaped and inspected TypeFor keys
// sharing one typeForGlobalHolders pass (and one pre-index).
func typeForEscapedAndInspectedKeys(m *Module, liveFn map[string]bool, scanAll bool) (escaped, inspected map[string]bool) {
	idx := buildTypeForFuncIndex(m, nil, true)
	globals := typeForGlobalHoldersWith(m, idx)
	return typeForEscapedAndInspectedKeysWith(m, liveFn, scanAll, globals, idx)
}

// typeForEscapedAndInspectedKeysWith is typeForEscapedAndInspectedKeys using a
// shared full-module TypeFor index and holder set (no rebuild).
func typeForEscapedAndInspectedKeysWith(m *Module, liveFn map[string]bool, scanAll bool, globals typeForKeySet, idx *typeForFuncIndex) (escaped, inspected map[string]bool) {
	escaped = map[string]bool{}
	inspected = map[string]bool{}
	if m == nil {
		return escaped, inspected
	}
	typeForEscapedKeysWith(m, liveFn, scanAll, globals, idx, escaped)
	typeForInspectedKeysWith(m, liveFn, scanAll, globals, idx, inspected)
	return escaped, inspected
}

func typeForEscapedKeysWith(m *Module, liveFn map[string]bool, scanAll bool, globals typeForKeySet, idx *typeForFuncIndex, escaped map[string]bool) {
	if m == nil || escaped == nil {
		return
	}
	if idx == nil {
		idx = buildTypeForFuncIndex(m, liveFn, scanAll)
	}
	touch := funcsTouchingTypeForTokens(idx, globals)
	for _, f := range idx.funcs {
		if !scanAll && liveFn != nil && !liveFn[f.Name] {
			continue
		}
		if !touch[f.Name] {
			continue
		}
		collectTypeForEscapes(f.Body, globals, escaped)
	}
	for _, g := range m.Globals {
		if g == nil || g.Init == nil {
			continue
		}
		collectTypeForEscapesExpr(g.Init, globals, escaped)
	}
}

func typeForInspectedKeysWith(m *Module, liveFn map[string]bool, scanAll bool, globals typeForKeySet, idx *typeForFuncIndex, inspected map[string]bool) {
	if m == nil || inspected == nil {
		return
	}
	if idx == nil {
		idx = buildTypeForFuncIndex(m, liveFn, scanAll)
	}
	touch := funcsTouchingTypeForTokens(idx, globals)
	for _, f := range idx.funcs {
		if !scanAll && liveFn != nil && !liveFn[f.Name] {
			continue
		}
		if !touch[f.Name] {
			continue
		}
		collectTypeForInspected(f.Body, globals, inspected)
	}
}

// funcsTouchingTypeForTokens returns functions that may hold or observe a
// TypeFor token: direct reflect.TypeFor$ callers, or readers of a global that
// the holder analysis found may contain a TypeFor key.
func funcsTouchingTypeForTokens(idx *typeForFuncIndex, globals typeForKeySet) map[string]bool {
	touch := map[string]bool{}
	if idx == nil {
		return touch
	}
	for name := range idx.directTypeFor {
		touch[name] = true
	}
	for g := range globals {
		for _, f := range idx.globalReaders[g] {
			if f != nil {
				touch[f.Name] = true
			}
		}
	}
	return touch
}

// buildTypeForFuncIndex walks eligible functions once, recording TypeFor$
// call sites, GlobalSet presence, and GlobalGet→func reverse edges.
func buildTypeForFuncIndex(m *Module, liveFn map[string]bool, scanAll bool) *typeForFuncIndex {
	idx := &typeForFuncIndex{
		directTypeFor: map[string]bool{},
		hasGlobalSet:  map[string]bool{},
		globalReaders: map[string][]*Func{},
	}
	if m == nil {
		return idx
	}
	seenReader := map[string]map[string]bool{} // global → func name → true
	for _, f := range m.Funcs {
		if f == nil || f.Body == nil {
			continue
		}
		if strings.HasPrefix(f.Name, "reflect.TypeFor$") {
			continue
		}
		if !scanAll && liveFn != nil && !liveFn[f.Name] {
			continue
		}
		idx.funcs = append(idx.funcs, f)
		walkRegionVals(f.Body, func(e Expr) {
			in, ok := e.(*Instr)
			if !ok {
				return
			}
			switch in.Op {
			case OpCall:
				if strings.HasPrefix(in.Func, "reflect.TypeFor$") {
					idx.directTypeFor[f.Name] = true
				}
			case OpGlobalSet:
				if in.Global != "" {
					idx.hasGlobalSet[f.Name] = true
				}
			case OpGlobalGet:
				if in.Global == "" {
					return
				}
				seen := seenReader[in.Global]
				if seen == nil {
					seen = map[string]bool{}
					seenReader[in.Global] = seen
				}
				if seen[f.Name] {
					return
				}
				seen[f.Name] = true
				idx.globalReaders[in.Global] = append(idx.globalReaders[in.Global], f)
			}
		})
	}
	return idx
}

// typeForGlobalHolders computes which package globals may hold TypeFor keys.
// Scans every non-TypeFor$ function (historical behavior of the exported
// helpers when called with scanAll / nil liveFn).
func typeForGlobalHolders(m *Module) typeForKeySet {
	return typeForGlobalHoldersWith(m, nil)
}

// typeForGlobalHoldersWith derives holders from a shared TypeFor index. When
// idx is nil it builds a full-module index (same as typeForGlobalHolders).
func typeForGlobalHoldersWith(m *Module, idx *typeForFuncIndex) typeForKeySet {
	if idx == nil {
		idx = buildTypeForFuncIndex(m, nil, true)
	}
	return typeForGlobalHoldersIndexed(m, idx)
}

// typeForGlobalHoldersLive is typeForGlobalHolders restricted to liveFn when
// !scanAll (and liveFn != nil). Used by AnalyzeInstantiatedTypes so holders
// are computed once and shared across escape / inspect passes.
func typeForGlobalHoldersLive(m *Module, liveFn map[string]bool, scanAll bool) typeForKeySet {
	idx := buildTypeForFuncIndex(m, liveFn, scanAll)
	return typeForGlobalHoldersIndexed(m, idx)
}

func typeForGlobalHoldersIndexed(m *Module, idx *typeForFuncIndex) typeForKeySet {
	holders := typeForKeySet{}
	if m == nil || idx == nil {
		return holders
	}

	// Worklist seeded with functions that directly call reflect.TypeFor$.
	// When holders[g] grows, only globalReaders[g] that also GlobalSet are
	// re-enqueued — they may propagate keys into other globals.
	queued := map[string]bool{}
	var q []*Func
	enqueue := func(f *Func) {
		if f == nil || f.Body == nil || queued[f.Name] {
			return
		}
		queued[f.Name] = true
		q = append(q, f)
	}
	for _, f := range idx.funcs {
		if idx.directTypeFor[f.Name] {
			enqueue(f)
		}
	}

	processInits := func() (changed bool) {
		for _, g := range m.Globals {
			if g == nil || g.Init == nil {
				continue
			}
			if holders.addAll(g.Name, typeForKeysHeld(g.Init, nil, holders)) {
				changed = true
				for _, f := range idx.globalReaders[g.Name] {
					if idx.hasGlobalSet[f.Name] {
						enqueue(f)
					}
				}
			}
		}
		return changed
	}

	// Inits may seed holders before any function runs (and may GlobalGet
	// other holder globals), so process them at least once up front and
	// again whenever the worklist drains with pending init growth.
	processInits()

	for len(q) > 0 {
		f := q[0]
		q = q[1:]
		queued[f.Name] = false

		local := typeForLocalHolders(f.Body, holders)
		walkRegionVals(f.Body, func(e Expr) {
			in, ok := e.(*Instr)
			if !ok || in.Op != OpGlobalSet || in.Global == "" || len(in.Args) == 0 {
				return
			}
			if !holders.addAll(in.Global, typeForKeysHeld(in.Args[0], local, holders)) {
				return
			}
			for _, rf := range idx.globalReaders[in.Global] {
				if idx.hasGlobalSet[rf.Name] {
					enqueue(rf)
				}
			}
		})
	}

	// Re-process inits after function propagation: an Init that GlobalGets a
	// holder written by a function may gain keys only after the worklist.
	// Fixed-point: alternate inits + any newly enqueued readers.
	for {
		grew := processInits()
		if len(q) == 0 {
			if !grew {
				break
			}
			continue
		}
		for len(q) > 0 {
			f := q[0]
			q = q[1:]
			queued[f.Name] = false
			local := typeForLocalHolders(f.Body, holders)
			walkRegionVals(f.Body, func(e Expr) {
				in, ok := e.(*Instr)
				if !ok || in.Op != OpGlobalSet || in.Global == "" || len(in.Args) == 0 {
					return
				}
				if !holders.addAll(in.Global, typeForKeysHeld(in.Args[0], local, holders)) {
					return
				}
				for _, rf := range idx.globalReaders[in.Global] {
					if idx.hasGlobalSet[rf.Name] {
						enqueue(rf)
					}
				}
			})
		}
	}
	return holders
}

func typeForLocalHolders(r Region, globals typeForKeySet) typeForKeySet {
	local := typeForKeySet{}
	if r == nil {
		return local
	}
	changed := true
	for changed {
		changed = false
		walkRegionStmts(r, func(s Stmt) {
			as, ok := s.(*Assign)
			if !ok || as.Rhs == nil {
				return
			}
			keys := typeForKeysHeld(as.Rhs, local, globals)
			if len(keys) == 0 {
				return
			}
			for _, d := range as.Lhs {
				n := destKey(d)
				if n == "" {
					continue
				}
				if local.addAll(n, keys) {
					changed = true
				}
			}
		})
	}
	return local
}

// addAll unions keys into the set for name. Returns true if any new key was added.
func (s typeForKeySet) addAll(name string, keys map[string]bool) bool {
	if s == nil || name == "" || len(keys) == 0 {
		return false
	}
	set := s[name]
	if set == nil {
		set = map[string]bool{}
		s[name] = set
	}
	changed := false
	for k := range keys {
		if k == "" || set[k] {
			continue
		}
		set[k] = true
		changed = true
	}
	return changed
}

func collectTypeForEscapes(r Region, globals typeForKeySet, escaped map[string]bool) {
	if r == nil || escaped == nil {
		return
	}
	local := typeForLocalHolders(r, globals)
	var walkE func(Expr, typeForUse)
	walkE = func(e Expr, use typeForUse) {
		if e == nil {
			return
		}
		if !use.safe {
			markEscapedTypeForHeld(escaped, typeForKeysHeld(e, local, globals))
		}
		in, ok := e.(*Instr)
		if !ok {
			return
		}
		child := typeForUse{safe: typeForParentIsSafe(in)}
		for _, a := range in.Args {
			walkE(a, child)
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
				walkS(s, walkE, walkR)
			}
		case *Block:
			walkR(reg.Body)
		case *Loop:
			walkR(reg.Body)
		case *If:
			walkE(reg.Cond, typeForUse{safe: true})
			walkR(reg.Then)
			walkR(reg.Else)
		case *Switch:
			walkE(reg.Tag, typeForUse{safe: true})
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

func walkS(s Stmt, walkE func(Expr, typeForUse), walkR func(Region)) {
	switch s := s.(type) {
	case *ExprStmt:
		walkE(s.X, typeForUse{safe: typeForExprStmtSafe(s.X)})
	case *Assign:
		// Copy of a TypeFor token into a local is not an escape; nested
		// consumers inside the RHS (New(TypeFor()), StructOf fields, …)
		// are classified by their parent instruction.
		walkE(s.Rhs, typeForUse{safe: isTypeForCopyExpr(s.Rhs)})
	case *Return:
		for _, e := range s.Results {
			walkE(e, typeForUse{safe: false})
		}
	case *Br:
		walkE(s.Cond, typeForUse{safe: true})
		for _, e := range s.Args {
			walkE(e, typeForUse{safe: false})
		}
	case Region:
		walkR(s)
	}
}

func collectTypeForEscapesExpr(e Expr, globals typeForKeySet, escaped map[string]bool) {
	if e == nil {
		return
	}
	// Global initializers that merely store a TypeFor token are holders,
	// not escapes. Nested allocating consumers still escape.
	collectTypeForEscapes(&Seq{Stmts: []Stmt{&ExprStmt{X: e}}}, globals, escaped)
}

type typeForUse struct{ safe bool }

func typeForExprStmtSafe(e Expr) bool {
	in, ok := e.(*Instr)
	if !ok {
		// Bare TypeFor() discarded as a statement is not a value construction.
		return true
	}
	if in.Op == OpGlobalSet {
		return true
	}
	if in.Op == OpCall && strings.HasPrefix(in.Func, "reflect.TypeFor$") {
		return true
	}
	return typeForParentIsSafe(in)
}

func isTypeForCopyExpr(e Expr) bool {
	switch e := e.(type) {
	case *Name:
		return true
	case *Instr:
		if e.Op == OpCall && strings.HasPrefix(e.Func, "reflect.TypeFor$") {
			return true
		}
		if e.Op == OpGlobalGet {
			return true
		}
		if (e.Op == OpRefCast || e.Op == OpRefAsNonNull) && len(e.Args) == 1 {
			return isTypeForCopyExpr(e.Args[0])
		}
	}
	return false
}

func typeForParentIsSafe(in *Instr) bool {
	if in == nil {
		return false
	}
	switch in.Op {
	case OpGlobalSet, OpRefCast, OpRefAsNonNull, OpRefIsNull, OpRefTest, OpRefEq,
		OpI32Eq, OpI32Ne, OpStructGet, OpStructGetS, OpStructGetU,
		OpArrayGet, OpArrayGetS, OpArrayGetU, OpSliceGet, OpMapGet:
		return true
	case OpConv:
		return in.Str == "iface.eq"
	case OpCall:
		return isReflectTypeInspectCall(in.Func) || strings.HasPrefix(in.Func, "reflect.TypeFor$")
	case OpIfaceCall:
		return isReflectTypeIfaceInspect(in)
	case OpCallRef:
		return isReflectTypeCallRefInspect(in)
	}
	return false
}

func isReflectTypeIfaceInspect(in *Instr) bool {
	if in == nil {
		return false
	}
	if isReflectTypeInspectCall(in.Func) {
		return true
	}
	if in.Global != "reflect.Type" && !strings.Contains(in.Global, "reflect.Type") &&
		!strings.Contains(in.Str, "reflect_Type") {
		return false
	}
	return isReflectTypeInspectMethod(in.Func)
}

func isReflectTypeCallRefInspect(in *Instr) bool {
	if in == nil {
		return false
	}
	name := refTypeName(in.Type)
	if name == "" {
		if r, ok := in.Type.(*Ref); ok {
			name = r.Named
		}
	}
	if !strings.Contains(name, "reflect_Type") && !strings.Contains(in.Str, "reflect_Type") {
		return false
	}
	for _, m := range reflectTypeInspectMethods {
		if strings.HasSuffix(name, "."+m) || strings.HasSuffix(in.Str, "."+m) {
			return true
		}
	}
	return false
}

var reflectTypeInspectMethods = []string{
	"Kind", "String", "Name", "PkgPath", "Size", "Align", "FieldAlign",
	"NumMethod", "NumField", "NumIn", "NumOut", "Len", "ChanDir", "Bits",
	"Comparable", "Elem", "Key", "Field", "In", "Out", "Method",
	"AssignableTo", "ConvertibleTo", "Implements", "Equal",
}

func isReflectTypeInspectMethod(name string) bool {
	for _, m := range reflectTypeInspectMethods {
		if name == m {
			return true
		}
	}
	return false
}

// typeForKeysHeld returns every TypeFor concrete key that e may evaluate to.
// Multi-assignment locals/globals contribute the union of all keys seen.
func typeForKeysHeld(e Expr, local, globals typeForKeySet) map[string]bool {
	keys := map[string]bool{}
	collectTypeForKeysHeld(e, local, globals, keys)
	return keys
}

func collectTypeForKeysHeld(e Expr, local, globals typeForKeySet, out map[string]bool) {
	if e == nil || out == nil {
		return
	}
	if key := typeForCallKey(e); key != "" {
		out[key] = true
		return
	}
	switch e := e.(type) {
	case *Name:
		unionHolderKeys(out, local, e.Raw)
		if e.Var != nil {
			unionHolderKeys(out, local, e.Var.Name)
		}
		if e.Temp != nil {
			unionHolderKeys(out, local, e.Temp.Name)
		}
	case *Instr:
		if e.Op == OpGlobalGet && globals != nil {
			unionHolderKeys(out, globals, e.Global)
		}
		if (e.Op == OpRefCast || e.Op == OpRefAsNonNull) && len(e.Args) == 1 {
			collectTypeForKeysHeld(e.Args[0], local, globals, out)
			return
		}
		// Lowered Type.Field / NumField is call_ref on iface.data; the data
		// local still carries the TypeFor keys of the source interface.
		if (e.Op == OpStructGet || e.Op == OpStructGetS || e.Op == OpStructGetU) && len(e.Args) > 0 {
			collectTypeForKeysHeld(e.Args[0], local, globals, out)
			return
		}
		// StructField{Type: TypeFor[T]()} / slice literals feeding StructOf.
		switch e.Op {
		case OpStructNew, OpStructNewDefault, OpArrayNewFixed, OpArrayNew, OpArrayNewData:
			for _, a := range e.Args {
				collectTypeForKeysHeld(a, local, globals, out)
			}
		}
	}
}

func unionHolderKeys(out map[string]bool, holders typeForKeySet, name string) {
	if out == nil || holders == nil || name == "" {
		return
	}
	for k := range holders[name] {
		out[k] = true
	}
}

func markEscapedTypeForHeld(escaped map[string]bool, keys map[string]bool) {
	for key := range keys {
		if key == "" {
			continue
		}
		escaped[key] = true
		escaped[strings.TrimPrefix(key, "*")] = true
	}
}

func markEscapedTypeForKeys(inst map[string]bool, escaped map[string]bool) {
	for key := range escaped {
		instantiateTypeForKey(inst, key, "")
	}
}

// TypeForValueConstructedKeys returns TypeFor[T] keys passed to APIs that
// allocate or reify a reflected value (New, MakeSlice, MapOf, StructOf, …).
// Distinct from TypeForEscapedKeys: arshaler table lookups "escape" a token
// without constructing a value of that type.
//
// StructOf([]StructField{{Type: TypeFor[T]()}}) nests TypeFor inside the
// field slice — typeForKeysHeld on the top-level arg misses it — so we also
// deep-walk the call expression for TypeFor$ sites, and promote TypeFor keys
// held in locals that feed a construct call.
func TypeForValueConstructedKeys(m *Module, liveFn map[string]bool, scanAll bool) map[string]bool {
	idx := buildTypeForFuncIndex(m, nil, true)
	globals := typeForGlobalHoldersWith(m, idx)
	return TypeForValueConstructedKeysWith(m, liveFn, scanAll, globals, idx)
}

// TypeForValueConstructedKeysWith is TypeForValueConstructedKeys using a
// shared full-module TypeFor index and holder set (no rebuild).
func TypeForValueConstructedKeysWith(m *Module, liveFn map[string]bool, scanAll bool, globals typeForKeySet, idx *typeForFuncIndex) map[string]bool {
	out := map[string]bool{}
	if m == nil {
		return out
	}
	if idx == nil {
		idx = buildTypeForFuncIndex(m, nil, true)
	}
	if globals == nil {
		globals = typeForGlobalHoldersWith(m, idx)
	}
	testPkgs := packagesWithGoTests(m)
	touch := funcsTouchingTypeForTokens(idx, globals)
	for _, f := range idx.funcs {
		if !scanAll && liveFn != nil && !liveFn[f.Name] {
			continue
		}
		if skipReflectReachableSeedFunc(f.Name) || skipReflectValueSeedFunc(f.Name, testPkgs) {
			continue
		}
		// Construct calls need TypeFor keys from locals/globals; skip funcs
		// that cannot hold any TypeFor token.
		if !touch[f.Name] {
			continue
		}
		local := typeForLocalHolders(f.Body, globals)
		walkRegionVals(f.Body, func(e Expr) {
			in, ok := e.(*Instr)
			if !ok || in.Op != OpCall || !isReflectValueConstructCall(in.Func) {
				return
			}
			for _, a := range in.Args {
				markEscapedTypeForHeld(out, typeForKeysHeld(a, local, globals))
			}
			// Deep-walk: StructOf/ArrayOf nest TypeFor inside composite args.
			walkExprVals(in, func(e2 Expr) {
				if key := typeForCallKey(e2); key != "" {
					out[key] = true
					out[strings.TrimPrefix(key, "*")] = true
				}
			})
			if isReflectMapOfCall(in.Func) && len(in.Args) >= 2 {
				k0 := firstTypeForKey(typeForKeysHeld(in.Args[0], local, globals))
				k1 := firstTypeForKey(typeForKeysHeld(in.Args[1], local, globals))
				if k0 != "" && k1 != "" {
					out["map["+k0+"]"+k1] = true
				}
			}
		})
	}
	return out
}

func firstTypeForKey(keys map[string]bool) string {
	var best string
	for k := range keys {
		k = strings.TrimPrefix(k, "*")
		if k == "" {
			continue
		}
		if best == "" || k < best {
			best = k
		}
	}
	return best
}

func isReflectMapOfCall(name string) bool {
	switch name {
	case "reflect.MapOf", "runtime.ReflectMapOf", "runtime.ReflectMapOfEmpty":
		return true
	}
	return strings.HasSuffix(name, ".MapOf")
}

func isReflectValueConstructCall(name string) bool {
	switch name {
	case "reflect.New", "runtime.ReflectNew",
		"reflect.Zero",
		"reflect.MakeSlice", "runtime.ReflectMakeSlice",
		"reflect.MakeMap", "runtime.ReflectMakeMap",
		"reflect.MakeChan", "runtime.ReflectMakeChan",
		"reflect.SliceOf", "runtime.ReflectSliceOf",
		"reflect.ArrayOf", "runtime.ReflectArrayOf",
		"reflect.MapOf", "runtime.ReflectMapOf", "runtime.ReflectMapOfEmpty",
		"reflect.ChanOf", "reflect.StructOf", "reflect.FuncOf",
		"reflect.PointerTo", "runtime.ReflectPointerTo":
		return true
	}
	if strings.HasPrefix(name, "reflect.") {
		for _, s := range []string{
			".New", ".MakeSlice", ".MakeMap", ".MakeChan",
			".SliceOf", ".ArrayOf", ".MapOf", ".ChanOf", ".StructOf", ".FuncOf",
			".PointerTo",
		} {
			if strings.HasSuffix(name, s) {
				return true
			}
		}
	}
	return false
}
