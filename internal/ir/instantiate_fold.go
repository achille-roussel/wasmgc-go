package ir

import "strings"

// foldMakeTimeArshaler replaces makeTimeArshaler with an identity when neither
// time.Time nor time.Duration is value-instantiated. The function's only job is
// to install time-specific marshal closures when t equals a TypeFor token; if
// those types never exist as values, returning fncs unchanged is sound and
// lets DCE drop ~120 KiB of time.
func foldMakeTimeArshaler(m *Module, s *InstantiatedSet) bool {
	if timeTypesInstantiated(s) {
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

// foldMakeDefaultBytesKind blanks Elem().Kind()==Uint8 arms in makeDefaultArshaler
// when no Instantiated slice/array has a Uint8 element (and dyn reflect cannot
// mint one).
func timeTypesInstantiated(s *InstantiatedSet) bool {
	for _, k := range []string{"time.Time", "*time.Time", "time.Duration", "*time.Duration"} {
		if s.Instantiated[k] {
			return true
		}
	}
	return false
}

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
// live reflect.Value / iface payload — a non-Instantiated C can never match.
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
	for _, pkg := range []string{
		"encoding.base64", "encoding.base32", "encoding.hex", "time",
	} {
		if s.TokenUsedForAlloc && packageHasToken(s, pkg) {
			continue
		}
		// makeBytesArshaler still needs StdEncoding / hex tables when Uint8
		// elems are Instantiated — blanking init leaves those globals nil and
		// AppendEncode nil-derefs. StdEncoding / Location existing as package
		// globals does not by itself keep these inits.
		if bytesLive && (pkg == "encoding.base64" || pkg == "encoding.base32" || pkg == "encoding.hex") {
			continue
		}
		if pkg == "time" && timeTypesInstantiated(s) {
			continue
		}
		// If any package global is still read, init must run (StdEncoding,
		// localLoc, …).
		if packageGlobalsStillRead(m, pkg) {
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
		f.Body = &Seq{}
		f.Locals = nil
		changed = true
	}
	return changed
}

// packageGlobalsStillRead reports whether any global named pkg.* is still
// global.got somewhere in the module (excluding the package's own inits).
func packageGlobalsStillRead(m *Module, pkg string) bool {
	if m == nil || pkg == "" {
		return false
	}
	prefix := pkg + "."
	read := map[string]bool{}
	for _, f := range m.Funcs {
		if f == nil || f.Body == nil {
			continue
		}
		if isPackageInit(f.Name) && strings.HasPrefix(f.Name, prefix) {
			continue
		}
		collectGlobalGets(f.Body, read)
	}
	for name := range read {
		if strings.HasPrefix(name, prefix) {
			return true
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
	key := strings.TrimPrefix(in.Func, "reflect.TypeFor$")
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
// ReflectPointerTo switch arms whose concrete type is not Instantiated.
// Sound: those helpers only run on live reflect.Type / reflect.Value payloads;
// a non-Instantiated T can never appear. Blanking removes global.get of
// $go.type.T so dropUnreferencedTypeGlobals can reclaim descriptors.
func pruneReflectTypeArms(m *Module, s *InstantiatedSet) bool {
	if m == nil || s == nil {
		return false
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
	for _, t := range targets {
		f := m.LookupFunc(t.name)
		if f == nil || f.Body == nil {
			continue
		}
		if pruneReflectArmsInRegion(f.Body, s.Instantiated, idToKey, kinds, t.byGlobal, t.nullTy) {
			changed = true
		}
	}
	if stubDeadFieldTypeHelpers(m, s) {
		changed = true
	}
	return changed
}

// stubDeadFieldTypeHelpers blanks $go.fieldType.* for structs that are not
// Instantiated. Their bodies global.get nested $go.type.* descriptors, which
// otherwise keep the whole time.* type graph alive after Reflect* arms are
// nulled. getField/setField die via PruneUnreachable once type globals drop.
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
		key, ok := fieldHelperTypeKey(f.Name)
		if !ok || concreteInstantiated(s.Instantiated, key) {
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
			r.Then = nullRet()
			changed = true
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
				c.Body = nullRet()
				changed = true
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

// reflect.Kind Interface / Func — keep TypeAt arms (Implements / TypeFor tokens).
const (
	reflectKindFunc      = 19
	reflectKindInterface = 20
)

func reflectArmDead(inst map[string]bool, kinds map[string]int64, key string) bool {
	if typeKeyInstantiated(inst, key) {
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
// holds a TypeFor token whose concrete type is not Instantiated, the token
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
		if s.Instantiated[key] || s.Instantiated[base] || s.Instantiated["*"+base] {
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
