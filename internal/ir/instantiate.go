package ir

import "strings"

// pruneInstRoundsForTest records how many outer fixed-point rounds the last
// PruneNonInstantiatedTypes call executed (1-based). Tests assert early exit.
var pruneInstRoundsForTest int

// LastPruneNonInstantiatedRounds returns the outer fixed-point round count from
// the most recent PruneNonInstantiatedTypes call (1-based; 0 if never called).
func LastPruneNonInstantiatedRounds() int { return pruneInstRoundsForTest }

// PruneNonInstantiatedTypes is Round 9's closed-world instantiated-type pass,
// extended in Round 11 with ReflectReachable gating. It folds reflect.Type
// token equality and Kind checks that are unreachable given the concrete
// types that can actually be observed via any/reflect, then DCE's the
// resulting dead encoding/json time, map/array/interface arshalers, and
// base64/base32/hex paths. Reflect* table arms and field helpers for
// non-ReflectReachable types are blanked so descriptors can die.
//
// Fixed-point with reachability: folding can kill calls, which drops more
// Instantiated / ReflectReachable seeds on the next round.
func PruneNonInstantiatedTypes(m *Module) {
	pruneInstRoundsForTest = 0
	if m == nil {
		return
	}
	for round := 0; round < 8; round++ {
		pruneInstRoundsForTest = round + 1
		s := AnalyzeInstantiatedTypes(m)
		changed := FoldNonInstantiatedReflect(m, s)
		// TypeAssert arm pruning stays deferred: Instantiated seeding still
		// misses some concretes that errors.As / iface conversion need.
		if blankDeadPackageInits(m, s) {
			changed = true
		}
		if scrubDeadTypeForInits(m, s) {
			changed = true
		}
		// Round 11: blank Reflect* arms / fieldType helpers for types that
		// are not ReflectReachable. Instantiated must not seed from those
		// tables (circular); ReflectReachable only consumes them.
		if pruneReflectTypeArms(m, s) {
			changed = true
		}
		PruneUnreachable(m)
		scrubbed := scrubDeadGlobalStores(m)
		emptied := pruneEmptyInits(m)
		// PruneUnreachable is idempotent on an unchanged module (filters
		// Funcs/Globals; may re-set _jsCallback Export). Skip the second
		// pass when scrub + empty-init made no IR changes.
		if scrubbed || emptied {
			PruneUnreachable(m)
		}
		if round == 0 || changed {
			dropUnreferencedTypeGlobals(m)
		}
		if !changed {
			return
		}
	}
}

// InstantiatedSet is the closed-world set of concrete Go type keys that can
// exist as runtime VALUES (not mere reflect.Type tokens from TypeFor).
type InstantiatedSet struct {
	// Instantiated maps TypeKey → true for value-instantiated concretes.
	Instantiated map[string]bool
	// ReflectReachable maps TypeKey → true for concretes whose reflect.Type
	// or reflect.Value can be observed (Round 11). Subset of Instantiated
	// plus escaped/inspected TypeFor roots, closed under structure.
	ReflectReachable map[string]bool
	// ValueReflectReachable is the any-boxed / any-sink subset of
	// ReflectReachable (no TypeFor-only roots). Kind folds and makeTime gate
	// on this so TypeFor[map[string]any]() tokens do not keep makeMapArshaler.
	ValueReflectReachable map[string]bool
	// IfaceCanReachAny maps interface TypeKey → true when values of that
	// interface can flow into any / reflect.ValueOf / panic / fmt.
	IfaceCanReachAny map[string]bool
	// TypeForInspectedKeys is the closed set of TypeFor[T] keys whose
	// descriptors are read (NumField/Field/Name/String/…) plus structural
	// constituents. fieldType helpers must stay live for these structs.
	TypeForInspectedKeys map[string]bool
	// TokenGlobals are package globals that hold TypeFor tokens (e.g.
	// encoding.json.v2.timeTimeType). Equality against these can fold to false
	// when the token's concrete type is not Instantiated.
	TokenGlobals map[string]string // global name → concrete TypeKey
	// HasUint8Elem is true when some Instantiated slice/array has element
	// underlying kind Uint8 (including []byte, [N]byte, named byte, json.RawMessage).
	HasUint8Elem bool
	// HasReflectUint8Elem is true when some ReflectReachable slice/array has
	// a Uint8 element — gates makeBytesArshaler (Round 11).
	HasReflectUint8Elem bool
	// DynReflect is true when SliceOf/ArrayOf/MapOf/StructOf/etc. are
	// call-reachable.
	DynReflect bool
	// SliceOfReachable is true when reflect.SliceOf / ArrayOf (or the
	// runtime helpers) can run — they may mint []byte from a Type token.
	SliceOfReachable bool
	// SliceOfMayMintUint8 is true when SliceOf/ArrayOf can receive a
	// uint8-kind element type or an unknown reflect.Type.
	SliceOfMayMintUint8 bool
	// TokenUsedForAlloc is true when ReflectNew/MakeSlice/etc. are reachable
	// while TypeFor tokens exist — those tokens may be allocated as values.
	TokenUsedForAlloc bool
	// ReflectPointerTo / ReflectMethodAPI / ReflectDynMake track whether
	// those reflect APIs are call-reachable (closure rules for Round 11).
	ReflectPointerTo bool
	ReflectMethodAPI bool
	ReflectDynMake   bool
	// ReflectArrayOf / ReflectMapOf: dyn constructors that can mint any
	// [N]T / map[K]V — Kind folds must not blank makeArray/makeMap when live.
	ReflectArrayOf bool
	ReflectMapOf   bool

	// sanitizedFieldKeys caches sanitizeTypeKey variants of ReflectReachable
	// and TypeForInspectedKeys (plus Instantiated when ReflectReachable is
	// nil) for O(1) fieldHelperTypeReachable lookups. Populated lazily on
	// first use; those maps are not mutated after AnalyzeInstantiatedTypes
	// returns this set.
	sanitizedFieldKeys map[string]bool
}

// AnalyzeInstantiatedTypes computes Instantiated from export-reachable IR.
// Fixed point: live package inits, global RefFunc tables (stdlib tests),
// interface methods of already-Instantiated concretes, and TypeFor tokens
// that escape into reflect.New / SliceOf / … all feed the next round.
func AnalyzeInstantiatedTypes(m *Module) *InstantiatedSet {
	s := &InstantiatedSet{
		Instantiated: map[string]bool{},
		TokenGlobals: map[string]string{},
	}
	if m == nil {
		return s
	}
	liveFn, liveGl := reachableFromExports(m)
	scanAll := len(liveFn) == 0
	testPkgs := packagesWithGoTests(m)

	// TypeFor holder globals are a property of the IR, not of Instantiated.
	// Compute the full-module TypeFor index once and derive holders from it;
	// share both across escape collection and computeReflectReachable.
	// The pre-index covers every function so later seedFn growth still finds
	// TypeFor sites; per-round escapeFn filters which funcs are scanned.
	typeForIdx := buildTypeForFuncIndex(m, nil, true)
	glHolders := typeForGlobalHoldersWith(m, typeForIdx)

	// collectInstantiatedFromFunc only writes Instantiated (does not read it),
	// so each function body needs at most one scan per AnalyzeInstantiatedTypes
	// call. Functions previously skipped by skipFoldableSeedFunc are retried
	// when Instantiated grows and the skip condition lifts.
	scannedFn := map[string]bool{}

	var seedFn map[string]bool
	var seedGl map[string]bool
	for round := 0; round < 16; round++ {
		// Export reachability already includes live package inits and itab
		// RefFunc methods. Instantiated-concrete methods are added so a
		// value constructed only inside an interface method still seeds.
		seedFn, seedGl = reachableForInstantiated(m, s.Instantiated)
		if s.TokenGlobals == nil || len(s.TokenGlobals) == 0 {
			for _, f := range m.Funcs {
				if f == nil || f.Body == nil || !isPackageInit(f.Name) {
					continue
				}
				if !scanAll && liveFn != nil && !liveFn[f.Name] {
					continue
				}
				collectTypeTokenGlobals(f.Body, s.TokenGlobals)
			}
		}
		if len(seedFn) == 0 {
			seedFn, seedGl = liveFn, liveGl
		} else {
			for n := range liveFn {
				seedFn[n] = true
			}
			for n := range liveGl {
				seedGl[n] = true
			}
		}
		before := len(s.Instantiated)
		for _, f := range m.Funcs {
			if f == nil || f.Body == nil {
				continue
			}
			if scannedFn[f.Name] {
				continue
			}
			if !scanAll && !seedFn[f.Name] {
				continue
			}
			if strings.HasPrefix(f.Name, "reflect.TypeFor$") {
				continue
			}
			if isReflectTypeTableFunc(f.Name) || isTimeArshalerSeedFunc(f.Name) {
				continue
			}
			// Skip time/json/base64/bytes bodies only while those packages'
			// value types are not yet Instantiated and this is not a test
			// package. Stdlib tests (time.Test*, encoding.json.Test*) and
			// programs that actually construct Time / []byte must seed.
			if skipFoldableSeedFunc(f.Name, s.Instantiated, testPkgs) {
				continue
			}
			byteIR := funcInPackages(f.Name, testPkgs) || isGoTestFuncName(f.Name)
			collectInstantiatedFromFunc(f, s.Instantiated, byteIR)
			scannedFn[f.Name] = true
		}
		seedLiveGlobalTypes(m, seedGl, scanAll, s.Instantiated, testPkgs)
		seedTypeForEscapesFromGlobals(m, seedGl, scanAll, s.Instantiated, glHolders)
		escapeFn := map[string]bool{}
		considerEscape := func(name string) {
			if name == "" || strings.HasPrefix(name, "reflect.TypeFor$") {
				return
			}
			if isReflectTypeTableFunc(name) || isTimeArshalerSeedFunc(name) {
				return
			}
			if skipFoldableSeedFunc(name, s.Instantiated, testPkgs) {
				return
			}
			escapeFn[name] = true
		}
		if scanAll {
			for _, f := range m.Funcs {
				if f != nil {
					considerEscape(f.Name)
				}
			}
		} else {
			for name := range seedFn {
				considerEscape(name)
			}
		}
		escaped := map[string]bool{}
		typeForEscapedKeysWith(m, escapeFn, false, glHolders, typeForIdx, escaped)
		markEscapedTypeForKeys(s.Instantiated, escaped)
		closeInstantiated(m, s.Instantiated, testPkgs)
		if round > 0 && len(s.Instantiated) == before {
			break
		}
	}

	// Token globals: assigned from TypeFor$T in package inits.
	for _, f := range m.Funcs {
		if f == nil || f.Body == nil || !isPackageInit(f.Name) {
			continue
		}
		if !scanAll && !liveFn[f.Name] && (seedFn == nil || !seedFn[f.Name]) {
			continue
		}
		collectTypeTokenGlobals(f.Body, s.TokenGlobals)
	}

	s.HasUint8Elem = hasUint8ElemType(s.Instantiated) ||
		hasUint8ElemFromTypeDescs(m, s.Instantiated)
	s.DynReflect = dynReflectReachable(m, seedFn, scanAll)
	s.SliceOfReachable = sliceOfOrArrayOfReachable(m, seedFn, scanAll)
	s.SliceOfMayMintUint8 = sliceOfMayMintUint8(m, seedFn, scanAll, s)

	for _, f := range m.Funcs {
		if f == nil || f.Body == nil {
			continue
		}
		if !scanAll && seedFn != nil && !seedFn[f.Name] {
			continue
		}
		if callsReflectAlloc(f.Body) {
			s.TokenUsedForAlloc = true
			break
		}
	}
	// Round 11: ReflectReachable / IfaceCanReachAny — gate folds & descriptor
	// pruning on types that can actually be observed via reflect/any.
	s.computeReflectReachable(m, seedFn, scanAll, false, glHolders, typeForIdx)
	s.HasReflectUint8Elem = hasReflectUint8Elem(s, m)
	return s
}

// collectInstantiatedFromFunc seeds Instantiated from real value constructions
// in f. Iface→iface assert reboxing (struct.new $go.iface J.@.C, iface.data)
// must not seed C — TypeAssert arms enumerate every implementer including
// types that never exist as values (jsontext.Value, *time.Time, …).
func collectInstantiatedFromFunc(f *Func, out map[string]bool, byteIR bool) {
	if f == nil || f.Body == nil {
		return
	}
	keyOf := typeKeyFromIRType
	if byteIR {
		keyOf = typeKeyFromIRTypeBytes
	}
	for _, v := range f.Params {
		if v != nil {
			seedConstructedKey(out, keyOf(v.Typ), f.Name, byteIR)
		}
	}
	for _, t := range f.Results {
		seedConstructedKey(out, keyOf(t), f.Name, byteIR)
	}
	for _, v := range f.Locals {
		if v != nil {
			seedConstructedKey(out, keyOf(v.Typ), f.Name, byteIR)
		}
	}
	fromIfaceData := namesFromIfaceData(f.Body)
	itabNames := namesHoldingItabGlobals(f.Body)
	walkRegionVals(f.Body, func(e Expr) {
		in, ok := e.(*Instr)
		if !ok {
			return
		}
		switch in.Op {
		case OpIfaceMake:
			if in.Global != "" && strings.Contains(in.Global, ".@.") {
				if key := concreteKeyFromItab(in.Global); key != "" {
					if ifaceMakeIsTypedNil(in) {
						return
					}
					seedIfaceConcrete(out, key, f.Name, byteIR)
				}
			}
		case OpStructNew, OpStructNewDefault:
			ref, ok := in.Type.(*Ref)
			if !ok || ref.Named == "" {
				return
			}
			if key := keyOf(ref); key != "" && key != "any" {
				seedConstructedKey(out, key, f.Name, byteIR)
				return
			}
			if ref.Named != "$go.iface" || len(in.Args) < 2 {
				return
			}
			data := in.Args[1]
			if isRefNull(data) {
				return
			}
			if nameFromIfaceDataExpr(data, fromIfaceData) {
				return
			}
			if key := itabGlobalKey(in.Args[0]); key != "" {
				seedIfaceConcrete(out, key, f.Name, byteIR)
				return
			}
			// Lowering often does: t = global.get $go.itab.I.@.C; struct.new iface t, data
			if key := itabKeyFromName(in.Args[0], itabNames); key != "" {
				seedIfaceConcrete(out, key, f.Name, byteIR)
			}
		case OpArrayNew, OpArrayNewDefault, OpArrayNewFixed, OpArrayNewData:
			if key := keyOf(in.Type); key != "" {
				seedConstructedKey(out, key, f.Name, byteIR)
			}
		}
	})
}

// namesHoldingItabGlobals maps local/temp names → concrete TypeKey for
// assigns shaped like: t = (ref.cast)(global.get $go.itab.I.@.C)
func namesHoldingItabGlobals(r Region) map[string]string {
	out := map[string]string{}
	if r == nil {
		return out
	}
	const multi = "<multi>"
	changed := true
	for changed {
		changed = false
		walkRegionStmts(r, func(s Stmt) {
			as, ok := s.(*Assign)
			if !ok || as.Rhs == nil || len(as.Lhs) == 0 {
				return
			}
			key := itabGlobalKey(as.Rhs)
			if key == "" {
				key = itabKeyFromName(as.Rhs, out)
			}
			if key == "" || key == multi {
				return
			}
			for _, d := range as.Lhs {
				n := destKey(d)
				if n == "" {
					continue
				}
				prev, seen := out[n]
				if !seen {
					out[n] = key
					changed = true
					continue
				}
				if prev != key && prev != multi {
					// Monotonic: two different itabs → unknown, never flip back.
					out[n] = multi
					changed = true
				}
			}
		})
	}
	return out
}

func itabKeyFromName(e Expr, itabNames map[string]string) string {
	switch e := e.(type) {
	case *Name:
		if e.Raw != "" {
			if k := itabNames[e.Raw]; k != "" && k != "<multi>" {
				return k
			}
		}
		if e.Var != nil {
			if k := itabNames[e.Var.Name]; k != "" && k != "<multi>" {
				return k
			}
		}
		if e.Temp != nil {
			if k := itabNames[e.Temp.Name]; k != "" && k != "<multi>" {
				return k
			}
		}
	case *Instr:
		if e.Op == OpRefCast && len(e.Args) == 1 {
			return itabKeyFromName(e.Args[0], itabNames)
		}
	}
	return ""
}

func seedTypeKey(out map[string]bool, key string) {
	if key == "" || key == "any" {
		return
	}
	out[key] = true
}

// seedConstructedKey Instantiated a struct.new / array.new type.
// Stdlib helpers that allocate []byte buffers must not pin makeBytesArshaler.
func seedConstructedKey(out map[string]bool, key, funcName string, byteIR bool) {
	if key == "" || key == "any" {
		return
	}
	if isBufferishUint8Type(key) && isStdlibBufferSeedFunc(funcName) && !byteIR {
		return
	}
	out[key] = true
}

func isReflectTypeTableFunc(name string) bool {
	switch name {
	case "runtime.ReflectNew", "runtime.ReflectMakeSlice", "runtime.ReflectMakeMap",
		"runtime.ReflectTypeAt", "runtime.ReflectPointerTo", "runtime.ReflectSliceOf",
		"runtime.ReflectMapOfEmpty", "runtime.ReflectMapOf", "runtime.ReflectArrayOf",
		"runtime.ReflectMapKey", "runtime.ReflectMapElem", "runtime.ReflectPtrElem",
		"runtime.ReflectSliceElem":
		return true
	}
	if strings.HasPrefix(name, "$go.fieldType.") || strings.HasPrefix(name, "$go.getField.") ||
		strings.HasPrefix(name, "$go.setField.") || strings.HasPrefix(name, "$go.addrField.") ||
		strings.HasPrefix(name, "$go.eq.") || strings.HasPrefix(name, "$go.zeroArray.") ||
		strings.HasPrefix(name, "$go.vclone.") || strings.HasPrefix(name, "$go.vcopy.") {
		return true
	}
	if strings.HasPrefix(name, "reflect.TypeAssert$") {
		return true
	}
	return false
}

func isTimeArshalerSeedFunc(name string) bool {
	if strings.Contains(name, "makeTimeArshaler") || strings.Contains(name, "timeArshaler") ||
		strings.Contains(name, "makeBytesArshaler") {
		return true
	}
	if strings.HasPrefix(name, "encoding.json.v2.appendTime") ||
		strings.HasPrefix(name, "encoding.json.v2.parseTime") ||
		strings.HasPrefix(name, "encoding.json.v2.makeTime") ||
		strings.HasPrefix(name, "encoding.json.v2.clos.") {
		return true
	}
	return false
}

func isFoldableStdlibSeedFunc(name string) bool {
	// Packages whose Instantiated state is decided by user/app code, not by
	// their own bodies (json/bytes internals allocate []byte buffers that
	// must not keep makeBytesArshaler when the app never marshals []byte).
	for _, p := range []string{
		"time.", "(*time.",
		"encoding.base64.", "encoding.base32.", "encoding.hex.",
		"bytes.", "(*bytes.",
		"encoding.json.", "(*encoding.json.",
		// encoding/json/v2 is emitted with package path "json".
		"json.", "(*json.",
	} {
		if strings.HasPrefix(name, p) {
			return true
		}
	}
	return false
}

// seedIfaceConcrete Instantiated a concrete type boxed into an iface.
// Stdlib bodies that box []uint8 / jsontext.Value (fmt printing buffers,
// json wire) must not pin makeBytesArshaler — only app-level boxes do.
func seedIfaceConcrete(out map[string]bool, key, funcName string, byteIR bool) {
	if key == "" {
		return
	}
	if isBufferishUint8Type(key) && isStdlibBufferSeedFunc(funcName) && !byteIR {
		return
	}
	out[key] = true
}

func isStdlibBufferSeedFunc(name string) bool {
	if isFoldableStdlibSeedFunc(name) {
		return true
	}
	if isStdlibInternalType(irFuncPackage(name) + ".X") {
		return true
	}
	for _, p := range []string{
		"fmt.", "(*fmt.",
		"strings.", "(*strings.",
		"unicode.", "strconv.", "bufio.",
		"log.", "(*log.",
		"reflect.", "(*reflect.",
		"runtime.", "(*runtime.",
		"io.", "(*io.",
		"os.", "(*os.",
	} {
		if strings.HasPrefix(name, p) {
			return true
		}
	}
	return false
}

// packagesWithGoTests returns packages that define Test/Benchmark/Example/Fuzz
// funcs. Compiling those packages' tests must Instantiated types the tests
// construct (time.Time, []byte) even though app programs skip seeding from
// the same package bodies.
func packagesWithGoTests(m *Module) map[string]bool {
	out := map[string]bool{}
	if m == nil {
		return out
	}
	for _, f := range m.Funcs {
		if f == nil || !isGoTestFuncName(f.Name) {
			continue
		}
		if pkg := irFuncPackage(f.Name); pkg != "" {
			out[pkg] = true
		}
	}
	return out
}

func funcInPackages(name string, pkgs map[string]bool) bool {
	if len(pkgs) == 0 || name == "" {
		return false
	}
	return pkgs[irFuncPackage(name)]
}

func typeInPackages(key string, pkgs map[string]bool) bool {
	if len(pkgs) == 0 || key == "" {
		return false
	}
	return pkgs[typeKeyPackage(strings.TrimPrefix(key, "*"))]
}

func isGoTestFuncName(name string) bool {
	name = stripIRClosures(name)
	ident := name
	if i := strings.LastIndex(name, "."); i >= 0 {
		ident = name[i+1:]
	}
	for _, p := range []string{"Test", "Benchmark", "Example", "Fuzz"} {
		if strings.HasPrefix(ident, p) {
			rest := ident[len(p):]
			if rest == "" || rest[0] < 'a' || rest[0] > 'z' {
				return true
			}
		}
	}
	return false
}

// stripIRInitIndex maps encoding.json.init.0 → encoding.json.init so
// irFuncPackage returns encoding.json. Package inits box test-table values
// (unmarshalTests.ptr) into any; treating init.0 as package "encoding.json.init"
// skipped those boxes and stubbed fieldType helpers.
func stripIRInitIndex(name string) string {
	i := strings.LastIndex(name, ".init.")
	if i < 0 {
		return name
	}
	rest := name[i+len(".init."):]
	if rest == "" {
		return name
	}
	for _, c := range rest {
		if c < '0' || c > '9' {
			return name
		}
	}
	return name[:i+len(".init")]
}

func stripIRClosures(name string) string {
	for {
		i := strings.LastIndex(name, ".func")
		if i < 0 {
			return name
		}
		rest := name[i+5:]
		if rest == "" {
			return name
		}
		for _, c := range rest {
			if c < '0' || c > '9' {
				return name
			}
		}
		name = name[:i]
	}
}

func irFuncPackage(name string) string {
	name = stripIRClosures(name)
	name = stripIRInitIndex(name)
	if strings.HasPrefix(name, "(*") {
		inner := strings.TrimPrefix(name, "(*")
		if i := strings.Index(inner, ")"); i >= 0 {
			return typeKeyPackage(inner[:i])
		}
	}
	parts := strings.Split(name, ".")
	for i, p := range parts {
		if p == "" {
			continue
		}
		if p[0] >= 'A' && p[0] <= 'Z' {
			if i == 0 {
				return ""
			}
			return strings.Join(parts[:i], ".")
		}
	}
	if len(parts) >= 2 {
		return strings.Join(parts[:len(parts)-1], ".")
	}
	return name
}

func typeKeyPackage(typ string) string {
	typ = strings.TrimPrefix(typ, "*")
	parts := strings.Split(typ, ".")
	for i, p := range parts {
		if p == "" {
			continue
		}
		if (p[0] >= 'A' && p[0] <= 'Z') || p[0] == '[' {
			if i == 0 {
				return ""
			}
			return strings.Join(parts[:i], ".")
		}
	}
	return typ
}

func skipFoldableSeedFunc(name string, inst map[string]bool, testPkgs map[string]bool) bool {
	if funcInPackages(name, testPkgs) || isGoTestFuncName(name) {
		return false
	}
	if !isFoldableStdlibSeedFunc(name) {
		return false
	}
	if strings.HasPrefix(name, "time.") || strings.HasPrefix(name, "(*time.") {
		return !timeTypesInstantiated(&InstantiatedSet{Instantiated: inst})
	}
	if hasUint8ElemType(inst) || hasByteSliceKey(inst) {
		return false
	}
	return true
}

// reachableForInstantiated is export reachability that includes live package
// inits, walks global initializers (stdlib test tables store Test funcs as
// RefFunc), and follows itab methods of already-Instantiated concretes.
func reachableForInstantiated(m *Module, inst map[string]bool) (map[string]bool, map[string]bool) {
	live := map[string]bool{}
	liveGl := map[string]bool{}
	if m == nil {
		return live, liveGl
	}
	byName := make(map[string]*Func, len(m.Funcs))
	for _, f := range m.Funcs {
		if f != nil {
			byName[f.Name] = f
		}
	}
	byGlobal := make(map[string]*Global, len(m.Globals))
	for _, g := range m.Globals {
		if g != nil {
			byGlobal[g.Name] = g
		}
	}
	var q, gq []string
	mark := func(name string) {
		if name == "" || live[name] {
			return
		}
		if _, ok := byName[name]; !ok {
			return
		}
		live[name] = true
		q = append(q, name)
	}
	markGl := func(name string) {
		if name == "" || liveGl[name] {
			return
		}
		if _, ok := byGlobal[name]; !ok {
			return
		}
		liveGl[name] = true
		gq = append(gq, name)
	}
	for _, f := range m.Funcs {
		if f != nil && f.Export != "" {
			mark(f.Name)
		}
	}
	for len(q) > 0 || len(gq) > 0 {
		for len(q) > 0 {
			name := q[0]
			q = q[1:]
			f := byName[name]
			if f == nil || f.Body == nil {
				continue
			}
			walkRegionVals(f.Body, func(e Expr) {
				in, ok := e.(*Instr)
				if !ok {
					return
				}
				switch in.Op {
				case OpCall, OpCallRef, OpRefFunc:
					mark(in.Func)
				case OpGlobalGet, OpGlobalSet:
					markGl(in.Global)
				case OpIfaceCall:
					markInstantiatedIfaceMethods(m, inst, in, mark)
				}
			})
		}
		for len(gq) > 0 {
			name := gq[0]
			gq = gq[1:]
			g := byGlobal[name]
			if g == nil {
				continue
			}
			walkGlobalInit(g.Init, func(in *Instr) {
				switch in.Op {
				case OpCall, OpCallRef, OpRefFunc:
					mark(in.Func)
				case OpGlobalGet:
					markGl(in.Global)
				}
			})
			if strings.HasPrefix(name, "$go.itab.") {
				key := concreteKeyFromItab(name)
				if concreteInstantiated(inst, key) {
					walkGlobalInit(g.Init, func(in *Instr) {
						if in.Op == OpRefFunc {
							mark(in.Func)
						}
					})
				}
			}
		}
	}
	// Instantiated concretes may be invoked through any live itab for that type.
	if len(inst) > 0 {
		for _, g := range m.Globals {
			if g == nil || !strings.HasPrefix(g.Name, "$go.itab.") {
				continue
			}
			if !liveGl[g.Name] {
				continue
			}
			key := concreteKeyFromItab(g.Name)
			if !concreteInstantiated(inst, key) {
				continue
			}
			walkGlobalInit(g.Init, func(in *Instr) {
				if in.Op == OpRefFunc {
					mark(in.Func)
				}
			})
		}
		// Drain newly marked methods, including globals and further itab loads.
		for len(q) > 0 || len(gq) > 0 {
			for len(q) > 0 {
				name := q[0]
				q = q[1:]
				f := byName[name]
				if f == nil || f.Body == nil {
					continue
				}
				walkRegionVals(f.Body, func(e Expr) {
					in, ok := e.(*Instr)
					if !ok {
						return
					}
					switch in.Op {
					case OpCall, OpCallRef, OpRefFunc:
						mark(in.Func)
					case OpGlobalGet, OpGlobalSet:
						markGl(in.Global)
					case OpIfaceCall:
						markInstantiatedIfaceMethods(m, inst, in, mark)
					}
				})
			}
			for len(gq) > 0 {
				name := gq[0]
				gq = gq[1:]
				g := byGlobal[name]
				if g == nil {
					continue
				}
				walkGlobalInit(g.Init, func(in *Instr) {
					switch in.Op {
					case OpCall, OpCallRef, OpRefFunc:
						mark(in.Func)
					case OpGlobalGet:
						markGl(in.Global)
					}
				})
			}
		}
	}
	return live, liveGl
}

func markInstantiatedIfaceMethods(m *Module, inst map[string]bool, in *Instr, mark func(string)) {
	if m == nil || in == nil {
		return
	}
	for _, g := range m.Globals {
		if g == nil || !strings.HasPrefix(g.Name, "$go.itab.") {
			continue
		}
		key := concreteKeyFromItab(g.Name)
		if !concreteInstantiated(inst, key) {
			continue
		}
		walkGlobalInit(g.Init, func(in *Instr) {
			if in.Op == OpRefFunc {
				mark(in.Func)
			}
		})
	}
}

func walkGlobalInit(e Expr, fn func(*Instr)) {
	if e == nil {
		return
	}
	if in, ok := e.(*Instr); ok {
		fn(in)
	}
	walkExprVals(e, func(x Expr) {
		if in, ok := x.(*Instr); ok {
			fn(in)
		}
	})
}

func seedLiveGlobalTypes(m *Module, liveGl map[string]bool, scanAll bool, inst map[string]bool, testPkgs map[string]bool) {
	if m == nil {
		return
	}
	for _, g := range m.Globals {
		if g == nil {
			continue
		}
		if !scanAll && liveGl != nil && !liveGl[g.Name] {
			continue
		}
		keyOf := typeKeyFromIRType
		if typeInPackages(typeKeyFromIRType(g.Typ), testPkgs) {
			keyOf = typeKeyFromIRTypeBytes
		}
		seedTypeKey(inst, keyOf(g.Typ))
		byteIR := typeInPackages(typeKeyFromIRTypeBytes(g.Typ), testPkgs) || len(testPkgs) > 0 && typeInPackages(keyOf(g.Typ), testPkgs)
		collectInstantiatedFromExpr(g.Init, inst, g.Name, byteIR, keyOf)
	}
}

func seedTypeForEscapesFromGlobals(m *Module, liveGl map[string]bool, scanAll bool, inst map[string]bool, globals typeForKeySet) {
	if m == nil {
		return
	}
	escaped := map[string]bool{}
	for _, g := range m.Globals {
		if g == nil || g.Init == nil {
			continue
		}
		if !scanAll && liveGl != nil && !liveGl[g.Name] {
			continue
		}
		collectTypeForEscapesExpr(g.Init, globals, escaped)
	}
	markEscapedTypeForKeys(inst, escaped)
}

func collectInstantiatedFromExpr(e Expr, out map[string]bool, owner string, byteIR bool, keyOf func(Type) string) {
	if e == nil {
		return
	}
	visit := func(x Expr) {
		in, ok := x.(*Instr)
		if !ok {
			return
		}
		switch in.Op {
		case OpIfaceMake:
			if in.Global != "" && strings.Contains(in.Global, ".@.") {
				if key := concreteKeyFromItab(in.Global); key != "" && !ifaceMakeIsTypedNil(in) {
					seedIfaceConcrete(out, key, owner, byteIR)
				}
			}
		case OpStructNew, OpStructNewDefault:
			ref, ok := in.Type.(*Ref)
			if !ok || ref.Named == "" {
				return
			}
			if key := keyOf(ref); key != "" && key != "any" {
				seedConstructedKey(out, key, owner, byteIR)
				return
			}
			if ref.Named != "$go.iface" || len(in.Args) < 2 || isRefNull(in.Args[1]) {
				return
			}
			if key := itabGlobalKey(in.Args[0]); key != "" {
				seedIfaceConcrete(out, key, owner, byteIR)
			}
		case OpArrayNew, OpArrayNewDefault, OpArrayNewFixed, OpArrayNewData:
			if key := keyOf(in.Type); key != "" {
				seedConstructedKey(out, key, owner, byteIR)
			}
		}
	}
	visit(e)
	walkExprVals(e, visit)
}

func isReflectTypeInspectCall(name string) bool {
	if isReflectTypeCompareCall(name) {
		return true
	}
	switch name {
	case "reflect.Type.Kind", "reflect.Type.String", "reflect.Type.Name",
		"reflect.Type.PkgPath", "reflect.Type.Size", "reflect.Type.Align",
		"reflect.Type.FieldAlign", "reflect.Type.NumMethod", "reflect.Type.NumField",
		"reflect.Type.NumIn", "reflect.Type.NumOut", "reflect.Type.Len",
		"reflect.Type.ChanDir", "reflect.Type.Bits", "reflect.Type.Comparable",
		"reflect.Type.Elem", "reflect.Type.Key", "reflect.Type.Field",
		"reflect.Type.In", "reflect.Type.Out", "reflect.Type.Method":
		return true
	}
	if strings.Contains(name, "reflect") {
		for _, m := range reflectTypeInspectMethods {
			if strings.HasSuffix(name, "."+m) {
				return true
			}
		}
	}
	return false
}

func typeForKeyFromExpr(e Expr, fromTypeFor map[string]string) string {
	if key := typeForCallKey(e); key != "" {
		return key
	}
	switch e := e.(type) {
	case *Name:
		if e.Raw != "" {
			if k := fromTypeFor[e.Raw]; k != "" {
				return k
			}
		}
		if e.Var != nil {
			if k := fromTypeFor[e.Var.Name]; k != "" {
				return k
			}
		}
		if e.Temp != nil {
			if k := fromTypeFor[e.Temp.Name]; k != "" {
				return k
			}
		}
	case *Instr:
		if e.Op == OpRefCast && len(e.Args) == 1 {
			return typeForKeyFromExpr(e.Args[0], fromTypeFor)
		}
	}
	return ""
}

func instantiateTypeForKey(inst map[string]bool, key, callee string) {
	if key == "" {
		return
	}
	inst[key] = true
	inst["*"+strings.TrimPrefix(key, "*")] = true
	if strings.Contains(callee, "SliceOf") {
		inst["[]"+strings.TrimPrefix(key, "*")] = true
	}
	if strings.Contains(callee, "ArrayOf") {
		// Array length unknown; element type is enough for HasUint8 via desc
		// once a concrete array is made. Keep the element Instantiated.
		inst[strings.TrimPrefix(key, "*")] = true
	}
	if isUint8ElemKey(strings.TrimPrefix(key, "*")) && (strings.Contains(callee, "SliceOf") || strings.Contains(callee, "ArrayOf") || strings.Contains(callee, "MakeSlice")) {
		inst["[]uint8"] = true
	}
}

func isReflectTypeCompareCall(name string) bool {
	switch name {
	case "reflect.Type.AssignableTo", "reflect.Type.ConvertibleTo",
		"reflect.Type.Implements", "reflect.Type.Comparable":
		return true
	}
	return strings.HasSuffix(name, ".Equal") && strings.Contains(name, "reflect")
}

// sliceOfMayMintUint8 is true when a live SliceOf/ArrayOf call can receive a
// uint8-kind element type or a reflect.Type whose identity is unknown.
func sliceOfMayMintUint8(m *Module, liveFn map[string]bool, scanAll bool, s *InstantiatedSet) bool {
	if m == nil {
		return false
	}
	if s != nil && (s.HasUint8Elem || hasByteSliceKey(s.Instantiated) || tokenKeysInclude(s, "uint8", "byte")) {
		// Tokens alone do not mint; only a flowing TypeFor does. Keep going.
	}
	for _, f := range m.Funcs {
		if f == nil || f.Body == nil {
			continue
		}
		if !scanAll && liveFn != nil && !liveFn[f.Name] {
			continue
		}
		// The SliceOf helper itself takes an unknown reflect.Type parameter;
		// only call sites can prove the element type.
		if f.Name == "reflect.SliceOf" || f.Name == "reflect.ArrayOf" ||
			f.Name == "runtime.ReflectSliceOf" || f.Name == "runtime.ReflectArrayOf" {
			continue
		}
		if sliceOfCallMayMintUint8(m, f.Name, f.Body, s) {
			return true
		}
	}
	return false
}

func sliceOfCallMayMintUint8(m *Module, funcName string, r Region, s *InstantiatedSet) bool {
	fromType := map[string]string{}
	walkRegionStmts(r, func(st Stmt) {
		as, ok := st.(*Assign)
		if !ok || as.Rhs == nil {
			return
		}
		key := typeKeyFromTypeExpr(as.Rhs, fromType, s)
		if key == "" {
			return
		}
		for _, d := range as.Lhs {
			if n := destKey(d); n != "" {
				fromType[n] = key
			}
		}
	})
	found := false
	walkRegionVals(r, func(e Expr) {
		if found {
			return
		}
		in, ok := e.(*Instr)
		if !ok || in.Op != OpCall {
			return
		}
		if in.Func != "reflect.SliceOf" && in.Func != "reflect.ArrayOf" &&
			in.Func != "runtime.ReflectSliceOf" && in.Func != "runtime.ReflectArrayOf" {
			return
		}
		if len(in.Args) == 0 {
			found = true
			return
		}
		// ArrayOf(n, elem) / SliceOf(elem)
		arg := in.Args[len(in.Args)-1]
		key := typeKeyFromTypeExpr(arg, fromType, s)
		if key == "" {
			// Stdlib internals (json map marshal SliceOf(t.Key())) operate on
			// Instantiated value types. An unknown Type there does not mint
			// []byte unless a uint8-elem value is already Instantiated.
			// User-level SliceOf of an unknown Type can receive TypeFor[byte]().
			if !isStdlibBufferSeedFunc(funcName) {
				found = true
			}
			return
		}
		if isUint8ElemKey(strings.TrimPrefix(key, "*")) || isUint8Underlying(m, strings.TrimPrefix(key, "*")) {
			found = true
		}
	})
	return found
}

func typeKeyFromTypeExpr(e Expr, fromType map[string]string, s *InstantiatedSet) string {
	if key := typeForCallKey(e); key != "" {
		return key
	}
	switch e := e.(type) {
	case *Name:
		if e.Raw != "" {
			if k := fromType[e.Raw]; k != "" {
				return k
			}
		}
		if e.Var != nil {
			if k := fromType[e.Var.Name]; k != "" {
				return k
			}
		}
		if e.Temp != nil {
			if k := fromType[e.Temp.Name]; k != "" {
				return k
			}
		}
	case *Instr:
		if e.Op == OpGlobalGet && strings.HasPrefix(e.Global, "$go.type.") {
			return strings.TrimPrefix(e.Global, "$go.type.")
		}
		if e.Op == OpGlobalGet && s != nil {
			if k := s.TokenGlobals[e.Global]; k != "" {
				return k
			}
		}
		if e.Op == OpRefCast && len(e.Args) == 1 {
			return typeKeyFromTypeExpr(e.Args[0], fromType, s)
		}
	}
	return ""
}

func sliceOfOrArrayOfReachable(m *Module, liveFn map[string]bool, scanAll bool) bool {
	for _, name := range []string{
		"reflect.SliceOf", "reflect.ArrayOf",
		"runtime.ReflectSliceOf", "runtime.ReflectArrayOf",
	} {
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

// namesFromIfaceData returns local/temp names assigned from
// struct.get $go.iface data … in region r (transitively through ref.cast).
func namesFromIfaceData(r Region) map[string]bool {
	out := map[string]bool{}
	if r == nil {
		return out
	}
	// Fixed point: name ← iface.data, or name ← cast(name′), or name ← name′.
	changed := true
	for changed {
		changed = false
		walkRegionStmts(r, func(s Stmt) {
			as, ok := s.(*Assign)
			if !ok || as.Rhs == nil || len(as.Lhs) == 0 {
				return
			}
			if !exprFromIfaceData(as.Rhs, out) {
				return
			}
			for _, d := range as.Lhs {
				n := d.Name
				if d.Var != nil && d.Var.Name != "" {
					n = d.Var.Name
				}
				if d.Temp != nil && d.Temp.Name != "" {
					n = d.Temp.Name
				}
				if n != "" && !out[n] {
					out[n] = true
					changed = true
				}
			}
		})
	}
	return out
}

func exprFromIfaceData(e Expr, known map[string]bool) bool {
	switch e := e.(type) {
	case *Name:
		return known[e.Raw] || (e.Var != nil && known[e.Var.Name]) || (e.Temp != nil && known[e.Temp.Name])
	case *Instr:
		switch e.Op {
		case OpStructGet, OpStructGetS, OpStructGetU:
			// struct.get $go.iface data <iface>
			if e.Field != "data" {
				return false
			}
			if ref, ok := e.Type.(*Ref); ok && ref.Named == "$go.iface" {
				return true
			}
			return len(e.Args) == 1 && isIfaceTyped(e.Args[0])
		case OpRefCast:
			if len(e.Args) == 1 {
				return exprFromIfaceData(e.Args[0], known)
			}
		}
	}
	return false
}

func isIfaceTyped(e Expr) bool {
	switch e := e.(type) {
	case *Name:
		if e.Var != nil {
			if r, ok := e.Var.Typ.(*Ref); ok && r.Named == "$go.iface" {
				return true
			}
		}
		if e.Temp != nil {
			if r, ok := e.Temp.Typ.(*Ref); ok && r.Named == "$go.iface" {
				return true
			}
		}
	case *Instr:
		if r, ok := e.Type.(*Ref); ok && r.Named == "$go.iface" {
			return true
		}
	}
	return false
}

func nameFromIfaceDataExpr(data Expr, fromIfaceData map[string]bool) bool {
	return exprFromIfaceData(data, fromIfaceData)
}

func ifaceMakeIsTypedNil(in *Instr) bool {
	for _, a := range in.Args {
		if isRefNull(a) {
			return true
		}
	}
	return false
}

func isRefNull(e Expr) bool {
	in, ok := e.(*Instr)
	return ok && in.Op == OpRefNull
}

func concreteKeyFromItab(global string) string {
	rest := strings.TrimPrefix(global, "$go.itab.")
	if i := strings.Index(rest, ".@."); i >= 0 {
		return rest[i+3:]
	}
	if i := strings.Index(rest, "@"); i >= 0 {
		return rest[i+1:]
	}
	return ""
}

func itabGlobalKey(e Expr) string {
	switch e := e.(type) {
	case *Instr:
		if e.Op == OpGlobalGet {
			return concreteKeyFromItab(e.Global)
		}
		if e.Op == OpRefCast && len(e.Args) == 1 {
			return itabGlobalKey(e.Args[0])
		}
	case *Name:
		return ""
	}
	return ""
}

func closeInstantiated(m *Module, inst map[string]bool, testPkgs map[string]bool) {
	queue := make([]string, 0, len(inst))
	for k := range inst {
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
		for _, c := range typeKeyConstituents(k) {
			if c == "" || inst[c] {
				continue
			}
			inst[c] = true
			queue = append(queue, c)
		}
		sk := strings.TrimPrefix(k, "*")
		// Prefer $go.fieldType.* Go keys: IR struct fields use $go.slice.i8 for
		// both []byte and internal string buffers, so IR types alone are not
		// a sound HasUint8 signal.
		if keys := fieldTypeGoKeys(m, sk); len(keys) > 0 {
			for _, fk := range keys {
				if fk == "" || inst[fk] {
					continue
				}
				// strings.Builder.buf / fmt.buffer / json wire buffers are
				// []uint8, but must not pin makeBytesArshaler — only
				// user-visible Instantiated []byte / RawMessage / Value do.
				if isBufferishUint8Type(fk) && skipStdlibBufferClose(sk, testPkgs) {
					continue
				}
				inst[fk] = true
				queue = append(queue, fk)
			}
			continue
		}
		if td := m.LookupType("$go.struct." + sk); td != nil && td.Kind == TypeStruct {
			for _, f := range td.Fields {
				fk := typeKeyFromIRType(f.Type)
				if fk == "" || inst[fk] {
					continue
				}
				if isBufferishUint8Type(fk) && skipStdlibBufferClose(sk, testPkgs) {
					continue
				}
				inst[fk] = true
				queue = append(queue, fk)
			}
		}
	}
}

// isBufferishUint8Type is a slice/array of uint8 or a named []byte alias
// (jsontext.Value). Closing these from stdlib parents must not set HasUint8.
func isBufferishUint8Type(key string) bool {
	if key == "[]uint8" || key == "[]byte" || key == "*[]uint8" || key == "*[]byte" {
		return true
	}
	if isUint8ElemContainer(key) {
		return true
	}
	switch strings.TrimPrefix(key, "*") {
	case "encoding.json.jsontext.Value", "encoding.json.RawMessage",
		"jsontext.Value", "json.RawMessage":
		return true
	}
	// Nested buffers such as [256][]uint8 (strings.Replacer tables).
	for _, c := range typeKeyConstituents(key) {
		if c == "[]uint8" || c == "[]byte" || isUint8ElemContainer(c) {
			return true
		}
	}
	return false
}

// isStdlibInternalType is true for stdlib/runtime types whose []byte fields
// are implementation buffers, not values the app marshals through encoding/json.
func isStdlibInternalType(key string) bool {
	base := strings.TrimPrefix(key, "*")
	if i := strings.Index(base, "."); i > 0 {
		pkg := base[:i]
		switch pkg {
		case "strings", "bytes", "fmt", "unicode", "strconv", "bufio",
			"reflect", "runtime", "sync", "os", "io", "path", "time",
			"syscall", "internal", "unique", "weak", "maps", "slices",
			"cmp", "iter", "log", "errors", "sort", "utf8", "utf16",
			"net", "mime", "hash", "crypto",
			"json": // encoding/json/v2 IR package path
			return true
		}
		// encoding.json.* / encoding.base64.* / …
		if pkg == "encoding" || strings.HasPrefix(base, "encoding.") {
			return true
		}
		if strings.HasPrefix(base, "internal.") {
			return true
		}
	}
	// Untyped fmt internals sometimes appear as fmt.buffer without further dots
	// already handled by pkg=="fmt".
	return false
}

// fieldTypeGoKeys returns Go type keys for fields of named struct key by
// reading $go.fieldType.<enc> arms (global.get $go.type.KEY).
func fieldTypeGoKeys(m *Module, structKey string) []string {
	if m == nil || structKey == "" {
		return nil
	}
	enc := sanitizeTypeKey(strings.TrimPrefix(structKey, "*"))
	f := m.LookupFunc("$go.fieldType." + enc)
	if f == nil || f.Body == nil {
		return nil
	}
	var keys []string
	seen := map[string]bool{}
	walkRegionVals(f.Body, func(e Expr) {
		in, ok := e.(*Instr)
		if !ok || in.Op != OpGlobalGet || !strings.HasPrefix(in.Global, "$go.type.") {
			return
		}
		key := strings.TrimPrefix(in.Global, "$go.type.")
		// Skip the fallback "return self" arm and empty keys.
		if key == "" || key == structKey || seen[key] {
			return
		}
		seen[key] = true
		keys = append(keys, key)
	})
	return keys
}

func skipStdlibBufferClose(sk string, testPkgs map[string]bool) bool {
	if typeInPackages(sk, testPkgs) {
		return false
	}
	return isStdlibInternalType(sk)
}

func typeKeyFromIRType(t Type) string {
	return typeKeyFromIRTypeOpt(t, false)
}

// typeKeyFromIRTypeBytes maps packed byte slice/array IR types to []uint8.
// Used only when seeding stdlib package tests, which marshal []byte / [N]byte
// values whose IR type aliases internal string buffers in app programs.
func typeKeyFromIRTypeBytes(t Type) string {
	return typeKeyFromIRTypeOpt(t, true)
}

func typeKeyFromIRTypeOpt(t Type, byteIR bool) string {
	switch t := t.(type) {
	case *Ref:
		if t.Named == "" {
			return ""
		}
		n := t.Named
		// Do NOT map $go.slice.i8 → []byte in app programs: that IR type is
		// shared by real []byte values and internal string/UTF-8 buffers
		// (strings.*, utf8.*). HasUint8Elem comes from Go keys via fieldType
		// / type descriptors. Stdlib tests set byteIR so []byte locals seed.
		if n == "$go.slice.i8" || n == "$go.slice.uint8" || n == "$go.bytes" || n == "$go.array.i8" {
			if byteIR {
				return "[]uint8"
			}
			return ""
		}
		for _, p := range []string{"$go.struct.", "$go.slice.", "$go.array.", "$go.map.", "$go.box.", "$go.ptr."} {
			if strings.HasPrefix(n, p) {
				return strings.TrimPrefix(n, p)
			}
		}
		if n == "$go.string" {
			return "string"
		}
		if n == "$go.iface" {
			return "any"
		}
	}
	return ""
}

func collectTypeTokenGlobals(r Region, out map[string]string) {
	// Map temp/local names → TypeFor$KEY result keys within this init body.
	fromTypeFor := map[string]string{}
	walkRegionStmts(r, func(s Stmt) {
		as, ok := s.(*Assign)
		if !ok || as.Rhs == nil {
			return
		}
		key := typeForCallKey(as.Rhs)
		if key == "" {
			return
		}
		for _, d := range as.Lhs {
			if d.Name != "" {
				fromTypeFor[d.Name] = key
			}
			if d.Var != nil && d.Var.Name != "" {
				fromTypeFor[d.Var.Name] = key
			}
			if d.Temp != nil && d.Temp.Name != "" {
				fromTypeFor[d.Temp.Name] = key
			}
		}
	})
	walkRegionVals(r, func(e Expr) {
		in, ok := e.(*Instr)
		if !ok || in.Op != OpGlobalSet || in.Global == "" || len(in.Args) < 1 {
			return
		}
		if key := typeForCallKey(in.Args[0]); key != "" {
			out[in.Global] = key
			return
		}
		if nm, ok := in.Args[0].(*Name); ok {
			if key := fromTypeFor[nm.Raw]; key != "" {
				out[in.Global] = key
			}
		}
	})
}

func typeForCallKey(e Expr) string {
	in, ok := e.(*Instr)
	if !ok || in.Op != OpCall {
		return ""
	}
	if strings.HasPrefix(in.Func, "reflect.TypeFor$") {
		return normalizeTypeForKey(strings.TrimPrefix(in.Func, "reflect.TypeFor$"))
	}
	return ""
}

func hasUint8ElemType(inst map[string]bool) bool {
	for k := range inst {
		if isInternalNamedByteSlice(k) {
			continue
		}
		if isUint8ElemContainer(k) {
			return true
		}
	}
	return false
}

// isInternalNamedByteSlice is a stdlib named []byte that exists as an
// Instantiated value (fmt.buffer) but must not pin makeBytesArshaler —
// encoding/json never looks up arshalers for these types.
func isInternalNamedByteSlice(key string) bool {
	base := strings.TrimPrefix(key, "*")
	switch base {
	case "fmt.buffer", "strings.byteReplacer", "strings.byteStringReplacer",
		"strings.appendSliceWriter":
		return true
	case "encoding.json.jsontext.Value", "encoding.json.RawMessage",
		"jsontext.Value", "json.RawMessage":
		return false
	}
	return isStdlibInternalType(base)
}

func isUint8ElemContainer(key string) bool {
	key = strings.TrimSpace(key)
	switch {
	case strings.HasPrefix(key, "[]"):
		return isUint8ElemKey(key[2:])
	case strings.HasPrefix(key, "["):
		rest := key[1:]
		if i := indexByteDepth0(rest, ']'); i >= 0 && i+1 < len(rest) {
			return isUint8ElemKey(rest[i+1:])
		}
	}
	return false
}

func isUint8ElemKey(elem string) bool {
	elem = strings.TrimSpace(elem)
	switch elem {
	case "uint8", "byte":
		return true
	}
	return false
}

// hasUint8ElemFromTypeDescs consults $go.type.* globals for Instantiated
// named slice/array types whose element is uint8 (jsontext.Value, RawMessage,
// type MyByte byte; []MyByte). Kind 23 = Slice, 17 = Array in reflect.
func hasUint8ElemFromTypeDescs(m *Module, inst map[string]bool) bool {
	for k := range inst {
		if isInternalNamedByteSlice(k) {
			continue
		}
		if typeDescIsUint8ElemSliceOrArray(m, k) {
			return true
		}
		if strings.HasPrefix(k, "*") && typeDescIsUint8ElemSliceOrArray(m, k[1:]) {
			return true
		}
	}
	return false
}

const (
	reflectKindUint8     = 8
	reflectKindArray     = 17
	reflectKindChan      = 18
	reflectKindInterface = 20 // also in instantiate_fold.go; keep in sync
	reflectKindMap       = 21
	reflectKindPointer   = 22
	reflectKindSlice     = 23
	reflectKindStruct    = 25
)

func typeDescIsUint8ElemSliceOrArray(m *Module, key string) bool {
	if m == nil || key == "" {
		return false
	}
	g := m.LookupGlobal("$go.type." + key)
	if g == nil || g.Init == nil {
		return false
	}
	// struct.new $go.type id, kind, name, extra
	in, ok := g.Init.(*Instr)
	if !ok || in.Op != OpStructNew || len(in.Args) < 4 {
		return false
	}
	kindC, ok := in.Args[1].(*Const)
	if !ok {
		return false
	}
	kind := kindC.I64
	// Named defined types with underlying []byte (jsontext.Value) are Slice/Array.
	// Container keys like []main.MyByte / [16]uint8 likewise.
	if kind != reflectKindArray && kind != reflectKindSlice {
		return false
	}
	extra := in.Args[3]
	ex, ok := extra.(*Instr)
	if !ok || ex.Op != OpStructNew || len(ex.Args) < 1 {
		return false
	}
	// extra.slice/array first field is elem type global.get $go.type.ELEM
	elemGet, ok := ex.Args[0].(*Instr)
	if !ok || elemGet.Op != OpGlobalGet {
		return false
	}
	elemKey := strings.TrimPrefix(elemGet.Global, "$go.type.")
	return isUint8Underlying(m, elemKey)
}

// isUint8Underlying is true for uint8/byte and named types whose reflect
// kind is Uint8 (e.g. type MyByte byte).
func isUint8Underlying(m *Module, key string) bool {
	if isUint8ElemKey(key) {
		return true
	}
	if m == nil || key == "" {
		return false
	}
	g := m.LookupGlobal("$go.type." + key)
	if g == nil || g.Init == nil {
		return false
	}
	in, ok := g.Init.(*Instr)
	if !ok || in.Op != OpStructNew || len(in.Args) < 2 {
		return false
	}
	kindC, ok := in.Args[1].(*Const)
	if !ok {
		return false
	}
	return kindC.I64 == reflectKindUint8
}

func dynReflectReachable(m *Module, liveFn map[string]bool, scanAll bool) bool {
	for _, name := range []string{
		"reflect.SliceOf", "reflect.ArrayOf", "reflect.MapOf", "reflect.ChanOf",
		"reflect.StructOf", "reflect.FuncOf", "runtime.ReflectSliceOf",
		"runtime.ReflectArrayOf", "runtime.ReflectMapOf",
	} {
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

func callsReflectAlloc(r Region) bool {
	found := false
	walkRegionVals(r, func(e Expr) {
		if found {
			return
		}
		in, ok := e.(*Instr)
		if !ok || in.Op != OpCall {
			return
		}
		switch in.Func {
		case "runtime.ReflectNew", "runtime.ReflectMakeSlice", "runtime.ReflectMakeMap",
			"runtime.ReflectMakeChan", "reflect.New", "reflect.Zero",
			"reflect.MakeSlice", "reflect.MakeMap", "reflect.MakeChan":
			found = true
		}
	})
	return found
}

// FoldNonInstantiatedReflect folds sound-false type equality and Kind checks
// so dead encoding/json time / bytes / map / array / interface arshaler paths
// can DCE. Round 11 gates on ReflectReachable rather than Instantiated.
func FoldNonInstantiatedReflect(m *Module, s *InstantiatedSet) bool {
	if m == nil || s == nil {
		return false
	}
	changed := false
	if foldMakeTimeArshaler(m, s) {
		changed = true
	}
	if foldMakeDefaultBytesKind(m, s) {
		changed = true
	}
	if foldDeadArshalerKinds(m, s) {
		changed = true
	}
	// Scrub json bytes-arshaler hook inits whenever Instantiated Uint8 elems
	// are absent (Round 9 buffer-aware Instantiated; see foldMakeDefaultBytesKind).
	if !s.HasUint8Elem && !hasByteSliceKey(s.Instantiated) {
		if scrubUnreadBytesArshalerGlobals(m) {
			changed = true
		}
	}
	if foldDeadTokenIfaceEq(m, s) {
		changed = true
	}
	return changed
}

func isKindEqUint8(cond Expr) bool {
	in, ok := cond.(*Instr)
	if !ok || in.Op != OpI32Eq || len(in.Args) != 2 {
		return false
	}
	// i32.eq %kind, 8  OR  i32.eq 8, %kind
	c0, ok0 := in.Args[0].(*Const)
	c1, ok1 := in.Args[1].(*Const)
	if ok1 && c1.Op == OpI32Const && c1.I64 == 8 && !ok0 {
		return true
	}
	if ok0 && c0.Op == OpI32Const && c0.I64 == 8 && !ok1 {
		return true
	}
	return false
}

// walkRegionVals walks every Expr in a region (statements + nested).
func walkRegionVals(r Region, fn func(Expr)) {
	if r == nil {
		return
	}
	switch r := r.(type) {
	case *Seq:
		for _, s := range r.Stmts {
			walkStmtVals(s, fn)
		}
	case *Block:
		walkRegionVals(r.Body, fn)
	case *Loop:
		walkRegionVals(r.Body, fn)
	case *If:
		fn(r.Cond)
		walkExprVals(r.Cond, fn)
		walkRegionVals(r.Then, fn)
		walkRegionVals(r.Else, fn)
	case *Switch:
		fn(r.Tag)
		walkExprVals(r.Tag, fn)
		for _, c := range r.Cases {
			walkRegionVals(c.Body, fn)
		}
		walkRegionVals(r.Default, fn)
	case *Try:
		walkRegionVals(r.Body, fn)
		walkRegionVals(r.Handler, fn)
	case *Dispatch:
		for _, a := range r.Arms {
			walkRegionVals(a, fn)
		}
	}
}

func walkStmtVals(s Stmt, fn func(Expr)) {
	switch s := s.(type) {
	case *ExprStmt:
		fn(s.X)
		walkExprVals(s.X, fn)
	case *Assign:
		fn(s.Rhs)
		walkExprVals(s.Rhs, fn)
	case *Return:
		for _, e := range s.Results {
			fn(e)
			walkExprVals(e, fn)
		}
	case *Br:
		fn(s.Cond)
		walkExprVals(s.Cond, fn)
		for _, e := range s.Args {
			fn(e)
			walkExprVals(e, fn)
		}
	case Region:
		walkRegionVals(s, fn)
	}
}

func walkExprVals(e Expr, fn func(Expr)) {
	in, ok := e.(*Instr)
	if !ok {
		return
	}
	for _, a := range in.Args {
		fn(a)
		walkExprVals(a, fn)
	}
}

func walkRegionStmts(r Region, fn func(Stmt)) {
	if r == nil {
		return
	}
	switch r := r.(type) {
	case *Seq:
		for _, s := range r.Stmts {
			fn(s)
			if reg, ok := s.(Region); ok {
				walkRegionStmts(reg, fn)
			}
		}
	case *Block:
		walkRegionStmts(r.Body, fn)
	case *Loop:
		walkRegionStmts(r.Body, fn)
	case *If:
		walkRegionStmts(r.Then, fn)
		walkRegionStmts(r.Else, fn)
	case *Switch:
		for _, c := range r.Cases {
			walkRegionStmts(c.Body, fn)
		}
		walkRegionStmts(r.Default, fn)
	case *Try:
		walkRegionStmts(r.Body, fn)
		walkRegionStmts(r.Handler, fn)
	case *Dispatch:
		for _, a := range r.Arms {
			walkRegionStmts(a, fn)
		}
	}
}
