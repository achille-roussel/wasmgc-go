package ir

import "strings"

// PruneNonInstantiatedTypes is Round 9's closed-world instantiated-type pass.
// It folds reflect.Type token equality and Elem().Kind()==Uint8 checks that
// are unreachable given the concrete values the program can actually construct,
// then DCE's the resulting dead encoding/json time and base64/base32/hex paths.
//
// Fixed-point with reachability: folding can kill calls, which drops more
// Instantiated seeds on the next round.
func PruneNonInstantiatedTypes(m *Module) {
	if m == nil {
		return
	}
	for round := 0; round < 8; round++ {
		s := AnalyzeInstantiatedTypes(m)
		changed := FoldNonInstantiatedReflect(m, s)
		// TypeAssert arm pruning is deferred: Instantiated seeding still misses
		// some concretes that errors.As / iface conversion need (PathError via
		// wrap, poser types, …). makeTime/makeBytes folds already drop ~time
		// and encoding/base64|base32|hex without assert pruning.
		if blankDeadPackageInits(m, s) {
			changed = true
		}
		if scrubDeadTypeForInits(m, s) {
			changed = true
		}
		// ReflectTypeAt/MakeSlice/New arm pruning is deferred: Instantiated
		// seeding must not read those tables (circular), and blanking arms for
		// non-Instantiated keys needs a fuller value-construction analysis.
		// makeTime/makeBytes folds + TypeAssert/TypeFor scrub already drop
		// ~time and encoding/base64|base32|hex from json_roundtrip.
		// Drop makeBytesArshaler / time arshaler callees before scrubbing
		// inits — otherwise their global.gets keep appendEncodeBase64 live.
		PruneUnreachable(m)
		PruneDeadInits(m)
		PruneUnreachable(m)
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
	// TokenGlobals are package globals that hold TypeFor tokens (e.g.
	// encoding.json.v2.timeTimeType). Equality against these can fold to false
	// when the token's concrete type is not Instantiated.
	TokenGlobals map[string]string // global name → concrete TypeKey
	// HasUint8Elem is true when some Instantiated slice/array has element
	// underlying kind Uint8 (including []byte, [N]byte, named byte, json.RawMessage).
	HasUint8Elem bool
	// DynReflect is true when SliceOf/ArrayOf/MapOf/StructOf/etc. are
	// call-reachable.
	DynReflect bool
	// TokenUsedForAlloc is true when ReflectNew/MakeSlice/etc. are reachable
	// while TypeFor tokens exist — those tokens may be allocated as values.
	TokenUsedForAlloc bool
}

// AnalyzeInstantiatedTypes computes Instantiated from export-reachable IR.
func AnalyzeInstantiatedTypes(m *Module) *InstantiatedSet {
	s := &InstantiatedSet{
		Instantiated: map[string]bool{},
		TokenGlobals: map[string]string{},
	}
	if m == nil {
		return s
	}
	liveFn, _ := reachableFromExports(m)
	scanAll := len(liveFn) == 0
	// Seed from export reachability that does not descend into package inits
	// (os.init→NewFile must not Instantiated File→Time). Also skip Reflect*
	// type tables and makeTimeArshaler bodies (circular with the folds).
	seedFn := reachableExcludingPackageInits(m)
	if len(seedFn) == 0 {
		seedFn = liveFn
	}

	for _, f := range m.Funcs {
		if f == nil || f.Body == nil {
			continue
		}
		if !scanAll && !seedFn[f.Name] {
			continue
		}
		if strings.HasPrefix(f.Name, "reflect.TypeFor$") || isPackageInit(f.Name) {
			continue
		}
		if isReflectTypeTableFunc(f.Name) || isTimeArshalerSeedFunc(f.Name) {
			continue
		}
		// time.* / encoding.base64|base32|hex bodies are what the folds kill;
		// seeding Instantiated from them is circular. User code that calls
		// time.Date still Instantiated Time via main's locals/results.
		if isFoldableStdlibSeedFunc(f.Name) {
			continue
		}
		collectInstantiatedFromFunc(f, s.Instantiated)
	}

	// Close over struct fields / slice elems / pointer elems / map key·value.
	closeInstantiated(m, s.Instantiated)

	// Token globals: assigned from TypeFor$T in package inits.
	for _, f := range m.Funcs {
		if f == nil || f.Body == nil || !isPackageInit(f.Name) {
			continue
		}
		if !scanAll && !liveFn[f.Name] {
			continue
		}
		collectTypeTokenGlobals(f.Body, s.TokenGlobals)
	}

	s.HasUint8Elem = hasUint8ElemType(s.Instantiated) ||
		hasUint8ElemFromTypeDescs(m, s.Instantiated)
	s.DynReflect = dynReflectReachable(m, liveFn, scanAll)

	// Note whether ReflectNew/Make* are live. Token→alloc flow is not tracked
	// precisely yet; makeTimeArshaler identity fold keys off Instantiated
	// values only. Equality folding against tokens stays conservative when
	// TokenUsedForAlloc is set (see foldDeadTokenIfaceEq).
	for _, f := range m.Funcs {
		if f == nil || f.Body == nil {
			continue
		}
		if !scanAll && !liveFn[f.Name] {
			continue
		}
		if callsReflectAlloc(f.Body) {
			s.TokenUsedForAlloc = true
			break
		}
	}
	return s
}

// collectInstantiatedFromFunc seeds Instantiated from real value constructions
// in f. Iface→iface assert reboxing (struct.new $go.iface J.@.C, iface.data)
// must not seed C — TypeAssert arms enumerate every implementer including
// types that never exist as values (jsontext.Value, *time.Time, …).
func collectInstantiatedFromFunc(f *Func, out map[string]bool) {
	if f == nil || f.Body == nil {
		return
	}
	for _, v := range f.Params {
		if v != nil {
			seedTypeKey(out, typeKeyFromIRType(v.Typ))
		}
	}
	for _, t := range f.Results {
		seedTypeKey(out, typeKeyFromIRType(t))
	}
	for _, v := range f.Locals {
		if v != nil {
			seedTypeKey(out, typeKeyFromIRType(v.Typ))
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
					seedIfaceConcrete(out, key, f.Name)
				}
			}
		case OpStructNew, OpStructNewDefault:
			ref, ok := in.Type.(*Ref)
			if !ok || ref.Named == "" {
				return
			}
			if key := typeKeyFromIRType(ref); key != "" && key != "any" {
				out[key] = true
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
				seedIfaceConcrete(out, key, f.Name)
				return
			}
			// Lowering often does: t = global.get $go.itab.I.@.C; struct.new iface t, data
			if key := itabKeyFromName(in.Args[0], itabNames); key != "" {
				seedIfaceConcrete(out, key, f.Name)
			}
		case OpArrayNew, OpArrayNewDefault, OpArrayNewFixed, OpArrayNewData:
			if key := typeKeyFromIRType(in.Type); key != "" {
				out[key] = true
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
			if key == "" {
				return
			}
			for _, d := range as.Lhs {
				n := destKey(d)
				if n != "" && out[n] != key {
					out[n] = key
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
			if k := itabNames[e.Raw]; k != "" {
				return k
			}
		}
		if e.Var != nil {
			if k := itabNames[e.Var.Name]; k != "" {
				return k
			}
		}
		if e.Temp != nil {
			if k := itabNames[e.Temp.Name]; k != "" {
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
func seedIfaceConcrete(out map[string]bool, key, funcName string) {
	if key == "" {
		return
	}
	if isBufferishUint8Type(key) && isStdlibBufferSeedFunc(funcName) {
		return
	}
	out[key] = true
}

func isStdlibBufferSeedFunc(name string) bool {
	if isFoldableStdlibSeedFunc(name) {
		return true
	}
	for _, p := range []string{
		"fmt.", "(*fmt.",
		"strings.", "(*strings.",
		"unicode.", "strconv.", "bufio.",
		"log.", "(*log.",
		"reflect.", "(*reflect.",
		"runtime.", "(*runtime.",
	} {
		if strings.HasPrefix(name, p) {
			return true
		}
	}
	return false
}

func reachableExcludingPackageInits(m *Module) map[string]bool {
	live := map[string]bool{}
	if m == nil {
		return live
	}
	byName := make(map[string]*Func, len(m.Funcs))
	for _, f := range m.Funcs {
		if f != nil {
			byName[f.Name] = f
		}
	}
	var q []string
	mark := func(name string) {
		if name == "" || live[name] || isPackageInit(name) {
			return
		}
		if _, ok := byName[name]; !ok {
			return
		}
		live[name] = true
		q = append(q, name)
	}
	for _, f := range m.Funcs {
		if f != nil && f.Export != "" && !isPackageInit(f.Name) {
			mark(f.Name)
		}
	}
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
				if in.Func != "" && !isPackageInit(in.Func) {
					mark(in.Func)
				}
			}
		})
	}
	return live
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

func closeInstantiated(m *Module, inst map[string]bool) {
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
				if isBufferishUint8Type(fk) && isStdlibInternalType(sk) {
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
				if isBufferishUint8Type(fk) && isStdlibInternalType(sk) {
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
			"cmp", "iter", "log", "errors", "sort", "utf8", "utf16":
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
	enc := strings.ReplaceAll(structKey, ".", "_")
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

func typeKeyFromIRType(t Type) string {
	switch t := t.(type) {
	case *Ref:
		if t.Named == "" {
			return ""
		}
		n := t.Named
		// Do NOT map $go.slice.i8 → []byte: that IR type is shared by real
		// []byte values and internal string/UTF-8 buffers (strings.*, utf8.*).
		// HasUint8Elem comes from Go keys via fieldType / type descriptors.
		if n == "$go.slice.i8" || n == "$go.slice.uint8" || n == "$go.bytes" {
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
		return strings.TrimPrefix(in.Func, "reflect.TypeFor$")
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
	switch strings.TrimPrefix(key, "*") {
	case "fmt.buffer":
		return true
	}
	return false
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
	reflectKindUint8 = 8
	reflectKindArray = 17
	reflectKindSlice = 23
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

// FoldNonInstantiatedReflect folds sound-false type equality and Uint8 kind
// checks so dead encoding/json time / bytes arshaler paths can DCE.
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
	// Scrub json bytes-arshaler hook inits whenever Uint8 elems are absent,
	// including rounds where the Kind fold already applied (see foldMakeDefaultBytesKind).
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
