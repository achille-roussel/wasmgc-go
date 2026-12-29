package ir

import "strings"

// foldMakeTimeArshaler replaces makeTimeArshaler with an identity when neither
// time.Time nor time.Duration is ReflectReachable. Instantiated alone is not
// enough: time.Now().UTC() Instantiates time.Time without ever exposing it to
// any/reflect/json. Returning fncs unchanged is sound and lets DCE drop
// time.parse (~15 KiB+) from browser-app / node-cli.
func foldMakeTimeArshaler(m *Module, s *InstantiatedSet) bool {
	if timeTypesReflectReachable(s) {
		return false
	}
	changed := false
	for _, f := range m.Funcs {
		if f == nil || f.Body == nil {
			continue
		}
		if !strings.Contains(f.Name, "makeTimeArshaler") {
			continue
		}
		// Identity: return the fncs parameter unchanged.
		if len(f.Params) < 1 {
			continue
		}
		// Signature is (fncs, t) → fncs; find fncs param.
		fncs := f.Params[0]
		for _, p := range f.Params {
			if p != nil && (p.Name == "fncs" || strings.Contains(refTypeName(p.Typ), "arshaler")) {
				fncs = p
				break
			}
		}
		if fncs == nil {
			continue
		}
		if isIdentityParamReturn(f.Body, fncs) && len(f.Locals) == 0 {
			continue
		}
		f.Body = &Seq{Stmts: []Stmt{
			&Return{Results: []Expr{&Name{Raw: fncs.Name, Var: fncs}}},
		}}
		f.Locals = nil
		changed = true
	}
	return changed
}

func refTypeName(t Type) string {
	if r, ok := t.(*Ref); ok {
		return r.Named
	}
	return ""
}

// timeTypesInstantiated reports Instantiated time values (Round 9). Prefer
// timeTypesReflectReachable for arshaler folds (Round 11).
func timeTypesInstantiated(s *InstantiatedSet) bool {
	if s == nil {
		return false
	}
	for _, k := range []string{"time.Time", "*time.Time", "time.Duration", "*time.Duration"} {
		if s.Instantiated[k] {
			return true
		}
	}
	return false
}

// foldMakeDefaultBytesKind blanks Elem().Kind()==Uint8 arms in makeDefaultArshaler
// when no Instantiated slice/array has a Uint8 element (Round 9). ReflectReachable
// may include []uint8 via fmt/error field closure without the app marshaling
// []byte through json — keep Instantiated (+ stdlib buffer skips) for this fold.
func foldMakeDefaultBytesKind(m *Module, s *InstantiatedSet) bool {
	if s.HasUint8Elem || hasByteSliceKey(s.Instantiated) {
		return false
	}
	// SliceOf/ArrayOf can mint []byte from TypeFor[byte]() or an unknown
	// reflect.Type. Known non-uint8 SliceOf calls (json []string) may fold.
	if s.SliceOfMayMintUint8 || (s.DynReflect && tokenKeysInclude(s, "uint8", "byte")) {
		return false
	}
	changed := false
	for _, f := range m.Funcs {
		if f == nil || f.Body == nil {
			continue
		}
		if strings.Contains(f.Name, "makeDefaultArshaler") {
			if foldUint8KindInArshaler(f.Body) {
				changed = true
			}
		}
		// Stub makeBytesArshaler itself so DCE / init scrubbing does not wait
		// on a full body that still global.gets appendEncodeBase64.
		if strings.Contains(f.Name, "makeBytesArshaler") && !strings.Contains(f.Name, "makeDefault") {
			if stubMakeBytesArshaler(f) {
				changed = true
			}
		}
	}
	return changed
}

// scrubUnreadBytesArshalerGlobals removes package-init stores into
// encoding.json.v2.appendEncode*/appendDecode*/encodedLen* when those
// globals have no remaining global.get in the module.
func scrubUnreadBytesArshalerGlobals(m *Module) bool {
	if m == nil {
		return false
	}
	read := map[string]bool{}
	for _, f := range m.Funcs {
		collectGlobalGets(f.Body, read)
	}
	targets := map[string]bool{}
	for _, g := range m.Globals {
		if g == nil || !isBytesArshalerHookGlobal(g.Name) {
			continue
		}
		if read[g.Name] {
			continue
		}
		targets[g.Name] = true
	}
	if len(targets) == 0 {
		return false
	}
	changed := false
	for _, f := range m.Funcs {
		if f == nil || f.Body == nil || !isPackageInit(f.Name) {
			continue
		}
		if scrubGlobalSetsInRegion(f.Body, targets) {
			changed = true
		}
	}
	return changed
}

func isBytesArshalerHookGlobal(name string) bool {
	// encoding.json.v2.appendEncodeBase64, appendDecodeBase32Hex, encodedLenBase16, …
	base := name
	if i := strings.LastIndex(name, "."); i >= 0 {
		base = name[i+1:]
	}
	for _, p := range []string{"appendEncode", "appendDecode", "encodedLen"} {
		if strings.HasPrefix(base, p) {
			return true
		}
	}
	return false
}

func scrubGlobalSetsInRegion(r Region, targets map[string]bool) bool {
	if r == nil {
		return false
	}
	changed := false
	switch r := r.(type) {
	case *Seq:
		out := r.Stmts[:0]
		for _, s := range r.Stmts {
			if as, ok := s.(*Assign); ok && isGlobalSetTo(as.Rhs, targets) {
				changed = true
				continue
			}
			if es, ok := s.(*ExprStmt); ok && isGlobalSetTo(es.X, targets) {
				changed = true
				continue
			}
			if reg, ok := s.(Region); ok {
				if scrubGlobalSetsInRegion(reg, targets) {
					changed = true
				}
			}
			out = append(out, s)
		}
		r.Stmts = out
	case *Block:
		changed = scrubGlobalSetsInRegion(r.Body, targets) || changed
	case *Loop:
		changed = scrubGlobalSetsInRegion(r.Body, targets) || changed
	case *If:
		changed = scrubGlobalSetsInRegion(r.Then, targets) || changed
		changed = scrubGlobalSetsInRegion(r.Else, targets) || changed
	case *Switch:
		for i := range r.Cases {
			changed = scrubGlobalSetsInRegion(r.Cases[i].Body, targets) || changed
		}
		changed = scrubGlobalSetsInRegion(r.Default, targets) || changed
	case *Try:
		changed = scrubGlobalSetsInRegion(r.Body, targets) || changed
		changed = scrubGlobalSetsInRegion(r.Handler, targets) || changed
	}
	return changed
}

func isGlobalSetTo(e Expr, targets map[string]bool) bool {
	in, ok := e.(*Instr)
	return ok && in.Op == OpGlobalSet && targets[in.Global]
}

// pruneNonInstantiatedAssertArms blanks iface→iface / error TypeAssert arms
// whose concrete C is not Instantiated. Sound because TypeAssert inspects a
// live iface payload — a non-Instantiated C can never match. Still gated on
// Instantiated (not ReflectReachable): non-reflection iface asserts must keep
// arms for Instantiated concretes that never enter reflect.
func pruneNonInstantiatedAssertArms(m *Module, s *InstantiatedSet) bool {
	if m == nil || s == nil {
		return false
	}
	changed := false
	for _, f := range m.Funcs {
		if f == nil || f.Body == nil {
			continue
		}
		if pruneAssertArmsInRegion(f.Body, s.Instantiated) {
			changed = true
		}
	}
	return changed
}

func pruneAssertArmsInRegion(r Region, inst map[string]bool) bool {
	if r == nil {
		return false
	}
	changed := false
	switch r := r.(type) {
	case *Seq:
		for _, s := range r.Stmts {
			if iff, ok := s.(*If); ok {
				if key, ok := assertArmConcreteKey(iff.Cond); ok && !concreteInstantiated(inst, key) {
					iff.Cond = &Const{Op: OpI32Const, I64: 0}
					iff.Then = &Seq{}
					changed = true
				}
				if pruneAssertArmsInRegion(iff.Then, inst) {
					changed = true
				}
				if pruneAssertArmsInRegion(iff.Else, inst) {
					changed = true
				}
			} else if reg, ok := s.(Region); ok {
				if pruneAssertArmsInRegion(reg, inst) {
					changed = true
				}
			}
		}
	case *Block:
		changed = pruneAssertArmsInRegion(r.Body, inst) || changed
	case *Loop:
		changed = pruneAssertArmsInRegion(r.Body, inst) || changed
	case *If:
		if key, ok := assertArmConcreteKey(r.Cond); ok && !concreteInstantiated(inst, key) {
			r.Cond = &Const{Op: OpI32Const, I64: 0}
			r.Then = &Seq{}
			changed = true
		}
		changed = pruneAssertArmsInRegion(r.Then, inst) || changed
		changed = pruneAssertArmsInRegion(r.Else, inst) || changed
	case *Switch:
		for i := range r.Cases {
			changed = pruneAssertArmsInRegion(r.Cases[i].Body, inst) || changed
		}
		changed = pruneAssertArmsInRegion(r.Default, inst) || changed
	case *Try:
		changed = pruneAssertArmsInRegion(r.Body, inst) || changed
		changed = pruneAssertArmsInRegion(r.Handler, inst) || changed
	case *Dispatch:
		for i := range r.Arms {
			changed = pruneAssertArmsInRegion(r.Arms[i], inst) || changed
		}
	}
	return changed
}

func concreteInstantiated(inst map[string]bool, key string) bool {
	if inst[key] {
		return true
	}
	base := strings.TrimPrefix(key, "*")
	return inst[base] || inst["*"+base]
}

// assertArmConcreteKey extracts C from assert conditions shaped like
// ref.eq ty, (struct.get itab.type (ref.cast (global.get $go.itab.I.@.C)))
// or ref.eq ty, global.get $go.type.C.
func assertArmConcreteKey(cond Expr) (string, bool) {
	if key, ok := typeKeyFromExpr(cond); ok {
		return key, true
	}
	return "", false
}

// blankDeadPackageInits clears package inits that only exist to seed unread
// encoding/time state after Instantiated folds (base64.NewEncoding into
// StdEncoding never read, time.localLoc never read, …).
func blankDeadPackageInits(m *Module, s *InstantiatedSet) bool {
	if m == nil || s == nil {
		return false
	}
	// Packages whose value Instantiated set is empty and whose TypeFor tokens
	// are not used for alloc may drop their inits once arshaler hooks are gone.
	deadPkgs := map[string]bool{}
	bytesLive := s.HasUint8Elem || hasByteSliceKey(s.Instantiated)
	// Module is unchanged across the packageGlobalsStillRead checks below;
	// share the non-init + per-init-package get scans.
	readCache := newPkgGlobalReadCache(m)
	for _, pkg := range []string{
		"encoding.base64", "encoding.base32", "encoding.hex", "time",
	} {
		if s.TokenUsedForAlloc && packageHasToken(s, pkg) {
			continue
		}
		// makeBytesArshaler still needs StdEncoding / hex tables when Uint8
		// elems are ReflectReachable — blanking init leaves those globals nil
		// and AppendEncode nil-derefs.
		if bytesLive && (pkg == "encoding.base64" || pkg == "encoding.base32" || pkg == "encoding.hex") {
			continue
		}
		// Keep time.init when time types are ReflectReachable (json time) OR
		// Instantiated values still read package globals (time.Now → localLoc).
		if pkg == "time" && (timeTypesReflectReachable(s) || timeTypesInstantiated(s)) {
			continue
		}
		// If any package global is still read, init must run (StdEncoding,
		// localLoc, …).
		if packageGlobalsStillReadCached(m, pkg, readCache) {
			continue
		}
		deadPkgs[pkg] = true
	}
	if len(deadPkgs) == 0 {
		return false
	}
	changed := false
	for _, f := range m.Funcs {
		if f == nil || f.Body == nil || !isPackageInit(f.Name) {
			continue
		}
		pkg := initPackagePrefix(f.Name)
		if !deadPkgs[pkg] {
			continue
		}
		if isEmptyRegion(f.Body) && len(f.Locals) == 0 {
			continue
		}
		f.Body = &Seq{}
		f.Locals = nil
		changed = true
	}
	return changed
}

// packageGlobalsStillRead reports whether any global named pkg.* is still
// global.got somewhere in the module (excluding the package's own inits).
func packageGlobalsStillRead(m *Module, pkg string) bool {
	return packageGlobalsStillReadCached(m, pkg, nil)
}

// pkgGlobalReadCache holds get sets shared across packageGlobalsStillRead
// checks within one blankDeadPackageInits call (module unchanged between them).
// Own-package inits are excluded per query; other inits are indexed by package.
type pkgGlobalReadCache struct {
	nonInitRead map[string]bool
	initByPkg   map[string]map[string]bool // init package → globals it gets
}

func newPkgGlobalReadCache(m *Module) *pkgGlobalReadCache {
	c := &pkgGlobalReadCache{
		nonInitRead: map[string]bool{},
		initByPkg:   map[string]map[string]bool{},
	}
	if m == nil {
		return c
	}
	for _, f := range m.Funcs {
		if f == nil || f.Body == nil {
			continue
		}
		if !isPackageInit(f.Name) {
			collectGlobalGets(f.Body, c.nonInitRead)
			continue
		}
		pkg := initPackagePrefix(f.Name)
		if pkg == "" {
			pkg = f.Name
		}
		gets := c.initByPkg[pkg]
		if gets == nil {
			gets = map[string]bool{}
			c.initByPkg[pkg] = gets
		}
		collectGlobalGets(f.Body, gets)
	}
	return c
}

func packageGlobalsStillReadCached(m *Module, pkg string, cache *pkgGlobalReadCache) bool {
	if m == nil || pkg == "" {
		return false
	}
	prefix := pkg + "."
	if cache == nil {
		cache = newPkgGlobalReadCache(m)
	}
	for name := range cache.nonInitRead {
		if strings.HasPrefix(name, prefix) {
			return true
		}
	}
	// Own-package inits must not keep the package "still read"; other
	// packages' inits can (e.g. encoding/json init reading time.localLoc).
	// Match the pre-cache scan: skip every init whose name starts with
	// pkg+".", including subpackages (time.tzdata.init reading time.localLoc).
	for other, gets := range cache.initByPkg {
		if other == pkg || strings.HasPrefix(other, prefix) {
			continue
		}
		for name := range gets {
			if strings.HasPrefix(name, prefix) {
				return true
			}
		}
	}
	return false
}

func packageHasInstantiated(s *InstantiatedSet, pkg string) bool {
	prefix := pkg + "."
	for k := range s.Instantiated {
		base := strings.TrimPrefix(k, "*")
		if strings.HasPrefix(base, prefix) || base == pkg {
			return true
		}
	}
	return false
}

func packageHasToken(s *InstantiatedSet, pkg string) bool {
	prefix := pkg + "."
	for _, key := range s.TokenGlobals {
		base := strings.TrimPrefix(key, "*")
		if strings.HasPrefix(base, prefix) {
			return true
		}
	}
	return false
}

// scrubDeadTypeForInits drops package-init Assigns of reflect.TypeFor$T when T
// is not Instantiated and the assigned temp is never used afterward.
// ScrubDeadGlobalStores keeps such calls (exprHasSideEffects) after the unread
// token global.set is removed — without this scrub, TypeFor$time.* and their
// $go.type.time.* descriptors stay live forever.
//
// Never drop TypeFor whose result still flows into a live global.set (e.g.
// isZeroerType) — interface tokens are not Instantiated concretes.
func scrubDeadTypeForInits(m *Module, s *InstantiatedSet) bool {
	if m == nil || s == nil {
		return false
	}
	changed := false
	for _, f := range m.Funcs {
		if f == nil || f.Body == nil || !isPackageInit(f.Name) {
			continue
		}
		used := map[string]bool{}
		collectNameUses(f.Body, used)
		if scrubDeadTypeForInRegion(f.Body, s, used) {
			changed = true
		}
	}
	return changed
}

func scrubDeadTypeForInRegion(r Region, s *InstantiatedSet, used map[string]bool) bool {
	if r == nil {
		return false
	}
	changed := false
	switch r := r.(type) {
	case *Seq:
		out := r.Stmts[:0]
		for _, stmt := range r.Stmts {
			if as, ok := stmt.(*Assign); ok && isUnusedDeadTypeForAssign(as, s, used) {
				changed = true
				continue
			}
			if es, ok := stmt.(*ExprStmt); ok {
				if in, ok := es.X.(*Instr); ok && in.Op == OpGlobalSet &&
					len(in.Args) == 1 && isDeadTypeForCall(in.Args[0], s) && !used[in.Global] {
					// Unread global.set of TypeFor$T — drop.
					changed = true
					continue
				}
			}
			if as, ok := stmt.(*Assign); ok && len(as.Lhs) == 0 {
				if in, ok := as.Rhs.(*Instr); ok && in.Op == OpGlobalSet &&
					len(in.Args) == 1 && isDeadTypeForCall(in.Args[0], s) {
					// Bare global.set TypeFor; drop when global unread.
					// used map tracks name uses, not globals — check separately
					// via isDeadTypeForCall only when global has no gets.
					// Handled by ScrubDeadGlobalStores for pure values; TypeFor
					// call as direct arg is side-effecting so stays. Fold into
					// drop here only if we know the global is dead — skip for now
					// and rely on unused-temp case after set was already dropped.
					_ = in
				}
			}
			if reg, ok := stmt.(Region); ok {
				if scrubDeadTypeForInRegion(reg, s, used) {
					changed = true
				}
			}
			out = append(out, stmt)
		}
		r.Stmts = out
	case *Block:
		changed = scrubDeadTypeForInRegion(r.Body, s, used) || changed
	case *Loop:
		changed = scrubDeadTypeForInRegion(r.Body, s, used) || changed
	case *If:
		changed = scrubDeadTypeForInRegion(r.Then, s, used) || changed
		changed = scrubDeadTypeForInRegion(r.Else, s, used) || changed
	case *Switch:
		for i := range r.Cases {
			changed = scrubDeadTypeForInRegion(r.Cases[i].Body, s, used) || changed
		}
		changed = scrubDeadTypeForInRegion(r.Default, s, used) || changed
	case *Try:
		changed = scrubDeadTypeForInRegion(r.Body, s, used) || changed
		changed = scrubDeadTypeForInRegion(r.Handler, s, used) || changed
	}
	return changed
}

func isUnusedDeadTypeForAssign(as *Assign, s *InstantiatedSet, used map[string]bool) bool {
	if as == nil || len(as.Lhs) != 1 || !isDeadTypeForCall(as.Rhs, s) {
		return false
	}
	name := destKey(as.Lhs[0])
	if name == "" || used[name] {
		return false
	}
	return true
}

func isDeadTypeForCall(e Expr, s *InstantiatedSet) bool {
	in, ok := e.(*Instr)
	if !ok || in.Op != OpCall || !strings.HasPrefix(in.Func, "reflect.TypeFor$") {
		return false
	}
	key := normalizeTypeForKey(strings.TrimPrefix(in.Func, "reflect.TypeFor$"))
	// Keep TypeFor[T] when T is ReflectReachable (inspected/escaped) even if
	// T was never value-Instantiated — NumField/Field need the token + metadata.
	if typeReflectReachable(s, key) {
		return false
	}
	return !concreteInstantiated(s.Instantiated, key)
}

// collectNameUses marks every Name/Temp referenced in expressions (not defs).
func collectNameUses(r Region, used map[string]bool) {
	if r == nil {
		return
	}
	walkRegionVals(r, func(e Expr) {
		switch e := e.(type) {
		case *Name:
			if e.Raw != "" {
				used[e.Raw] = true
			}
			if e.Var != nil {
				used[e.Var.Name] = true
			}
			if e.Temp != nil {
				used[e.Temp.Name] = true
			}
		}
	})
}

// pruneReflectTypeArms blanks ReflectTypeAt / ReflectMakeSlice / ReflectNew /
// ReflectPointerTo switch arms whose concrete type is not ReflectReachable.
// Sound: those helpers only run on live reflect.Type / reflect.Value payloads;
// a non-ReflectReachable T can never appear. Blanking removes global.get of
// $go.type.T so dropUnreferencedTypeGlobals can reclaim descriptors.
func pruneReflectTypeArms(m *Module, s *InstantiatedSet) bool {
	if m == nil || s == nil {
		return false
	}
	rr := s.ReflectReachable
	if rr == nil {
		rr = s.Instantiated
	}
	idToKey := typeIDToKey(m)
	kinds := typeKeyKind(m)
	changed := false
	type target struct {
		name     string
		byGlobal bool // ReflectTypeAt: dense index → global.get
		nullTy   Type
	}
	anyNull := &Ref{Null: true, Heap: HeapAny}
	typeNull := &Ref{Null: true, Named: "$go.type"}
	targets := []target{
		{"runtime.ReflectTypeAt", true, typeNull},
		{"runtime.ReflectMakeSlice", false, anyNull},
		{"runtime.ReflectNew", false, anyNull},
		{"runtime.ReflectPointerTo", false, typeNull},
		{"runtime.ReflectMakeMap", false, anyNull},
		{"runtime.ReflectSliceOf", false, typeNull},
		{"runtime.ReflectMapOfEmpty", false, typeNull},
	}
	// When SliceOf/MapOf/MakeSlice are reachable, their arm tables are the
	// only place []int / map[K]V get allocated. Those types are often NOT in
	// Instantiated (ReflectMakeSlice is skipped by isReflectTypeTableFunc),
	// so pruning by Instantiated|RR breaks m9_reflect_make. Skip arm pruning
	// for dyn constructors while DynMake/SliceOf is live.
	// ReflectNew: keep Instantiated arms too (m9_reflect_nested_array New+Set).
	skipDynArms := s.ReflectDynMake || s.SliceOfReachable || s.DynReflect
	instOrRR := map[string]bool{}
	for k := range rr {
		instOrRR[k] = true
	}
	for k := range s.Instantiated {
		instOrRR[k] = true
	}
	for _, t := range targets {
		f := m.LookupFunc(t.name)
		if f == nil || f.Body == nil {
			continue
		}
		live := rr
		switch t.name {
		case "runtime.ReflectMakeSlice", "runtime.ReflectMakeMap",
			"runtime.ReflectSliceOf", "runtime.ReflectMapOfEmpty":
			if skipDynArms {
				continue
			}
		case "runtime.ReflectNew":
			live = instOrRR
		}
		if pruneReflectArmsInRegion(f.Body, live, idToKey, kinds, t.byGlobal, t.nullTy) {
			changed = true
		}
	}
	if stubDeadFieldTypeHelpers(m, s) {
		changed = true
	}
	// getField/setField/fieldName die via PruneUnreachable once type globals
	// drop (after Reflect* arms no longer global.get them). Do not stub their
	// bodies with ref.null — many return non-null $go.string / heap refs.
	return changed
}

// stubDeadFieldTypeHelpers blanks $go.fieldType.* for structs that are not
// ReflectReachable. Their bodies global.get nested $go.type.* descriptors,
// which otherwise keep the whole time.* type graph alive after Reflect* arms
// are nulled. getField/setField die via PruneUnreachable once type globals drop.
func stubDeadFieldTypeHelpers(m *Module, s *InstantiatedSet) bool {
	if m == nil || s == nil {
		return false
	}
	// fieldType returns non-null ref $go.type — use a ubiquitous live descriptor.
	stubGlobal := "$go.type.struct{}"
	if m.LookupGlobal(stubGlobal) == nil {
		stubGlobal = "$go.type.int"
	}
	if m.LookupGlobal(stubGlobal) == nil {
		return false
	}
	changed := false
	for _, f := range m.Funcs {
		if f == nil || f.Body == nil || !strings.HasPrefix(f.Name, "$go.fieldType.") {
			continue
		}
		enc := strings.TrimPrefix(f.Name, "$go.fieldType.")
		if enc == "" || enc == "shared" || enc == "tab" || enc == "structempty" || enc == "empty" {
			continue
		}
		if fieldHelperTypeReachable(s, enc) {
			continue
		}
		if isGlobalGetReturn(f.Body, stubGlobal) && len(f.Locals) == 0 {
			continue
		}
		f.Body = &Seq{Stmts: []Stmt{
			&Return{Results: []Expr{&Instr{Op: OpGlobalGet, Global: stubGlobal}}},
		}}
		f.Locals = nil
		changed = true
	}
	return changed
}

// fieldHelperTypeReachable reports whether the sanitized helper suffix enc
// corresponds to a ReflectReachable type. decodeFieldHelperKey alone fails for
// anonymous structs (struct{A:int} → struct_A:int_). Matching also tries
// normalizeTypeForKey so TypeFor$main.Pair$slice.uint8 (mono spelling) keeps
// $go.fieldType.main_Pair_arr_uint8 (TypeKey spelling) alive.
func fieldHelperTypeReachable(s *InstantiatedSet, enc string) bool {
	if s == nil || enc == "" {
		return false
	}
	if key := decodeFieldHelperKey(enc); typeReflectReachable(s, key) || typeForInspectedReachable(s, key) {
		return true
	}
	return s.sanitizedFieldKeySet()[enc]
}

// sanitizedFieldKeySet returns the lazy-cached set of sanitizeTypeKey results
// for every candidate spelling of ReflectReachable / TypeForInspectedKeys
// (and Instantiated when ReflectReachable is nil). Same candidates as the
// former O(H×K) scan in fieldHelperTypeReachable.
func (s *InstantiatedSet) sanitizedFieldKeySet() map[string]bool {
	if s == nil {
		return nil
	}
	if s.sanitizedFieldKeys != nil {
		return s.sanitizedFieldKeys
	}
	out := map[string]bool{}
	addSet := func(set map[string]bool) {
		for k := range set {
			for _, cand := range []string{
				k,
				strings.TrimPrefix(k, "*"),
				normalizeTypeForKey(k),
				normalizeTypeForKey(strings.TrimPrefix(k, "*")),
			} {
				if cand == "" {
					continue
				}
				out[sanitizeTypeKey(cand)] = true
				if t := strings.TrimPrefix(cand, "*"); t != cand {
					if t != "" {
						out[sanitizeTypeKey(t)] = true
					}
				}
			}
		}
	}
	addSet(s.ReflectReachable)
	addSet(s.TypeForInspectedKeys)
	if s.ReflectReachable == nil {
		addSet(s.Instantiated)
	}
	s.sanitizedFieldKeys = out
	return out
}

func typeForInspectedReachable(s *InstantiatedSet, key string) bool {
	if s == nil || s.TypeForInspectedKeys == nil {
		return false
	}
	return concreteInstantiated(s.TypeForInspectedKeys, key)
}

// sanitizeTypeKey mirrors desc.Sanitize for matching $go.fieldType.* suffixes.
// Single-pass Builder matching the historical chained ReplaceAll semantics,
// including ]-deletion creating adjacent "{}" → "empty".
func sanitizeTypeKey(s string) string {
	if s == "" || !typeKeyNeedsSanitize(s) {
		return s
	}
	var b strings.Builder
	b.Grow(len(s) + 8)
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch c {
		case '*':
			b.WriteString("ptr_")
		case '[':
			b.WriteString("arr_")
		case ']':
			// deleted (same as ReplaceAll(s, "]", ""))
		case '.', '/', ' ', '(', ')', ',', '$':
			b.WriteByte('_')
		case '{':
			// Chained ReplaceAll deletes "]" before "{}" → "empty", so
			// "{]+}" in the input becomes empty. Scan ahead over only "]".
			j := i + 1
			for j < len(s) && s[j] == ']' {
				j++
			}
			if j < len(s) && s[j] == '}' {
				b.WriteString("empty")
				i = j
			} else {
				b.WriteByte('_')
			}
		case '}':
			b.WriteByte('_')
		default:
			b.WriteByte(c)
		}
	}
	return b.String()
}

func typeKeyNeedsSanitize(s string) bool {
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '*', '[', ']', '.', '/', ' ', '{', '}', '(', ')', ',', '$':
			return true
		}
	}
	return false
}

// fieldHelperTypeKey maps $go.fieldType.time_Time → time.Time.
func fieldHelperTypeKey(name string) (string, bool) {
	const p = "$go.fieldType."
	if !strings.HasPrefix(name, p) {
		return "", false
	}
	return decodeFieldHelperKey(strings.TrimPrefix(name, p)), true
}

func decodeFieldHelperKey(enc string) string {
	// Common patterns: time_Time, time_ParseError, os_fileStat,
	// encoding_json_v2_arshaler, internal_reflectlite_rtype.
	// Replace first underscore after a known package prefix with '.'.
	for _, pkg := range []string{
		"time", "os", "sync", "reflect", "runtime", "fmt", "errors",
		"bytes", "strings", "strconv", "unicode", "path", "io",
		"encoding_json_v2", "encoding_json_jsontext", "encoding_json",
		"encoding_base64", "encoding_base32", "encoding_hex", "encoding_binary",
		"internal_reflectlite", "internal_fmtsort", "internal_oserror",
		"internal_strconv", "internal_abi", "internal_bytealg",
		"encoding_json_internal_jsonopts", "encoding_json_internal_jsonwire",
		"encoding_json_internal",
	} {
		prefix := pkg + "_"
		if strings.HasPrefix(enc, prefix) {
			rest := strings.TrimPrefix(enc, prefix)
			pkgDot := strings.ReplaceAll(pkg, "_", ".")
			return pkgDot + "." + rest
		}
	}
	// Fallback: first underscore → dot (pkg_Type).
	if i := strings.Index(enc, "_"); i > 0 {
		return enc[:i] + "." + enc[i+1:]
	}
	return enc
}

// typeIDToKey maps the dense $go.type id field → TypeKey from global inits
// shaped like: global $go.type.KEY = struct.new $go.type ID, KIND, …
func typeIDToKey(m *Module) map[int64]string {
	out := map[int64]string{}
	if m == nil {
		return out
	}
	for _, g := range m.Globals {
		if g == nil || !strings.HasPrefix(g.Name, "$go.type.") {
			continue
		}
		key := strings.TrimPrefix(g.Name, "$go.type.")
		id, _, ok := typeGlobalIDKind(g.Init)
		if !ok {
			continue
		}
		out[id] = key
	}
	return out
}

// typeKeyKind maps TypeKey → reflect.Kind from $go.type.* inits.
func typeKeyKind(m *Module) map[string]int64 {
	out := map[string]int64{}
	if m == nil {
		return out
	}
	for _, g := range m.Globals {
		if g == nil || !strings.HasPrefix(g.Name, "$go.type.") {
			continue
		}
		key := strings.TrimPrefix(g.Name, "$go.type.")
		_, kind, ok := typeGlobalIDKind(g.Init)
		if !ok {
			continue
		}
		out[key] = kind
	}
	return out
}

func typeGlobalIDKind(init Expr) (id, kind int64, ok bool) {
	in, ok2 := init.(*Instr)
	if !ok2 || in.Op != OpStructNew || len(in.Args) < 2 {
		return 0, 0, false
	}
	c0, ok0 := in.Args[0].(*Const)
	c1, ok1 := in.Args[1].(*Const)
	if !ok0 || !ok1 {
		return 0, 0, false
	}
	if c0.Op != OpI32Const && c0.Op != OpI64Const {
		return 0, 0, false
	}
	if c1.Op != OpI32Const && c1.Op != OpI64Const {
		return 0, 0, false
	}
	return c0.I64, c1.I64, true
}

func pruneReflectArmsInRegion(r Region, inst map[string]bool, idToKey map[int64]string, kinds map[string]int64, byGlobalGet bool, nullTy Type) bool {
	if r == nil {
		return false
	}
	changed := false
	nullRet := func() Region {
		return &Seq{Stmts: []Stmt{
			&Return{Results: []Expr{&Instr{Op: OpRefNull, Type: nullTy}}},
		}}
	}
	stubIfNeeded := func(body *Region) bool {
		if isRefNullReturn(*body, nullTy) {
			return false
		}
		*body = nullRet()
		return true
	}
	switch r := r.(type) {
	case *Seq:
		for _, s := range r.Stmts {
			if reg, ok := s.(Region); ok {
				if pruneReflectArmsInRegion(reg, inst, idToKey, kinds, byGlobalGet, nullTy) {
					changed = true
				}
			}
		}
	case *Block:
		changed = pruneReflectArmsInRegion(r.Body, inst, idToKey, kinds, byGlobalGet, nullTy) || changed
	case *Loop:
		changed = pruneReflectArmsInRegion(r.Body, inst, idToKey, kinds, byGlobalGet, nullTy) || changed
	case *If:
		// ReflectSliceOf / ReflectMapOfEmpty use nested
		// `if i32.eq id, N { return global.get $go.type.KEY }` chains.
		if key, ok := typeKeyFromRegionGlobalGet(r.Then); ok && reflectArmDead(inst, kinds, key) {
			if stubIfNeeded(&r.Then) {
				changed = true
			}
		} else if pruneReflectArmsInRegion(r.Then, inst, idToKey, kinds, byGlobalGet, nullTy) {
			changed = true
		}
		if pruneReflectArmsInRegion(r.Else, inst, idToKey, kinds, byGlobalGet, nullTy) {
			changed = true
		}
	case *Switch:
		for i := range r.Cases {
			c := &r.Cases[i]
			var key string
			var ok bool
			if byGlobalGet {
				key, ok = typeKeyFromRegionGlobalGet(c.Body)
			} else if key, ok = idToKey[c.Value]; !ok {
				key, ok = typeKeyFromRegionGlobalGet(c.Body)
			}
			if ok && reflectArmDead(inst, kinds, key) {
				if stubIfNeeded(&c.Body) {
					changed = true
				}
			} else if pruneReflectArmsInRegion(c.Body, inst, idToKey, kinds, byGlobalGet, nullTy) {
				changed = true
			}
		}
		if pruneReflectArmsInRegion(r.Default, inst, idToKey, kinds, byGlobalGet, nullTy) {
			changed = true
		}
	case *Try:
		changed = pruneReflectArmsInRegion(r.Body, inst, idToKey, kinds, byGlobalGet, nullTy) || changed
		changed = pruneReflectArmsInRegion(r.Handler, inst, idToKey, kinds, byGlobalGet, nullTy) || changed
	case *Dispatch:
		for i := range r.Arms {
			changed = pruneReflectArmsInRegion(r.Arms[i], inst, idToKey, kinds, byGlobalGet, nullTy) || changed
		}
	}
	return changed
}

// isRefNullReturn reports whether r is already `return (ref.null ty)`.
func isRefNullReturn(r Region, nullTy Type) bool {
	seq, ok := r.(*Seq)
	if !ok || len(seq.Stmts) != 1 {
		return false
	}
	ret, ok := seq.Stmts[0].(*Return)
	if !ok || len(ret.Results) != 1 {
		return false
	}
	in, ok := ret.Results[0].(*Instr)
	if !ok || in.Op != OpRefNull {
		return false
	}
	if nullTy == nil {
		return in.Type == nil
	}
	return in.Type != nil && in.Type.Equal(nullTy)
}

// isGlobalGetReturn reports whether r is already `return (global.get name)`.
func isGlobalGetReturn(r Region, global string) bool {
	seq, ok := r.(*Seq)
	if !ok || len(seq.Stmts) != 1 {
		return false
	}
	ret, ok := seq.Stmts[0].(*Return)
	if !ok || len(ret.Results) != 1 {
		return false
	}
	in, ok := ret.Results[0].(*Instr)
	return ok && in.Op == OpGlobalGet && in.Global == global
}

// isEmptyRegion reports whether r is nil or an empty Seq (already blanked).
func isEmptyRegion(r Region) bool {
	if r == nil {
		return true
	}
	seq, ok := r.(*Seq)
	return ok && len(seq.Stmts) == 0
}

// isIdentityParamReturn reports whether r is already `return %param`.
func isIdentityParamReturn(r Region, param *Var) bool {
	if param == nil {
		return false
	}
	seq, ok := r.(*Seq)
	if !ok || len(seq.Stmts) != 1 {
		return false
	}
	ret, ok := seq.Stmts[0].(*Return)
	if !ok || len(ret.Results) != 1 {
		return false
	}
	nm, ok := ret.Results[0].(*Name)
	if !ok {
		return false
	}
	if nm.Var == param {
		return true
	}
	return nm.Raw == param.Name && (nm.Var == nil || nm.Var == param)
}

// reflect.Kind Func — keep TypeAt arms (Implements / TypeFor tokens).
// reflectKindInterface is defined in instantiate.go.
const reflectKindFunc = 19

func reflectArmDead(rr map[string]bool, kinds map[string]int64, key string) bool {
	// rr is ReflectReachable (Round 11); Instantiated fallback when nil.
	if typeKeyInstantiated(rr, key) {
		return false
	}
	// Never strip interface/func descriptors — they are TypeFor / Implements tokens
	// even when no concrete value of that interface type exists.
	switch kinds[key] {
	case reflectKindInterface, reflectKindFunc:
		return false
	}
	// Pointer-to-interface: *error etc. — keep.
	if strings.HasPrefix(key, "*") {
		elem := strings.TrimPrefix(key, "*")
		if kinds[elem] == reflectKindInterface || kinds[elem] == reflectKindFunc {
			return false
		}
	}
	return true
}

func typeKeyFromRegionGlobalGet(r Region) (string, bool) {
	var key string
	var found bool
	walkRegionVals(r, func(e Expr) {
		in, ok := e.(*Instr)
		if !ok || in.Op != OpGlobalGet || !strings.HasPrefix(in.Global, "$go.type.") {
			return
		}
		key = strings.TrimPrefix(in.Global, "$go.type.")
		found = true
	})
	return key, found
}

func typeKeyInstantiated(inst map[string]bool, key string) bool {
	// Exact Instantiated membership only. Do NOT keep map[K]V / []T merely
	// because K/V/T are Instantiated — map[time.Time]struct{} must die when no
	// such map value exists, even though struct{} is ubiquitous.
	// concreteInstantiated also accepts *T ↔ T for pointer/value duality.
	return concreteInstantiated(inst, key)
}

// dropUnreferencedTypeGlobals removes $go.type.* / $go.itab.* globals that
// nothing global.gets anymore (after Reflect* arm pruning).
func dropUnreferencedTypeGlobals(m *Module) {
	if m == nil {
		return
	}
	for round := 0; round < 8; round++ {
		refs := map[string]bool{}
		for _, f := range m.Funcs {
			collectGlobalGets(f.Body, refs)
		}
		for _, g := range m.Globals {
			collectGlobalGetsExpr(g.Init, refs)
		}
		out := m.Globals[:0]
		changed := false
		for _, g := range m.Globals {
			if g == nil {
				continue
			}
			keep := refs[g.Name]
			if !keep && (strings.HasPrefix(g.Name, "$go.type.") ||
				strings.HasPrefix(g.Name, "$go.itab.") ||
				strings.HasPrefix(g.Name, "$go.zero.")) {
				changed = true
				continue
			}
			out = append(out, g)
		}
		m.Globals = out
		if !changed {
			return
		}
	}
}

func initPackagePrefix(name string) string {
	// encoding.json.v2.init.0 → encoding.json.v2
	// time.init.0 → time
	if i := strings.Index(name, ".init"); i >= 0 {
		return name[:i]
	}
	return name
}

func stubMakeBytesArshaler(f *Func) bool {
	if f == nil || len(f.Params) < 2 {
		return false
	}
	// Signature (t, fncs) → fncs; return fncs unchanged.
	fncs := f.Params[1]
	for _, p := range f.Params {
		if p != nil && (p.Name == "fncs" || strings.Contains(refTypeName(p.Typ), "arshaler")) {
			fncs = p
		}
	}
	if fncs == nil {
		return false
	}
	if isIdentityParamReturn(f.Body, fncs) && len(f.Locals) == 0 {
		return false
	}
	f.Body = &Seq{Stmts: []Stmt{
		&Return{Results: []Expr{&Name{Raw: fncs.Name, Var: fncs}}},
	}}
	f.Locals = nil
	return true
}

func tokenKeysInclude(s *InstantiatedSet, keys ...string) bool {
	want := map[string]bool{}
	for _, k := range keys {
		want[k] = true
		want["*"+k] = true
	}
	for _, key := range s.TokenGlobals {
		if want[key] || want[strings.TrimPrefix(key, "*")] {
			return true
		}
	}
	return false
}

func hasByteSliceKey(inst map[string]bool) bool {
	for k := range inst {
		if isInternalNamedByteSlice(k) {
			continue
		}
		if isUint8ElemContainer(k) {
			return true
		}
		switch k {
		case "[]uint8", "[]byte", "*[]uint8", "*[]byte":
			return true
		}
		// Named []byte aliases Instantiated from user types (RawMessage / Value).
		switch strings.TrimPrefix(k, "*") {
		case "encoding.json.jsontext.Value", "encoding.json.RawMessage",
			"jsontext.Value", "json.RawMessage":
			return true
		}
	}
	return false
}

// foldDeadArshalerKinds blanks Kind==Map/Array/Interface arms in
// makeDefaultArshaler when no ReflectReachable type has that kind, and stubs
// the corresponding make*Arshaler helpers so DCE can drop them.
func foldDeadArshalerKinds(m *Module, s *InstantiatedSet) bool {
	if m == nil || s == nil || s.ReflectReachable == nil {
		return false
	}
	type kindFold struct {
		kind    int64
		helpers []string // make*Arshaler name fragments
	}
	folds := []kindFold{
		{reflectKindMap, []string{"makeMapArshaler"}},
		{reflectKindArray, []string{"makeArrayArshaler"}},
		{reflectKindInterface, []string{"makeInterfaceArshaler"}},
	}
	changed := false
	for _, kf := range folds {
		if hasReflectReachableKind(s, m, kf.kind) {
			continue
		}
		for _, f := range m.Funcs {
			if f == nil || f.Body == nil {
				continue
			}
			if strings.Contains(f.Name, "makeDefaultArshaler") {
				if foldKindEqInArshaler(f.Body, kf.kind, kf.helpers) {
					changed = true
				}
			}
			for _, h := range kf.helpers {
				if strings.Contains(f.Name, h) && !strings.Contains(f.Name, "makeDefault") {
					if stubMakeArshalerIdentity(f) {
						changed = true
					}
				}
			}
		}
	}
	return changed
}

func stubMakeArshalerIdentity(f *Func) bool {
	if f == nil || len(f.Params) < 1 || len(f.Results) < 1 {
		return false
	}
	// Same shape as makeTimeArshaler identity: return the arshaler/fncs
	// parameter unchanged. Match result type so IR verify accepts the stub
	// (makeMap returns *arshaler, not $go.iface).
	var fncs *Var
	resTy := f.Results[0]
	for _, p := range f.Params {
		if p == nil {
			continue
		}
		if p.Name == "fncs" || strings.Contains(refTypeName(p.Typ), "arshaler") {
			fncs = p
			break
		}
		if typesEqual(p.Typ, resTy) {
			fncs = p
		}
	}
	if fncs == nil {
		fncs = f.Params[0]
	}
	if fncs == nil || !typesEqual(fncs.Typ, resTy) {
		return false
	}
	if isIdentityParamReturn(f.Body, fncs) && len(f.Locals) == 0 {
		return false
	}
	f.Body = &Seq{Stmts: []Stmt{
		&Return{Results: []Expr{&Name{Raw: fncs.Name, Var: fncs}}},
	}}
	f.Locals = nil
	return true
}

func typesEqual(a, b Type) bool {
	if a == nil || b == nil {
		return a == b
	}
	return a.Equal(b) // Type.Equal is package-local
}

func foldKindEqInArshaler(r Region, kind int64, helperFrags []string) bool {
	if r == nil {
		return false
	}
	changed := false
	switch r := r.(type) {
	case *Seq:
		for _, s := range r.Stmts {
			if reg, ok := s.(Region); ok {
				if foldKindEqInArshaler(reg, kind, helperFrags) {
					changed = true
				}
			}
			if iff, ok := s.(*If); ok {
				if isKindEqConst(iff.Cond, kind) && thenCallsHelper(iff.Then, helperFrags) {
					iff.Cond = &Const{Op: OpI32Const, I64: 0}
					iff.Then = &Seq{}
					changed = true
				}
				if foldKindEqInArshaler(iff.Then, kind, helperFrags) {
					changed = true
				}
				if foldKindEqInArshaler(iff.Else, kind, helperFrags) {
					changed = true
				}
			}
			if sw, ok := s.(*Switch); ok {
				if blankSwitchKindCase(sw, kind, helperFrags) {
					changed = true
				}
			}
		}
	case *Block:
		changed = foldKindEqInArshaler(r.Body, kind, helperFrags) || changed
	case *Loop:
		changed = foldKindEqInArshaler(r.Body, kind, helperFrags) || changed
	case *If:
		if isKindEqConst(r.Cond, kind) && thenCallsHelper(r.Then, helperFrags) {
			r.Cond = &Const{Op: OpI32Const, I64: 0}
			r.Then = &Seq{}
			changed = true
		}
		changed = foldKindEqInArshaler(r.Then, kind, helperFrags) || changed
		changed = foldKindEqInArshaler(r.Else, kind, helperFrags) || changed
	case *Switch:
		if blankSwitchKindCase(r, kind, helperFrags) {
			changed = true
		}
		for i := range r.Cases {
			changed = foldKindEqInArshaler(r.Cases[i].Body, kind, helperFrags) || changed
		}
		changed = foldKindEqInArshaler(r.Default, kind, helperFrags) || changed
	case *Try:
		changed = foldKindEqInArshaler(r.Body, kind, helperFrags) || changed
		changed = foldKindEqInArshaler(r.Handler, kind, helperFrags) || changed
	case *Dispatch:
		for i := range r.Arms {
			changed = foldKindEqInArshaler(r.Arms[i], kind, helperFrags) || changed
		}
	}
	return changed
}

// blankSwitchKindCase redirects makeDefaultArshaler's Kind switch arms
// (Map/Array/Interface) through the default path when that kind is absent
// from ValueReflectReachable. Replacing the case body with a clone of Default
// (makeInvalidArshaler) keeps the switch well-typed.
func blankSwitchKindCase(sw *Switch, kind int64, helperFrags []string) bool {
	if sw == nil {
		return false
	}
	changed := false
	for i := range sw.Cases {
		c := &sw.Cases[i]
		if c.Value != kind || !thenCallsHelper(c.Body, helperFrags) {
			continue
		}
		if sw.Default != nil {
			c.Body = cloneRegionShallow(sw.Default)
		} else {
			c.Body = &Seq{}
		}
		changed = true
	}
	return changed
}

func cloneRegionShallow(r Region) Region {
	if r == nil {
		return &Seq{}
	}
	switch r := r.(type) {
	case *Seq:
		out := &Seq{Pos: r.Pos}
		out.Stmts = append(out.Stmts, r.Stmts...)
		return out
	default:
		// Shared subtree is fine for a pure default return of makeInvalid*.
		return r
	}
}

func isKindEqConst(cond Expr, kind int64) bool {
	in, ok := cond.(*Instr)
	if !ok || in.Op != OpI32Eq || len(in.Args) != 2 {
		return false
	}
	c0, ok0 := in.Args[0].(*Const)
	c1, ok1 := in.Args[1].(*Const)
	if ok1 && c1.Op == OpI32Const && c1.I64 == kind && !ok0 {
		return true
	}
	if ok0 && c0.Op == OpI32Const && c0.I64 == kind && !ok1 {
		return true
	}
	return false
}

func thenCallsHelper(r Region, frags []string) bool {
	found := false
	walkRegionVals(r, func(e Expr) {
		in, ok := e.(*Instr)
		if !ok || in.Op != OpCall {
			return
		}
		for _, frag := range frags {
			if strings.Contains(in.Func, frag) {
				found = true
				return
			}
		}
	})
	return found
}

func foldUint8KindInArshaler(r Region) bool {
	if r == nil {
		return false
	}
	changed := false
	switch r := r.(type) {
	case *Seq:
		for _, s := range r.Stmts {
			if reg, ok := s.(Region); ok {
				if foldUint8KindInArshaler(reg) {
					changed = true
				}
			}
			if iff, ok := s.(*If); ok {
				if isKindEqUint8(iff.Cond) && thenCallsMakeBytes(iff.Then) {
					iff.Cond = &Const{Op: OpI32Const, I64: 0}
					iff.Then = &Seq{}
					changed = true
				}
				if foldUint8KindInArshaler(iff.Then) {
					changed = true
				}
				if foldUint8KindInArshaler(iff.Else) {
					changed = true
				}
			}
		}
	case *Block:
		changed = foldUint8KindInArshaler(r.Body) || changed
	case *Loop:
		changed = foldUint8KindInArshaler(r.Body) || changed
	case *If:
		if isKindEqUint8(r.Cond) && thenCallsMakeBytes(r.Then) {
			r.Cond = &Const{Op: OpI32Const, I64: 0}
			r.Then = &Seq{}
			changed = true
		}
		changed = foldUint8KindInArshaler(r.Then) || changed
		changed = foldUint8KindInArshaler(r.Else) || changed
	case *Switch:
		for i := range r.Cases {
			changed = foldUint8KindInArshaler(r.Cases[i].Body) || changed
		}
		changed = foldUint8KindInArshaler(r.Default) || changed
	case *Try:
		changed = foldUint8KindInArshaler(r.Body) || changed
		changed = foldUint8KindInArshaler(r.Handler) || changed
	case *Dispatch:
		for i := range r.Arms {
			changed = foldUint8KindInArshaler(r.Arms[i]) || changed
		}
	}
	return changed
}

func thenCallsMakeBytes(r Region) bool {
	found := false
	walkRegionVals(r, func(e Expr) {
		in, ok := e.(*Instr)
		if ok && in.Op == OpCall && strings.Contains(in.Func, "makeBytesArshaler") {
			found = true
		}
	})
	return found
}

// foldDeadTokenIfaceEq folds x == tokenGlobal to false only when tokenGlobal
// holds a TypeFor token whose concrete type is not ReflectReachable, the token
// does not escape, and x cannot itself be TypeFor[T](). TypeFor[T]() ==
// TypeFor[T]() is never folded. The scan is linear in IR size.
func foldDeadTokenIfaceEq(m *Module, s *InstantiatedSet) bool {
	if m == nil || s == nil || len(s.TokenGlobals) == 0 {
		return false
	}
	deadTokens := map[string]string{} // global → type key
	escaping := tokenGlobalsThatEscape(m, s.TokenGlobals)
	for gname, key := range s.TokenGlobals {
		base := strings.TrimPrefix(key, "*")
		// Round 11: ReflectReachable (not Instantiated) — time.Now Instantiates
		// time.Time without exposing it to json TypeFor equality.
		if typeReflectReachable(s, key) || typeReflectReachable(s, base) {
			continue
		}
		if escaping[gname] {
			continue
		}
		// reflect.New / Make* can mint values from tokens; do not fold
		// equality while those helpers are live. Interface TypeFor tokens
		// (json isZeroerType) are never Instantiated concretes.
		if s.TokenUsedForAlloc {
			continue
		}
		if typeKeyIsInterface(m, key) {
			continue
		}
		deadTokens[gname] = key
	}
	if len(deadTokens) == 0 {
		return false
	}
	changed := false
	for _, f := range m.Funcs {
		if f == nil || f.Body == nil {
			continue
		}
		if foldTokenEqInFunc(f, deadTokens) {
			changed = true
		}
	}
	return changed
}

func typeKeyIsInterface(m *Module, key string) bool {
	if m == nil || key == "" {
		return false
	}
	kinds := typeKeyKind(m)
	base := strings.TrimPrefix(key, "*")
	return kinds[key] == reflectKindInterface || kinds[base] == reflectKindInterface
}

func tokenGlobalsThatEscape(m *Module, tokens map[string]string) map[string]bool {
	escaping := map[string]bool{}
	if m == nil {
		return escaping
	}
	check := func(e Expr) {
		in, ok := e.(*Instr)
		if !ok {
			return
		}
		if in.Op == OpCall {
			for _, a := range in.Args {
				if g := globalGetName(a); g != "" && tokens[g] != "" {
					// Comparison helpers may load the token; alloc/other calls escape.
					if !isReflectTypeInspectCall(in.Func) && in.Func != "" {
						escaping[g] = true
					}
				}
			}
		}
		if in.Op == OpGlobalSet && in.Global != "" && len(in.Args) > 0 {
			if g := globalGetName(in.Args[0]); g != "" && tokens[g] != "" && in.Global != g {
				escaping[g] = true
			}
		}
	}
	for _, f := range m.Funcs {
		if f == nil || f.Body == nil {
			continue
		}
		walkRegionVals(f.Body, check)
	}
	return escaping
}

func globalGetName(e Expr) string {
	switch e := e.(type) {
	case *Instr:
		if e.Op == OpGlobalGet {
			return e.Global
		}
		if e.Op == OpRefCast && len(e.Args) == 1 {
			return globalGetName(e.Args[0])
		}
	}
	return ""
}

func foldTokenEqInFunc(f *Func, deadTokens map[string]string) bool {
	typeForKeys := map[string]bool{}
	tokenLoads := map[string]int{}
	walkRegionVals(f.Body, func(e Expr) {
		if key := typeForCallKey(e); key != "" {
			typeForKeys[key] = true
			typeForKeys[strings.TrimPrefix(key, "*")] = true
		}
		if g := globalGetName(e); g != "" {
			if _, ok := deadTokens[g]; ok {
				tokenLoads[g]++
			}
		}
	})
	changed := false
	var walk func(Region)
	walk = func(r Region) {
		if r == nil {
			return
		}
		switch r := r.(type) {
		case *Seq:
			loadsInSeq := map[string]int{}
			walkRegionVals(r, func(e Expr) {
				if g := globalGetName(e); g != "" {
					if _, ok := deadTokens[g]; ok {
						loadsInSeq[g]++
					}
				}
			})
			for i, stmt := range r.Stmts {
				iff, ok := stmt.(*If)
				if !ok {
					continue
				}
				nm, ok := iff.Cond.(*Name)
				if !ok || nm.Raw == "" {
					continue
				}
				gname, key, ok := deadTokenEqCandidate(r.Stmts[:i], nm.Raw, deadTokens)
				if !ok {
					continue
				}
				// Never fold TypeFor[T]()==TypeFor[T]() or a compare whose
				// other operand can be the same TypeFor token.
				if typeForKeys[key] || typeForKeys[strings.TrimPrefix(key, "*")] {
					continue
				}
				if loadsInSeq[gname] != 1 && tokenLoads[gname] != 1 {
					continue
				}
				iff.Cond = &Const{Op: OpI32Const, I64: 0}
				iff.Then = &Seq{}
				changed = true
			}
			for _, stmt := range r.Stmts {
				if reg, ok := stmt.(Region); ok {
					walk(reg)
				}
			}
		case *Block:
			walk(r.Body)
		case *Loop:
			walk(r.Body)
		case *If:
			walk(r.Then)
			walk(r.Else)
		case *Switch:
			for i := range r.Cases {
				walk(r.Cases[i].Body)
			}
			walk(r.Default)
		case *Try:
			walk(r.Body)
			walk(r.Handler)
		case *Dispatch:
			for i := range r.Arms {
				walk(r.Arms[i])
			}
		}
	}
	walk(f.Body)
	return changed
}

func deadTokenEqCandidate(stmts []Stmt, eqName string, deadTokens map[string]string) (string, string, bool) {
	foundEq := false
	var gname, key string
	nLoad := 0
	for _, s := range stmts {
		walkStmtVals(s, func(e Expr) {
			if g := globalGetName(e); g != "" {
				if k, ok := deadTokens[g]; ok {
					gname, key = g, k
					nLoad++
				}
			}
		})
		if as, ok := s.(*Assign); ok {
			for _, d := range as.Lhs {
				if destKey(d) == eqName {
					foundEq = true
				}
			}
		}
	}
	if !foundEq || nLoad != 1 || gname == "" {
		return "", "", false
	}
	return gname, key, true
}
