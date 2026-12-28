package desc

import (
	"go/types"
	"sort"
	"strings"

	"github.com/achille-roussel/wasmgc-go/internal/ir"
)

// Map key hashing. runtime.mapKeyHash is generated here as a dispatch on the
// boxed key's $go.type kind. Struct and array keys get per-type $go.hash.*
// helpers reached through $go.dispatchHash, so $go.type stays at 4 fields.

func hv(v *ir.Var) ir.Expr { return &ir.Name{Raw: v.Name, Var: v} }

func hi32(n int64) ir.Expr { return &ir.Const{Op: ir.OpI32Const, I64: n} }

func hcall(fn string, args ...ir.Expr) ir.Expr {
	return &ir.Instr{Op: ir.OpCall, Func: fn, Args: args}
}

func hbin(op ir.Op, a, b ir.Expr) ir.Expr { return &ir.Instr{Op: op, Args: []ir.Expr{a, b}} }

func hget(t ir.Type, field string, x ir.Expr) ir.Expr {
	return &ir.Instr{Op: ir.OpStructGet, Type: t, Field: field, Args: []ir.Expr{x}}
}

func hcast(t ir.Type, x ir.Expr) ir.Expr {
	return &ir.Instr{Op: ir.OpRefCast, Type: t, Args: []ir.Expr{x}}
}

func hset(v *ir.Var, x ir.Expr) ir.Stmt {
	return &ir.Assign{Lhs: []ir.Dest{{Name: v.Name, Var: v}}, Rhs: x}
}

func hret(x ir.Expr) ir.Stmt { return &ir.Return{Results: []ir.Expr{x}} }

func hseq(s ...ir.Stmt) *ir.Seq { return &ir.Seq{Stmts: s} }

func hany() ir.Type { return &ir.Ref{Null: true, Heap: ir.HeapAny} }

func hmix(seed, x ir.Expr) ir.Expr { return hcall("runtime.mix32", seed, x) }

func hpanic(t ir.Expr) ir.Stmt {
	return hseq(
		&ir.ExprStmt{X: hcall("runtime.panicUnhashable", t)},
		&ir.Unreachable{},
	)
}

// recordMapKeys remembers the key types of high-level map ops.
func (g *gen) recordMapKeys() *ir.MapHashInfo {
	info := g.mod.MapHash
	if info == nil {
		info = &ir.MapHashInfo{Keys: map[string]bool{}, Aggregates: map[string]bool{}}
		g.mod.MapHash = info
	}
	for _, f := range g.mod.Funcs {
		if f == nil || f.Body == nil {
			continue
		}
		walkRegion(f.Body, func(e ir.Expr) {
			in, ok := e.(*ir.Instr)
			if !ok {
				return
			}
			switch in.Op {
			case ir.OpMapMake, ir.OpMapNext:
				if in.Str != "" {
					info.Keys[in.Str] = true
				}
			case ir.OpMapGet, ir.OpMapSet, ir.OpMapDelete:
				switch in.Str {
				case "clear":
				case "", "ok":
					info.Unknown = true
				default:
					info.Keys[in.Str] = true
				}
			}
		})
	}
	return info
}

// seedMapKeyTypes registers statically known map key types so their go/types
// are attached before emission.
func (g *gen) seedMapKeyTypes() {
	if g.mod.LookupFunc("runtime.mapKeyHash") == nil {
		return
	}
	info := g.recordMapKeys()
	for k := range info.Keys {
		if k == "any" || strings.HasPrefix(k, "iface.") {
			continue
		}
		if tr := g.types[k]; tr != nil && tr.descOK {
			continue
		}
		g.needTypeKey(k)
	}
}

type hashGroup int

const (
	hgI32 hashGroup = iota
	hgI64
	hgF32
	hgF64
	hgC64
	hgC128
	hgString
	hgPtr
	hgObj
	hgAgg
	hgUnhashable
	hgCount
)

func hashGroupOf(kind int) (hashGroup, bool) {
	switch kind {
	case KindBool, KindInt, KindInt8, KindInt16, KindInt32,
		KindUint, KindUint8, KindUint16, KindUint32, KindUintptr:
		return hgI32, true
	case KindInt64, KindUint64:
		return hgI64, true
	case KindFloat32:
		return hgF32, true
	case KindFloat64:
		return hgF64, true
	case KindComplex64:
		return hgC64, true
	case KindComplex128:
		return hgC128, true
	case KindString:
		return hgString, true
	case KindPointer:
		return hgPtr, true
	case KindChan, KindUnsafePointer, KindInterface:
		// iface.eq compares these data words by identity.
		return hgObj, true
	case KindStruct, KindArray:
		return hgAgg, true
	case KindFunc, KindMap, KindSlice:
		return hgUnhashable, true
	}
	return 0, false
}

type hashGen struct {
	g        *gen
	info     *ir.MapHashInfo
	groups   [hgCount]bool
	dynamic  bool // some key has interface type or is unknown
	reflect  bool // reflect may hand boxed or fat-pointer scalar data
	fatPtr   bool
	aggs     map[string]*typeRec
	visiting map[string]bool
}

// emitHashFuncs generates runtime.mapKeyHash and the per-type helpers it needs.
func (g *gen) emitHashFuncs() error {
	f := g.mod.LookupFunc("runtime.mapKeyHash")
	if f == nil {
		return nil
	}
	info := g.recordMapKeys()
	h := &hashGen{g: g, info: info, aggs: map[string]*typeRec{}, visiting: map[string]bool{}}
	// Rebuild per-type helpers so they reflect this pass's descriptors.
	out := g.mod.Funcs[:0]
	for _, fn := range g.mod.Funcs {
		if fn != nil && strings.HasPrefix(fn.Name, "$go.hash.") {
			continue
		}
		out = append(out, fn)
	}
	g.mod.Funcs = out

	if len(info.Keys) == 0 && !info.Unknown && !g.hasMapHashUse() {
		key := &ir.Var{Name: "key", Typ: &ir.Ref{Null: true, Named: "$go.iface"}}
		seed := &ir.Var{Name: "seed", Typ: ir.TypeI32}
		g.forceReplaceBody("runtime.mapKeyHash", []*ir.Var{key, seed}, []ir.Type{ir.TypeI32}, hseq(hret(hv(seed))))
		return nil
	}
	used := g.mapHashCallers()
	h.reflect = used["runtime.ReflectMapAccess"] || used["runtime.ReflectMapAssign"] ||
		used["runtime.ReflectMapDelete"] || used["runtime.ReflectIface"]
	h.dynamic = info.Unknown || len(info.Keys) == 0 || used["runtime.ReflectMakeMap"] || g.needsDynReflect()

	keys := make([]string, 0, len(info.Keys))
	for k := range info.Keys {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		h.addKey(k)
	}
	// Keep arms chosen by an earlier pass.
	prev := make([]string, 0, len(info.Aggregates))
	for k := range info.Aggregates {
		prev = append(prev, k)
	}
	sort.Strings(prev)
	for _, k := range prev {
		if tr := g.types[k]; tr != nil {
			h.addAggregate(tr)
			h.groups[hgAgg] = true
		}
	}
	if h.dynamic {
		for i := range h.groups {
			h.groups[i] = true
		}
		h.fatPtr = true
		h.addDynamicAggregates()
	}
	h.ensureHelpers()
	h.emitDispatch()
	h.fillMapKeyHash()
	return nil
}

// hasMapHashUse reports whether any non-runtime function hashes a map key.
func (g *gen) hasMapHashUse() bool {
	found := false
	for _, f := range g.mod.Funcs {
		if f == nil || f.Body == nil || strings.HasPrefix(f.Name, "runtime.") {
			continue
		}
		walkRegion(f.Body, func(e ir.Expr) {
			in, ok := e.(*ir.Instr)
			if !ok {
				return
			}
			switch in.Op {
			case ir.OpMapGet, ir.OpMapSet:
				found = true
			case ir.OpMapDelete:
				if in.Str != "clear" {
					found = true
				}
			case ir.OpCall:
				switch in.Func {
				case "runtime.mapAccess", "runtime.mapAssign", "runtime.mapDelete",
					"runtime.ReflectMapAccess", "runtime.ReflectMapAssign", "runtime.ReflectMapDelete":
					found = true
				}
			}
		})
		if found {
			return true
		}
	}
	return false
}

// mapHashCallers reports which reflect helpers reachable code calls.
func (g *gen) mapHashCallers() map[string]bool {
	out := map[string]bool{}
	live := g.reachableFuncs()
	for _, f := range g.mod.Funcs {
		if f == nil || f.Body == nil || strings.HasPrefix(f.Name, "runtime.") || strings.HasPrefix(f.Name, "$go.") {
			continue
		}
		if len(live) > 0 && !live[f.Name] {
			continue
		}
		walkRegion(f.Body, func(e ir.Expr) {
			in, ok := e.(*ir.Instr)
			if !ok || in.Op != ir.OpCall {
				return
			}
			switch in.Func {
			case "runtime.ReflectMapAccess", "runtime.ReflectMapAssign", "runtime.ReflectMapDelete",
				"runtime.ReflectMakeMap", "runtime.ReflectIface":
				out[in.Func] = true
			}
		})
	}
	return out
}

func (h *hashGen) addKey(k string) {
	g := h.g
	if k == "any" || k == "error" || strings.HasPrefix(k, "iface.") {
		h.dynamic = true
		return
	}
	if k == "unsafe.Pointer" {
		h.groups[hgObj] = true
		return
	}
	tr := g.types[k]
	var t types.Type
	if tr != nil {
		t = tr.goType
	}
	if t == nil {
		t = builtinType(k)
	}
	if t == nil {
		t = g.lookupType(k)
	}
	if t == nil {
		switch {
		case strings.HasPrefix(k, "*"):
			h.groups[hgPtr] = true
			h.fatPtr = true
		case strings.HasPrefix(k, "chan") || strings.HasPrefix(k, "<-chan"):
			h.groups[hgObj] = true
		default:
			h.dynamic = true
		}
		return
	}
	if _, ok := types.Unalias(t).(*types.TypeParam); ok {
		h.dynamic = true
		return
	}
	kind := kindOf(t)
	if kind == KindInterface {
		h.dynamic = true
		return
	}
	grp, ok := hashGroupOf(kind)
	if !ok {
		h.dynamic = true
		return
	}
	h.groups[grp] = true
	switch grp {
	case hgPtr:
		if !isObjectPointerApprox(types.Unalias(t).Underlying()) {
			h.fatPtr = true
		}
	case hgAgg:
		if tr == nil {
			h.dynamic = true
			return
		}
		if tr.goType == nil {
			tr.goType = t
		}
		h.addAggregate(tr)
	}
}

func (h *hashGen) addDynamicAggregates() {
	g := h.g
	seen := map[string]bool{}
	var keys []string
	add := func(k string) {
		if k != "" && !seen[k] {
			seen[k] = true
			keys = append(keys, k)
		}
	}
	for k := range g.liveAnyConcretes {
		add(k)
	}
	for _, it := range g.itabs {
		add(it.concKey)
	}
	if h.reflect || g.needsDynReflect() || h.info.Unknown || len(h.info.Keys) == 0 {
		// ReflectIface builds itabs at runtime. Uncomparable aggregates must
		// still panic; comparable ones missing here fall back to the seed.
		for k, tr := range g.types {
			if tr == nil || !tr.descOK || tr.comparable || (tr.kind != KindStruct && tr.kind != KindArray) {
				continue
			}
			if g.mod.LookupFunc("$go.eq."+sanitize(k)) != nil {
				add(k)
			}
		}
		// Keys of map types that reflect may construct.
		for _, tr := range g.types {
			if tr == nil || tr.kind != KindMap || tr.goType == nil {
				continue
			}
			m, ok := tr.goType.Underlying().(*types.Map)
			if !ok {
				continue
			}
			if st, ok := types.Unalias(m.Elem()).(*types.Struct); ok && st.NumFields() == 0 {
				continue // closeUniverse's synthetic map[T]struct{}
			}
			add(TypeKey(m.Key()))
		}
	}
	sort.Strings(keys)
	for _, k := range keys {
		tr := g.types[k]
		if tr == nil || !tr.descOK || (tr.kind != KindStruct && tr.kind != KindArray) {
			continue
		}
		h.addAggregate(tr)
	}
}

func (h *hashGen) addAggregate(tr *typeRec) {
	if tr == nil || h.aggs[tr.key] != nil {
		return
	}
	if tr.kind != KindStruct && tr.kind != KindArray {
		return
	}
	if tr.goType != nil && hashHasJSExtern(tr.goType) {
		return
	}
	if h.g.mod.LookupGlobal(tr.global) == nil {
		return
	}
	h.aggs[tr.key] = tr
	h.info.Aggregates[tr.key] = true
	if !tr.comparable {
		h.groups[hgUnhashable] = true
		return
	}
	h.emitHashFunc(tr)
}

func hashHasJSExtern(t types.Type) bool {
	if t == nil {
		return false
	}
	if containsJSExtern(t) {
		return true
	}
	switch u := types.Unalias(t).Underlying().(type) {
	case *types.Array:
		return hashHasJSExtern(u.Elem())
	case *types.Struct:
		for i := 0; i < u.NumFields(); i++ {
			if hashHasJSExtern(u.Field(i).Type()) {
				return true
			}
		}
	case *types.Pointer:
		return isJSValueType(u.Elem())
	}
	return false
}

func (h *hashGen) ensureHelpers() {
	g := h.g
	if h.fatPtr {
		g.ensureFatPtrEqFunc()
		if g.mod.LookupFunc("runtime.FatPtrBaseIndex") == nil {
			g.mod.Funcs = append(g.mod.Funcs, &ir.Func{Name: "runtime.FatPtrBaseIndex", Body: &ir.Seq{}})
		}
		g.fillFatPtrBaseIndex()
	}
	if h.groups[hgC64] || h.groups[hgC128] {
		g.ensureComplexTypes()
	}
}

func (g *gen) descID(tr *typeRec) int32 {
	if gl := g.mod.LookupGlobal(tr.global); gl != nil {
		if in, ok := gl.Init.(*ir.Instr); ok && len(in.Args) > 0 {
			if c, ok := in.Args[0].(*ir.Const); ok {
				return int32(c.I64)
			}
		}
	}
	return tr.id
}

func (h *hashGen) putFunc(name string, params []*ir.Var, body ir.Region) {
	g := h.g
	if g.mod.LookupFunc(name) != nil {
		g.forceReplaceBody(name, params, []ir.Type{ir.TypeI32}, body)
		return
	}
	g.mod.Funcs = append(g.mod.Funcs, &ir.Func{
		Name: name, Params: params, Results: []ir.Type{ir.TypeI32}, Body: body,
	})
}

type hashArm struct {
	id   int32
	body func() ir.Stmt
}

// hashDispatch returns a binary-search dispatch over sorted arms.
func hashDispatch(v *ir.Var, arms []hashArm, fallback func() ir.Stmt) ir.Stmt {
	if len(arms) == 0 {
		return fallback()
	}
	if len(arms) <= 3 {
		var chain ir.Stmt = fallback()
		for i := len(arms) - 1; i >= 0; i-- {
			chain = &ir.If{
				Cond: hbin(ir.OpI32Eq, hv(v), hi32(int64(arms[i].id))),
				Then: hseq(arms[i].body()),
				Else: hseq(chain),
			}
		}
		return chain
	}
	mid := len(arms) / 2
	return &ir.If{
		Cond: hbin(ir.OpI32LtS, hv(v), hi32(int64(arms[mid].id))),
		Then: hseq(hashDispatch(v, arms[:mid], fallback)),
		Else: hseq(hashDispatch(v, arms[mid:], fallback)),
	}
}

func (h *hashGen) emitDispatch() {
	if !h.groups[hgAgg] {
		return
	}
	t := &ir.Var{Name: "t", Typ: &ir.Ref{Named: "$go.type"}}
	data := &ir.Var{Name: "data", Typ: hany()}
	seed := &ir.Var{Name: "seed", Typ: ir.TypeI32}
	id := &ir.Var{Name: "id", Typ: ir.TypeI32}
	var arms []hashArm
	seen := map[int32]bool{}
	for _, tr := range h.aggs {
		tid := h.g.descID(tr)
		if seen[tid] {
			continue
		}
		seen[tid] = true
		if !tr.comparable {
			disp := typeDisplayName(tr)
			if disp != "" && !namedDisplay(disp) {
				// ReflectTypeName only records qualified names.
				arms = append(arms, hashArm{tid, func() ir.Stmt {
					return hseq(
						&ir.ExprStmt{X: hcall("runtime.panicUnhashableName", &ir.Instr{Op: ir.OpStringLit, Str: disp})},
						&ir.Unreachable{},
					)
				}})
				continue
			}
			arms = append(arms, hashArm{tid, func() ir.Stmt { return hpanic(hv(t)) }})
			continue
		}
		name := "$go.hash." + sanitize(tr.key)
		arms = append(arms, hashArm{tid, func() ir.Stmt { return hret(hcall(name, hv(data), hv(seed))) }})
	}
	sort.Slice(arms, func(i, j int) bool { return arms[i].id < arms[j].id })
	body := hseq(
		&ir.VarDef{Var: id},
		hset(id, hget(t.Typ, "id", hv(t))),
		hashDispatch(id, arms, func() ir.Stmt { return hret(hv(seed)) }),
		&ir.Unreachable{},
	)
	h.putFunc("$go.dispatchHash", []*ir.Var{t, data, seed}, body)
}

func (h *hashGen) unbox(data *ir.Var, kind string, res ir.Type) ir.Expr {
	g := h.g
	box := "$go.box." + kind
	if h.reflect {
		fn := "runtime.ReflectUnbox" + strings.ToUpper(kind)
		g.ensureReflectUnbox(fn, box, res)
		return &ir.Instr{Op: ir.OpCall, Func: fn, Type: res, Args: []ir.Expr{hv(data)}}
	}
	bt := &ir.Ref{Named: box}
	return hget(bt, "v", hcast(bt, hv(data)))
}

func (h *hashGen) fillMapKeyHash() {
	g := h.g
	ifaceTy := &ir.Ref{Null: true, Named: "$go.iface"}
	itabTy := &ir.Ref{Named: "$go.itab"}
	typeTy := &ir.Ref{Named: "$go.type"}
	key := &ir.Var{Name: "key", Typ: ifaceTy}
	seed := &ir.Var{Name: "seed", Typ: ir.TypeI32}
	t := &ir.Var{Name: "t", Typ: typeTy}
	data := &ir.Var{Name: "data", Typ: hany()}
	kind := &ir.Var{Name: "kind", Typ: ir.TypeI32}

	body := hseq(
		&ir.If{
			Cond: &ir.Instr{Op: ir.OpRefIsNull, Args: []ir.Expr{hv(key)}},
			Then: hseq(hret(hmix(hv(seed), hi32(0)))),
		},
		&ir.VarDef{Var: t}, &ir.VarDef{Var: data}, &ir.VarDef{Var: kind},
		hset(t, hget(itabTy, "type", hget(ifaceTy, "itab", hv(key)))),
		hset(data, hget(ifaceTy, "data", hv(key))),
		hset(kind, hget(typeTy, "kind", hv(t))),
	)
	acc := seed
	if h.dynamic {
		// Equal interface values share a dynamic type; mixing its id keeps
		// distinct types with equal payloads apart.
		acc = &ir.Var{Name: "acc", Typ: ir.TypeI32}
		body.Stmts = append(body.Stmts, &ir.VarDef{Var: acc}, hset(acc, hmix(hv(seed), hget(typeTy, "id", hv(t)))))
	}

	arm := func(grp hashGroup) ir.Stmt {
		switch grp {
		case hgI32:
			return hret(hmix(hv(acc), h.unbox(data, "i32", ir.TypeI32)))
		case hgI64:
			return hret(hcall("runtime.hashI64", h.unbox(data, "i64", ir.TypeI64), hv(acc)))
		case hgF32:
			return hret(hcall("runtime.hashF32", h.unbox(data, "f32", ir.TypeF32), hv(acc)))
		case hgF64:
			return hret(hcall("runtime.hashF64", h.unbox(data, "f64", ir.TypeF64), hv(acc)))
		case hgC64, hgC128:
			name, fn, rfn := "$go.complex128", "runtime.hashC128", "runtime.ReflectComplex128"
			if grp == hgC64 {
				name, fn, rfn = "$go.complex64", "runtime.hashC64", "runtime.ReflectComplex64"
			}
			if h.reflect && g.mod.LookupFunc(rfn) != nil {
				return hret(hcall("runtime.hashC128", hcall(rfn, hv(data)), hv(acc)))
			}
			return hret(hcall(fn, hcast(&ir.Ref{Named: name}, hv(data)), hv(acc)))
		case hgString:
			st := &ir.Ref{Named: "$go.string"}
			var s ir.Expr = hcast(st, hv(data))
			if h.reflect {
				g.ensureReflectString()
				s = &ir.Instr{Op: ir.OpCall, Func: "runtime.ReflectString", Type: st, Args: []ir.Expr{hv(data)}}
			}
			return hret(hcall("runtime.strhash", s, hv(acc)))
		case hgPtr:
			if h.fatPtr {
				return hret(hcall("runtime.hashPtrIdentity", hv(data), hv(acc)))
			}
			return hret(hcall("runtime.hashObjIdentity", hv(data), hv(acc)))
		case hgObj:
			return hret(hcall("runtime.hashObjIdentity", hv(data), hv(acc)))
		case hgAgg:
			return hret(hcall("$go.dispatchHash", hv(t), hv(data), hv(acc)))
		case hgUnhashable:
			return hpanic(hv(t))
		}
		return hret(hv(acc))
	}

	// Collapse consecutive kinds sharing a group into ranges.
	type rng struct {
		lo, hi int
		grp    hashGroup
	}
	var ranges []rng
	for k := KindBool; k <= KindUnsafePointer; k++ {
		grp, ok := hashGroupOf(k)
		if !ok || !h.groups[grp] {
			continue
		}
		if n := len(ranges); n > 0 && ranges[n-1].grp == grp && ranges[n-1].hi == k-1 {
			ranges[n-1].hi = k
			continue
		}
		ranges = append(ranges, rng{k, k, grp})
	}
	fallback := func() ir.Stmt { return hret(hv(acc)) }
	match := func(r rng) ir.Expr {
		if r.lo == r.hi {
			return hbin(ir.OpI32Eq, hv(kind), hi32(int64(r.lo)))
		}
		return hbin(ir.OpI32LeU, hbin(ir.OpI32Sub, hv(kind), hi32(int64(r.lo))), hi32(int64(r.hi-r.lo)))
	}
	var tree func(rs []rng) ir.Stmt
	tree = func(rs []rng) ir.Stmt {
		if len(rs) <= 3 {
			chain := fallback()
			for i := len(rs) - 1; i >= 0; i-- {
				chain = &ir.If{Cond: match(rs[i]), Then: hseq(arm(rs[i].grp)), Else: hseq(chain)}
			}
			return chain
		}
		mid := len(rs) / 2
		return &ir.If{
			Cond: hbin(ir.OpI32LtS, hv(kind), hi32(int64(rs[mid].lo))),
			Then: hseq(tree(rs[:mid])),
			Else: hseq(tree(rs[mid:])),
		}
	}
	body.Stmts = append(body.Stmts, tree(ranges), &ir.Unreachable{})
	g.forceReplaceBody("runtime.mapKeyHash", []*ir.Var{key, seed}, []ir.Type{ir.TypeI32}, body)
}

func (h *hashGen) emitHashFunc(tr *typeRec) string {
	g := h.g
	name := "$go.hash." + sanitize(tr.key)
	if g.mod.LookupFunc(name) != nil {
		return name
	}
	if h.visiting[name] {
		return name
	}
	h.visiting[name] = true
	data := &ir.Var{Name: "data", Typ: hany()}
	seed := &ir.Var{Name: "seed", Typ: ir.TypeI32}
	var body ir.Region
	if tr.kind == KindArray {
		body = h.arrayHashBody(tr, data, seed)
	} else {
		body = h.structHashBody(tr, data, seed)
	}
	h.putFunc(name, []*ir.Var{data, seed}, body)
	return name
}

func identityHashBody(data, seed *ir.Var) ir.Region {
	return hseq(hret(hcall("runtime.hashObjIdentity", hv(data), hv(seed))))
}

// structHashBody combines field hashes left-to-right, skipping blank and
// zero-size fields like structEqualBody.
func (h *hashGen) structHashBody(tr *typeRec, data, seed *ir.Var) ir.Region {
	st, wasmName := h.g.structShape(tr)
	if st == nil || wasmName == "" || h.g.mod.LookupType(wasmName) == nil {
		return identityHashBody(data, seed)
	}
	sty := &ir.Ref{Named: wasmName}
	sv := &ir.Var{Name: "sv", Typ: sty}
	acc := &ir.Var{Name: "h", Typ: ir.TypeI32}
	seq := hseq(
		&ir.VarDef{Var: sv}, &ir.VarDef{Var: acc},
		hset(sv, hcast(sty, hv(data))),
		hset(acc, hv(seed)),
	)
	for i := 0; i < st.NumFields(); i++ {
		f := st.Field(i)
		if f.Name() == "_" || isZeroSizeType(f.Type()) {
			continue
		}
		fa := hget(sty, f.Name(), hv(sv))
		seq.Stmts = append(seq.Stmts, hset(acc, h.fieldHashExpr(f.Type(), fa, hv(acc))))
	}
	seq.Stmts = append(seq.Stmts, hret(hv(acc)))
	return seq
}

// arrayHashBody combines element hashes; a null array is the zero array.
func (h *hashGen) arrayHashBody(tr *typeRec, data, seed *ir.Var) ir.Region {
	g := h.g
	arrName := g.arrayIRName(tr)
	var arr *types.Array
	if tr.goType != nil {
		arr, _ = tr.goType.Underlying().(*types.Array)
	}
	if arr == nil || arrName == "" {
		return identityHashBody(data, seed)
	}
	n := arr.Len()
	if n == 0 {
		return hseq(hret(hv(seed)))
	}
	aty := &ir.Ref{Named: arrName}
	atyNull := &ir.Ref{Named: arrName, Null: true}
	sv := &ir.Var{Name: "sv", Typ: atyNull}
	acc := &ir.Var{Name: "h", Typ: ir.TypeI32}
	iv := &ir.Var{Name: "i", Typ: ir.TypeI32}
	getOp := ir.OpArrayGet
	switch arrName {
	case "$go.bytes", "$go.i16s":
		getOp = ir.OpArrayGetU
	}
	suf := sanitize(tr.key)
	doneL := "hasharr_" + suf + "_done"
	contL := "hasharr_" + suf + "_cont"
	ea := &ir.Instr{Op: getOp, Type: aty, Args: []ir.Expr{hv(sv), hv(iv)}}
	elemH := h.fieldHashExpr(arr.Elem(), ea, hv(acc))
	zero := g.zeroValueExpr(tr)
	if zero == nil {
		zero = &ir.Instr{Op: ir.OpArrayNewDefault, Type: aty, Args: []ir.Expr{hi32(n)}}
	}
	return hseq(
		&ir.VarDef{Var: sv}, &ir.VarDef{Var: acc}, &ir.VarDef{Var: iv},
		hset(sv, hcast(atyNull, hv(data))),
		hset(acc, hv(seed)),
		&ir.If{
			Cond: &ir.Instr{Op: ir.OpRefIsNull, Args: []ir.Expr{hv(sv)}},
			Then: hseq(hset(sv, zero)),
		},
		hset(iv, hi32(0)),
		&ir.Block{
			Name: doneL,
			Body: &ir.Loop{
				Name: contL,
				Body: hseq(
					&ir.If{
						Cond: hbin(ir.OpI32GeU, hv(iv), hi32(n)),
						Then: hseq(hret(hv(acc))),
					},
					hset(acc, elemH),
					hset(iv, hbin(ir.OpI32Add, hv(iv), hi32(1))),
					&ir.Br{Label: contL},
				),
			},
		},
		&ir.Unreachable{},
	)
}

func (h *hashGen) nestedHash(t types.Type, a, acc ir.Expr) ir.Expr {
	key := TypeKey(t)
	tr := h.g.types[key]
	if tr == nil || tr.goType == nil {
		tr = &typeRec{key: key, goType: t, kind: kindOf(t), comparable: true}
	}
	name := h.emitHashFunc(tr)
	return hcall(name, hcast(hany(), a), acc)
}

// fieldHashExpr hashes field value a into acc, mirroring fieldEqExpr.
func (h *hashGen) fieldHashExpr(ft types.Type, a, acc ir.Expr) ir.Expr {
	ft = types.Unalias(ft)
	ident := func() ir.Expr { return hcall("runtime.hashObjIdentity", hcast(hany(), a), acc) }
	switch u := ft.(type) {
	case *types.Basic:
		switch u.Kind() {
		case types.Int64, types.Uint64:
			return hcall("runtime.hashI64", a, acc)
		case types.Float32:
			return hcall("runtime.hashF32", a, acc)
		case types.Float64:
			return hcall("runtime.hashF64", a, acc)
		case types.String:
			return hcall("runtime.strhash", a, acc)
		case types.Complex64:
			h.g.ensureComplexTypes()
			return hcall("runtime.hashC64", a, acc)
		case types.Complex128, types.UntypedComplex:
			h.g.ensureComplexTypes()
			return hcall("runtime.hashC128", a, acc)
		case types.UnsafePointer:
			return ident()
		default:
			return hmix(acc, a)
		}
	case *types.Named:
		if isJSValueType(u) {
			return acc
		}
		switch u.Underlying().(type) {
		case *types.Struct, *types.Array:
			if hashHasJSExtern(u) {
				return acc
			}
			return h.nestedHash(u, a, acc)
		}
		return h.fieldHashExpr(u.Underlying(), a, acc)
	case *types.Array:
		if hashHasJSExtern(u) {
			return acc
		}
		return h.nestedHash(u, a, acc)
	case *types.Interface:
		h.dynamic = true
		ifaceTy := &ir.Ref{Null: true, Named: "$go.iface"}
		return hcall("runtime.mapKeyHash", hcast(ifaceTy, a), acc)
	case *types.Pointer:
		if isJSValueType(u.Elem()) {
			return acc
		}
		if isObjectPointerApprox(u) {
			return ident()
		}
		h.fatPtr = true
		return hcall("runtime.hashPtrIdentity", hcast(hany(), a), acc)
	default:
		// Chans and anonymous nested structs compare by identity.
		return ident()
	}
}
