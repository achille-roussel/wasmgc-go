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
// any. Starts with any; adds I when a value of I is reboxed into any or passed
// to an any-sink. Does NOT mark every iface that merely appears in the same
// function as json.Marshal (that over-seeds Marshaler/TextMarshaler and pulls
// the entire json decoder graph into ReflectReachable).
func analyzeIfaceCanReachAny(m *Module, liveFn map[string]bool, scanAll bool) map[string]bool {
	can := map[string]bool{"any": true, "interface{}": true}
	if m == nil {
		return can
	}
	for round := 0; round < 8; round++ {
		before := len(can)
		for _, f := range m.Funcs {
			if f == nil || f.Body == nil {
				continue
			}
			if !scanAll && liveFn != nil && !liveFn[f.Name] {
				continue
			}
			if strings.HasPrefix(f.Name, "reflect.TypeFor$") || isReflectTypeTableFunc(f.Name) {
				continue
			}
			collectIfaceCanReachAnyPrecise(f.Body, can)
		}
		if len(can) == before {
			break
		}
	}
	return can
}

func collectIfaceCanReachAnyPrecise(r Region, can map[string]bool) {
	if r == nil {
		return
	}
	fromIfaceData := namesFromIfaceData(r)
	// local → iface key for itab holders
	localIface := map[string]string{}
	walkRegionStmts(r, func(s Stmt) {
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

	walkRegionVals(r, func(e Expr) {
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
			// Rebox into any from iface.data ⇒ source iface can reach any.
			if len(in.Args) == 0 {
				return
			}
			data := in.Args[len(in.Args)-1]
			if !exprFromIfaceData(data, fromIfaceData) {
				return
			}
			// Source iface: look at itab loaded into the iface being unwrapped.
			// We mark iface keys held in locals that contributed iface.data.
			for _, ifaceKey := range localIface {
				if ifaceKey != "" && !ifaceIsAny(ifaceKey) {
					can[ifaceKey] = true
				}
			}
		case OpCall:
			if !isAnySinkCall(in.Func) {
				return
			}
			for _, a := range in.Args {
				markIfaceArgCanReachAny(a, localIface, can)
			}
		}
	})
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

func markIfaceArgCanReachAny(e Expr, localIface map[string]string, can map[string]bool) {
	switch e := e.(type) {
	case *Name:
		for _, n := range []string{e.Raw, varName(e), tempName(e)} {
			if iface := localIface[n]; iface != "" {
				can[iface] = true
			}
		}
	case *Instr:
		if iface, ok := ifaceKeyFromItabExpr(e); ok {
			can[iface] = true
		}
		// ...any may pass a concrete iface value with its original itab:
		// global.get $go.itab.error.@.T as the itab field of a struct.new.
		if e.Op == OpGlobalGet {
			if iface := ifaceKeyFromItab(e.Global); iface != "" {
				can[iface] = true
			}
		}
		for _, a := range e.Args {
			markIfaceArgCanReachAny(a, localIface, can)
		}
	}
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
	if isReflectTypeTableFunc(name) || isTimeArshalerSeedFunc(name) {
		return true
	}
	if isReflectValueInterface(name) {
		return true
	}
	for _, p := range []string{
		"makeDefaultArshaler", "makeMapArshaler", "makeArrayArshaler",
		"makeInterfaceArshaler", "makeSliceArshaler", "makeStructArshaler",
		"makePointerArshaler", "makeBytesArshaler", "makeInvalidArshaler",
		"makeBoolArshaler", "makeStringArshaler", "makeIntArshaler",
		"makeUintArshaler", "makeFloatArshaler",
	} {
		if strings.Contains(name, p) {
			return true
		}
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
	walkRegionVals(f.Body, func(e Expr) {
		in, ok := e.(*Instr)
		if !ok || in.Op != OpIfaceMake || in.Global == "" || ifaceMakeIsTypedNil(in) {
			return
		}
		iface := ifaceKeyFromItab(in.Global)
		conc := concreteKeyFromItab(in.Global)
		if conc != "" && (conservative || ifaceIsAny(iface) || can[iface]) {
			rr[conc] = true
		}
	})
}

// isReflectValueInterface matches desc.isReflectValueInterface — Value.Interface
// boxes every basic kind and must not seed ReflectReachable.
func isReflectValueInterface(name string) bool {
	return name == "reflect.Value.Interface" ||
		strings.HasSuffix(name, ".Interface") && strings.Contains(name, "reflect.Value")
}

// TypeForInspectedKeys returns TypeFor[T] keys whose token flows into a
// read-only Type inspection (NumField, Field, Name, String, Kind, Elem, …).
// Pure equality comparison does not count.
func TypeForInspectedKeys(m *Module, liveFn map[string]bool, scanAll bool) map[string]bool {
	inspected := map[string]bool{}
	if m == nil {
		return inspected
	}
	globals := typeForGlobalHolders(m)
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
		collectTypeForInspected(f.Body, globals, inspected)
	}
	return inspected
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
func (s *InstantiatedSet) computeReflectReachable(m *Module, liveFn map[string]bool, scanAll bool, conservativeAllIface bool) {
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

	escaped := TypeForEscapedKeys(m, liveFn, scanAll)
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
	inspected := TypeForInspectedKeys(m, liveFn, scanAll)
	for key := range inspected {
		if key == "" {
			continue
		}
		// Inspect-only: metadata, not a reflected value for Kind folds.
		rr[key] = true
	}
	// TypeFor flowing into New / MakeSlice / MapOf / StructOf constructs a
	// reflected value — seed VRR so Kind folds stay sound for those apps.
	for key := range TypeForValueConstructedKeys(m, liveFn, scanAll) {
		if key == "" {
			continue
		}
		rr[key] = true
		rr["*"+strings.TrimPrefix(key, "*")] = true
		vrr[key] = true
		vrr["*"+strings.TrimPrefix(key, "*")] = true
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
	s.ReflectMapOf = reflectAPICalled(m, liveFn, scanAll, []string{
		"reflect.MapOf", "runtime.ReflectMapOf", "runtime.ReflectMapOfEmpty",
	})

	closeReflectReachable(m, s)
	// Close value-seeded set separately (no TypeFor-inspect-only keys).
	closeTypeKeySet(m, s, vrr)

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
	if in.Op == OpIfaceMake && in.Global != "" && !ifaceMakeIsTypedNil(in) {
		iface := ifaceKeyFromItab(in.Global)
		conc := concreteKeyFromItab(in.Global)
		if conc != "" && (conservative || ifaceIsAny(iface) || can[iface]) {
			rr[conc] = true
			vrr[conc] = true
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
		if s != nil && s.ReflectPointerTo {
			ptr := "*" + strings.TrimPrefix(k, "*")
			if m.LookupGlobal("$go.type."+ptr) != nil || (s.Instantiated != nil && s.Instantiated[ptr]) {
				add(ptr)
			}
		}
	}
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
			// Do not gate on ReflectMapOf call-site presence: json keeps MapOf
			// inside makeMap/makeInterface closures, which would circularly
			// prevent folding makeMap when no map values are ValueReflectReachable.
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
			// Interface-kind values: struct fields typed as any/io.Reader/…
			// Bare TypeFor interface tokens (any, error, json.Marshaler) do not
			// keep makeInterfaceArshaler — only a value whose static Kind is
			// Interface does. Detect via descriptor kind, skipping pure
			// interface type names that are never marshaled as interface fields
			// of value-seeded structs. Heuristic: key appears as a field type
			// of another value-RR struct, or is `any` used as a field.
			if kinds[k] != reflectKindInterface && kinds[base] != reflectKindInterface {
				continue
			}
			if base == "any" || base == "interface{}" || base == "error" {
				// only if some value-RR struct has a field of this type
				if valueSetHasFieldType(m, set, base) || valueSetHasFieldType(m, set, k) {
					return true
				}
				continue
			}
			// Named interfaces (io.Reader, json.Marshaler): keep only as fields.
			if valueSetHasFieldType(m, set, base) || valueSetHasFieldType(m, set, k) {
				return true
			}
		default:
			if kinds[k] == kind || kinds[base] == kind {
				return true
			}
		}
	}
	return false
}

func valueSetHasFieldType(m *Module, set map[string]bool, fieldKey string) bool {
	if m == nil || fieldKey == "" {
		return false
	}
	for k := range set {
		sk := strings.TrimPrefix(k, "*")
		for _, fk := range fieldTypeGoKeys(m, sk) {
			if fk == fieldKey || strings.TrimPrefix(fk, "*") == fieldKey {
				return true
			}
		}
	}
	return false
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
