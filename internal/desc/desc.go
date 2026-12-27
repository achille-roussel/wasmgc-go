// Package desc is stream G: type descriptors and itables.
//
// It consumes the IR module after PackageHigh/escape and before RuntimeOps,
// sharing the type intern table conventions with codegen (IdxGoType etc.).
// See docs/design/03-type-mapping.md and 09-bootstrap-plan.md M4.
package desc

import (
	"fmt"
	"go/ast"
	"go/types"
	"strconv"
	"strings"

	"github.com/achille-roussel/wasmgc-go/internal/ir"
	"github.com/achille-roussel/wasmgc-go/internal/load"
	"github.com/achille-roussel/wasmgc-go/internal/mono"
)

// Kind constants match reflect.Kind / abi.Kind for descriptor field $kind.
const (
	KindBool = iota + 1
	KindInt
	KindInt8
	KindInt16
	KindInt32
	KindInt64
	KindUint
	KindUint8
	KindUint16
	KindUint32
	KindUint64
	KindUintptr
	KindFloat32
	KindFloat64
	KindComplex64
	KindComplex128
	KindArray
	KindChan
	KindFunc
	KindInterface
	KindMap
	KindPointer
	KindSlice
	KindString
	KindStruct
	KindUnsafePointer
)

// Populate emits type descriptor globals, itable types/globals, boxing
// helpers, equal stubs, and method wrappers required by iface ops in mod.
// prog supplies go/types for method sets and embedding.
func Populate(mod *ir.Module, prog *load.Program) error {
	if mod == nil {
		return fmt.Errorf("desc.Populate: nil module")
	}
	g := &gen{
		mod:              mod,
		prog:             prog,
		types:            map[string]*typeRec{},
		itabs:            map[string]*itabRec{},
		ifaces:           map[string]bool{},
		asserts:          map[string]bool{},
		wrappers:         map[string]bool{},
		equals:           map[string]bool{},
		boxes:            map[string]bool{},
		nointerface:      map[string]bool{},
		liveAnyConcretes: map[string]bool{},
		assertItabs:      map[string]bool{},
	}
	g.ensurePreludeShapes()
	// Stub generic dyn containers before scan so fmt hello does not seed
	// dynVal/dynBox descriptors from Field/TypeOf helper bodies.
	// A later Populate restores the saved bodies if a constructor became
	// reachable after RuntimeOps.
	if g.needsDynReflect() {
		g.restoreDynHelpers()
	} else {
		g.stubUnusedDynReflect()
	}
	g.scanModule()
	if prog != nil {
		g.collectFromProgram()
		g.collectNointerface()
		g.closeLiveConcreteFields()
		// Blank unused Value.Interface kind arms before synthesize/emit so
		// float/int any-itabs are not created for Println-only programs.
		g.rewriteReflectInterfaceKinds()
		g.synthesizeAssertItabs()
	} else {
		g.rewriteReflectInterfaceKinds()
	}
	if err := g.emitAll(); err != nil {
		return err
	}
	// Restrict iface→iface assert expansion to itabs from live makes /
	// synthesizeAssertItabs (see lower.expandIfaceToIfaceAssert).
	g.mod.AssertItabs = g.assertItabs
	return nil
}

type typeRec struct {
	key        string
	goType     types.Type // may be nil for synthetic
	global     string
	id         int32
	kind       int
	name       string
	comparable bool
	ptrElem    string // type key of element for pointers
	// descOK: emit $go.type.* + ReflectTypeName/Implements. Cleared for keys
	// registered only from dead OpIfaceCall (lookupIface / itabtype still
	// need the entry; PruneUnusedTypes drops the itabtype after DCE).
	descOK bool
}

type itabRec struct {
	key      string // full itab global name
	ifaceKey string
	concKey  string
	iface    *types.Interface
	concrete types.Type
	typeName string // Wasm itab struct type name
	methods  []methodSlot
}

type methodSlot struct {
	name    string
	wrapFn  string
	sigName string // funcref type name
}

type gen struct {
	mod              *ir.Module
	prog             *load.Program
	types            map[string]*typeRec
	itabs            map[string]*itabRec
	ifaces           map[string]bool // iface keys needed for OpIfaceCall (itabtype)
	asserts          map[string]bool // iface keys that are OpIfaceAssert destinations
	wrappers         map[string]bool
	equals           map[string]bool
	boxes            map[string]bool
	nointerface      map[string]bool // //go:nointerface methods (fn.String() keys)
	liveAnyConcretes map[string]bool // concretes boxed as any from live funcs
	assertItabs      map[string]bool // itab globals live asserts may global.get
	nextID           int32
	// emitting tracks type globals currently being built so recursive /
	// cyclic types (type T []T) do not re-enter emitTypeGlobal forever.
	emitting map[string]bool
	// cyclicFixups: type T []T descriptors cannot global.get themselves in a
	// Wasm constant init (index N in global N). Emit a mutable placeholder,
	// then $go.desc.fixupCyclicTypes (called from main.run) installs the real
	// init that self-references (json RecursiveSlice / UnsupportedValues).
	cyclicFixups []cyclicTypeFixup
	// cached needsFuncParamAPI (NumIn/In reachable via real call).
	funcParamAPI    bool
	funcParamAPISet bool
	// cached needsDynReflect (StructOf/SliceOf/… call-reachable).
	dynReflect    bool
	dynReflectSet bool
	// cached needsFieldByIndex (emitItab × filterIfaceMethods must not
	// re-walk every reachable body — O(itabs×IR) hung Stage-1 Populate).
	fieldByIndex    bool
	fieldByIndexSet bool
	// reachableFuncs / callsFunc caches: both walk the whole call graph;
	// emitAll invokes them per-type (slice Cap/SetLen, struct Addr, …).
	reachableCache map[string]bool
	callsFuncCache map[string]bool
	// uniqLocal increments for unique Var names inside shared helpers
	// (ReflectMethodValue inlines loadRecv many times in one function).
	uniqLocal int
	// Field metadata tables keyed by type id (replaces per-struct stubs).
	fieldNameEntries []fieldStringEntry
	fieldTagEntries  []fieldStringEntry
	fieldTypeEntries []fieldTypeEntry
}

// FixupCyclicTypesFunc is prepended to export "run" when present.
const FixupCyclicTypesFunc = "$go.desc.fixupCyclicTypes"

type cyclicTypeFixup struct {
	global string
	init   ir.Expr
}

func (g *gen) ensurePreludeShapes() {
	// Mirror codegen prelude so IR verify can resolve struct.get field types.
	// Codegen skips names already present when emitting the real prelude.
	g.mod.InternType(&ir.TypeDef{Name: "$go.object", Kind: ir.TypeStruct})
	g.mod.InternType(&ir.TypeDef{
		Name: "$go.bytes", Kind: ir.TypeArray, Elem: ir.TypeI8, ElemMut: true,
	})
	g.mod.InternType(&ir.TypeDef{
		Name:  "$go.string",
		Kind:  ir.TypeStruct,
		Super: "$go.object",
		Fields: []ir.Field{
			{Name: "data", Type: &ir.Ref{Named: "$go.bytes"}},
			{Name: "off", Type: ir.TypeI32},
			{Name: "len", Type: ir.TypeI32},
		},
	})
	g.mod.InternType(&ir.TypeDef{
		Name:  "$go.type",
		Kind:  ir.TypeStruct,
		Super: "$go.object",
		Fields: []ir.Field{
			{Name: "id", Type: ir.TypeI32},
			{Name: "kind", Type: ir.TypeI32},
			{Name: "name", Type: &ir.Ref{Null: true, Named: "$go.string"}},
			{Name: "extra", Type: &ir.Ref{Null: true, Named: "$go.object"}},
		},
	})
	g.mod.InternType(&ir.TypeDef{
		Name:  "$go.itab",
		Kind:  ir.TypeStruct,
		Super: "$go.object",
		Fields: []ir.Field{
			{Name: "type", Type: &ir.Ref{Named: "$go.type"}},
		},
	})
	g.mod.InternType(&ir.TypeDef{
		Name:  "$go.iface",
		Kind:  ir.TypeStruct,
		Super: "$go.object",
		Fields: []ir.Field{
			{Name: "itab", Type: &ir.Ref{Named: "$go.itab"}},
			{Name: "data", Type: &ir.Ref{Null: true, Heap: ir.HeapAny}},
		},
	})
	// Box types for scalar → interface.
	// $go.box.string is not part of the unconditional prelude (empty_main size
	// budget); intern it lazily via ensureBoxString when reflect New/Set needs it.
	for _, kind := range []struct {
		name string
		ty   ir.Type
	}{
		{"$go.box.i32", ir.TypeI32},
		{"$go.box.i64", ir.TypeI64},
		{"$go.box.f32", ir.TypeF32},
		{"$go.box.f64", ir.TypeF64},
	} {
		g.mod.InternType(&ir.TypeDef{
			Name:  kind.name,
			Kind:  ir.TypeStruct,
			Super: "$go.object",
			Fields: []ir.Field{
				{Name: "v", Type: kind.ty, Mut: true},
			},
		})
	}
	// lower may have interned boxes first with immutable v; patch for Set*.
	// Include $go.box.string when present (added lazily by ensureBoxString).
	for _, name := range []string{"$go.box.i32", "$go.box.i64", "$go.box.f32", "$go.box.f64", "$go.box.string"} {
		if td := g.mod.LookupType(name); td != nil {
			for i := range td.Fields {
				if td.Fields[i].Name == "v" {
					td.Fields[i].Mut = true
				}
			}
		}
	}
}

func (g *gen) scanModule() {
	// Register itabs from every body (RuntimeOps expands before DCE). Record
	// which any-concretes / itab names come from Call/RefFunc-reachable funcs
	// so synthesizeAssertItabs and expandIfaceToIfaceAssert do not keep
	// methods for types only boxed in dead code (time.NewTicker leak).
	live := g.reachableFuncs()
	escapedTypeFor := ir.TypeForEscapedKeys(g.mod, live, len(live) == 0)
	g.seedValueConstructedTypes(live)
	for _, f := range g.mod.Funcs {
		if f.Body == nil {
			continue
		}
		inLive := live[f.Name]
		// Value.Interface's kind switch boxes every basic type. Skip seeding
		// those itabs here; rewriteReflectInterfaceKinds keeps only kinds
		// justified by other live boxes (see interface_prune.go).
		skipIfaceSeed := isReflectValueInterface(f.Name)
		// TypeFor[T] / TypeOf((*T)(nil)) build a typed-nil *T as a reflect.Type
		// token only — that must not seed liveAnyConcretes / assert itabs for
		// Marshaler×time.Time (Round 9 closed-world instantiated types).
		// When T escapes into New/Zero/StructOf/return/composites, the
		// allocated *T / T values need those itabs.
		typeTokenOnly := isReflectTypeTokenFunc(f.Name)
		if typeTokenOnly {
			key := ir.NormalizeTypeForKey(strings.TrimPrefix(f.Name, "reflect.TypeFor$"))
			if typeForKeyEscaped(escapedTypeFor, key) {
				typeTokenOnly = false
				g.liveAnyConcretes[key] = true
				g.liveAnyConcretes["*"+strings.TrimPrefix(key, "*")] = true
			}
		}
		walkRegion(f.Body, func(e ir.Expr) {
			in, ok := e.(*ir.Instr)
			if !ok {
				return
			}
			switch in.Op {
			case ir.OpIfaceMake:
				if in.Global != "" && !skipIfaceSeed {
					g.needItabFromName(in.Global)
					// TypeFor$ tokens still need the itab/descriptor (needItab /
					// needTypeKey) but must not enter assertItabs or
					// liveAnyConcretes — assertItabs alone feeds liveMonoOrigins
					// and would re-admit *time.Time into Marshaler assert itabs.
					if inLive && !typeTokenOnly {
						g.assertItabs[in.Global] = true
						g.noteLiveAnyConcrete(in.Global)
					}
				}
				// Type keys only from Call/RefFunc-reachable bodies: Call's
				// closed-universe asserts otherwise intern ~10 func types into
				// ReflectTypeName even when Call is later DCE'd (fmt hello).
				if inLive && in.Str != "" && strings.HasPrefix(in.Str, "type:") {
					g.needTypeKey(strings.TrimPrefix(in.Str, "type:"))
				}
			case ir.OpGlobalGet:
				if strings.HasPrefix(in.Global, "$go.itab.") && !skipIfaceSeed {
					g.needItabFromName(in.Global)
					if inLive && !typeTokenOnly {
						g.assertItabs[in.Global] = true
						g.noteLiveAnyConcrete(in.Global)
					}
				}
				if inLive && strings.HasPrefix(in.Global, "$go.type.") {
					g.needTypeKey(strings.TrimPrefix(in.Global, "$go.type."))
				}
			case ir.OpIfaceAssert:
				// Register iface→iface assert targets from every body, not only
				// Call-reachable ones. Formatter.Format is reached via itab
				// RefFunc (DCE keeps it); reachableFuncs does not follow itab
				// global inits, so Format looks "dead" here. Gating asserts on
				// inLive dropped io.Writer and skipped Writer/@.*fmt.pp
				// synthesis — State→Writer in Format then panicked
				// "missing method Writer". needTypeKey stays live-only so
				// ReflectTypeName stays lean (fmt hello size).
				if in.Global != "" {
					if strings.HasPrefix(in.Str, "iface") {
						g.asserts[in.Global] = true
						g.ifaces[in.Global] = true
					}
					if inLive {
						g.needTypeKey(in.Global)
					}
				}
			case ir.OpChanRecv, ir.OpChanSend:
				if inLive && in.Global != "" {
					g.needTypeKey(in.Global)
				}
			case ir.OpConv:
				if in.Str == "iface.eq" {
				}
			case ir.OpIfaceCall:
				// Always record iface keys for itabtype emission (RuntimeOps
				// expands before DCE: cons Function[Nil[bool],…], fmt Timeout).
				// Live calls get full descriptors; dead calls only register for
				// lookupIface — ReflectTypeName/Implements stay lean (fmt size).
				if in.Global != "" {
					g.ifaces[in.Global] = true
					if inLive {
						g.needTypeKey(in.Global)
					} else {
						g.needTypeKeyLookup(in.Global)
					}
				}
			case ir.OpCall:
				if inLive && in.Global != "" && strings.HasPrefix(in.Func, "$go.eq.") {
					g.needTypeKey(in.Global)
				}
			}
		})
	}
}

func (g *gen) noteLiveAnyConcrete(itabGlobal string) {
	// Name kept for call sites; records every concrete boxed from a live
	// iface.make (any interface), not only any/@ boxes.
	var concKey string
	rest := strings.TrimPrefix(itabGlobal, "$go.itab.")
	if i := strings.Index(rest, ".@."); i >= 0 {
		concKey = rest[i+3:]
	} else if i := strings.Index(rest, "@"); i >= 0 {
		concKey = rest[i+1:]
	}
	if concKey != "" {
		g.liveAnyConcretes[concKey] = true
	}
}

// closeLiveConcreteFields adds field types of live boxed structs into
// liveAnyConcretes so Field().Interface().(J) asserts get itabs for the
// field's dynamic type (fixedbugs/issue77779 ZeroSize embed via reflect).
func (g *gen) closeLiveConcreteFields() {
	if len(g.liveAnyConcretes) == 0 {
		return
	}
	type pair struct {
		key string
		typ types.Type
	}
	var queue []pair
	seen := map[string]bool{}
	for key := range g.liveAnyConcretes {
		// fmt.pp / fmt.fmt / buffer are boxed by the printer pool, not by
		// Println arguments. Expanding their int/[]uint8 fields into
		// liveAnyConcretes kept Interface Int arms and fmtInteger alive
		// for fmt.Println("hello").
		if isFmtPrinterConcrete(key) {
			continue
		}
		var typ types.Type
		if tr := g.types[key]; tr != nil {
			typ = tr.goType
		}
		if typ == nil {
			for _, it := range g.itabs {
				if it.concKey == key && it.concrete != nil {
					typ = it.concrete
					break
				}
			}
		}
		if typ == nil {
			continue
		}
		queue = append(queue, pair{key: key, typ: typ})
		seen[key] = true
	}
	add := func(ft types.Type) {
		fk := TypeKey(ft)
		if fk == "" || seen[fk] {
			return
		}
		seen[fk] = true
		g.liveAnyConcretes[fk] = true
		g.needTypeKey(fk)
		if tr := g.types[fk]; tr != nil && tr.goType == nil {
			tr.goType = ft
		}
		queue = append(queue, pair{key: fk, typ: ft})
		// Also the pointer form when the field is not already a pointer,
		// matching how reflect may surface addressable struct fields.
		if _, isPtr := types.Unalias(ft).(*types.Pointer); !isPtr {
			pt := types.NewPointer(ft)
			pk := TypeKey(pt)
			if pk != "" && !seen[pk] {
				seen[pk] = true
				g.liveAnyConcretes[pk] = true
				g.needTypeKey(pk)
				if tr := g.types[pk]; tr != nil && tr.goType == nil {
					tr.goType = pt
				}
			}
		}
	}
	for len(queue) > 0 {
		p := queue[0]
		queue = queue[1:]
		t := types.Unalias(p.typ)
		if ptr, ok := t.(*types.Pointer); ok {
			t = types.Unalias(ptr.Elem())
		}
		// Slice/array elems: Index().Interface().(J) (fmt []byteFormatter).
		switch u := t.(type) {
		case *types.Slice:
			add(u.Elem())
			continue
		case *types.Array:
			add(u.Elem())
			continue
		case *types.Named:
			switch uu := u.Underlying().(type) {
			case *types.Slice:
				add(uu.Elem())
				continue
			case *types.Array:
				add(uu.Elem())
				continue
			}
		}
		var st *types.Struct
		switch u := t.(type) {
		case *types.Struct:
			st = u
		case *types.Named:
			st, _ = u.Underlying().(*types.Struct)
		}
		if st == nil {
			continue
		}
		for i := 0; i < st.NumFields(); i++ {
			add(st.Field(i).Type())
		}
	}
}

// isFmtPrinterConcrete reports fmt printer / buffer types that the pool
// boxes as any. Their fields must not seed liveAnyConcretes — those are
// not user Println arguments.
func isFmtPrinterConcrete(key string) bool {
	switch strings.TrimPrefix(key, "*") {
	case "fmt.pp", "fmt.fmt", "fmt.fmtFlags", "fmt.buffer":
		return true
	}
	return false
}

// OpIfaceEq may not exist yet — we use a high-level convention via Str on comparisons.
// Register need helpers.

func (g *gen) needTypeKey(key string) {
	key = strings.TrimPrefix(key, "$go.type.")
	if key == "" {
		return
	}
	if tr, ok := g.types[key]; ok {
		tr.descOK = true
		return
	}
	g.types[key] = &typeRec{
		key:    key,
		global: "$go.type." + key,
		id:     -1,
		descOK: true,
	}
}

// needTypeKeyLookup registers key for lookupIface / itabtype without
// ReflectTypeName or $go.type.* emission (dead OpIfaceCall).
func (g *gen) needTypeKeyLookup(key string) {
	key = strings.TrimPrefix(key, "$go.type.")
	if key == "" {
		return
	}
	if _, ok := g.types[key]; ok {
		return
	}
	g.types[key] = &typeRec{
		key:    key,
		global: "$go.type." + key,
		id:     -1,
		descOK: false,
	}
}

func (g *gen) needItabFromName(name string) {
	// $go.itab.<iface>.<concrete> — concrete may contain dots.
	const prefix = "$go.itab."
	if !strings.HasPrefix(name, prefix) {
		return
	}
	rest := strings.TrimPrefix(name, prefix)
	// Split on first ".@" separator if present; else last-known scheme ifaceKey@concKey
	var ifaceKey, concKey string
	if i := strings.Index(rest, ".@."); i >= 0 {
		ifaceKey = rest[:i]
		concKey = rest[i+3:]
	} else if i := strings.Index(rest, "@"); i >= 0 {
		ifaceKey = rest[:i]
		concKey = rest[i+1:]
	} else {
		// Fallback: split on first dot for iface, rest concrete — fragile.
		ifaceKey, concKey, _ = strings.Cut(rest, ".")
	}
	if _, ok := g.itabs[name]; ok {
		return
	}
	g.itabs[name] = &itabRec{
		key:      name,
		ifaceKey: ifaceKey,
		concKey:  concKey,
		typeName: "$go.itabtype." + sanitize(ifaceKey),
	}
	g.needTypeKey(concKey)
	g.needTypeKey(ifaceKey)
}

func (g *gen) collectFromProgram() {
	if g.prog == nil {
		return
	}
	// Do not needTypeKey every package-scope / Defs TypeName: importing os→io/fs
	// pulls time into prog.Packages, and bulk-registering time.Time (and friends)
	// inflated ReflectTypeName, $go.eq/dispatchEq, and fmt Stringer/GoStringer
	// itabs for types never boxed. Descriptors are seeded from IR (scanModule)
	// and itabs only; attachGoType fills goType on keys already needed.
	// Local T == T is covered by $go.eq.* Global TypeKey on OpCall.
	for _, pkg := range g.prog.Packages {
		if pkg == nil || pkg.Types == nil {
			continue
		}
		if pkg.Info != nil {
			for _, tv := range pkg.Info.Types {
				if tv.Type == nil {
					continue
				}
				g.attachGoType(tv.Type)
			}
			for _, obj := range pkg.Info.Defs {
				if obj == nil {
					continue
				}
				g.attachGoType(obj.Type())
			}
			for _, obj := range pkg.Info.Uses {
				if obj == nil {
					continue
				}
				g.attachGoType(obj.Type())
			}
		}
	}
	// Mono-substituted anonymous interfaces (typeswitch7 case interface{bar() T}
	// → interface{bar() int}) appear as OpIfaceAssert keys but not in TypesInfo.
	// Apply each instance's Subst so synthesizeAssertItabs can lookupIface them.
	g.attachMonoAppliedTypes()

	// Resolve go types for itab keys.
	for _, it := range g.itabs {
		it.concrete = g.lookupType(it.concKey)
		it.iface = g.lookupIface(it.ifaceKey)
		if tr := g.types[it.concKey]; tr != nil && tr.goType == nil {
			tr.goType = it.concrete
		}
		if tr := g.types[it.ifaceKey]; tr != nil && tr.goType == nil && it.iface != nil {
			tr.goType = it.iface
		}
	}
	g.attachValueConstructedTypes()
	g.closeUniverse()
}

// seedValueConstructedTypes registers descriptors for types minted by
// reflect.MapOf / New / SliceOf / … from TypeFor tokens. MapOf(string, int)
// has no Go-level map[string]int value, so scanModule would otherwise omit
// $go.type.map[string]int and MapOf would intern a dyn type that json
// marshal cannot address (Len on ptr).
func (g *gen) seedValueConstructedTypes(live map[string]bool) {
	if g.mod == nil {
		return
	}
	scanAll := len(live) == 0
	for key := range ir.TypeForValueConstructedKeys(g.mod, live, scanAll) {
		if key == "" {
			continue
		}
		g.needTypeKey(key)
		g.needTypeKey("*" + strings.TrimPrefix(key, "*"))
	}
}

func (g *gen) attachValueConstructedTypes() {
	if g.mod == nil {
		return
	}
	live := g.reachableFuncs()
	scanAll := len(live) == 0
	for key := range ir.TypeForValueConstructedKeys(g.mod, live, scanAll) {
		if key == "" {
			continue
		}
		g.needTypeKey(key)
		if tr := g.types[key]; tr != nil && tr.goType == nil {
			if t := g.lookupType(key); t != nil {
				tr.goType = t
			}
		}
		pk := "*" + strings.TrimPrefix(key, "*")
		g.needTypeKey(pk)
		if tr := g.types[pk]; tr != nil && tr.goType == nil {
			if t := g.lookupType(pk); t != nil {
				tr.goType = t
			}
		}
	}
}

// attachMonoAppliedTypes registers Subst.Apply(t) for types in generic bodies
// so descriptor keys from mono lowering (iface.interface{bar() int}) get goType.
func (g *gen) attachMonoAppliedTypes() {
	if g.prog == nil || g.prog.Mono == nil {
		return
	}
	tab, _ := g.prog.Mono.(*mono.Table)
	if tab == nil {
		return
	}
	names := make([]string, 0, len(tab.ByName))
	for name := range tab.ByName {
		names = append(names, name)
	}
	sortStrings(names)
	for _, name := range names {
		inst := tab.ByName[name]
		if inst == nil || len(inst.Subst) == 0 || inst.Origin == nil {
			continue
		}
		info := tab.InfoFor[inst.Origin]
		if info == nil {
			continue
		}
		for _, tv := range info.Types {
			if tv.Type == nil {
				continue
			}
			applied := inst.Subst.Apply(tv.Type)
			if applied != nil {
				g.attachGoType(applied)
			}
		}
	}
}

// synthesizeAssertItabs emits itabs for iface→iface assert targets.
// expandIfaceToIfaceAssert scans $go.itab.<J>.@.* globals; without these,
// asserts like err.(interface{Unwrap() error}) always fail.
func (g *gen) synthesizeAssertItabs() {
	if len(g.asserts) == 0 {
		return
	}
	type conc struct {
		key string
		typ types.Type
	}
	seen := map[string]bool{}
	var concretes []conc
	restrict := len(g.liveAnyConcretes) > 0
	liveOrigins := g.liveMonoOrigins()
	for _, it := range g.itabs {
		if it.concKey == "" || it.concrete == nil || seen[it.concKey] {
			continue
		}
		if restrict && !g.liveAnyConcretes[it.concKey] {
			// OpIfaceCall method bodies are not Call-reachable, so any-boxes
			// inside them (typeparam/cons Map → Nil[bool] as any) miss
			// liveAnyConcretes. Admit empty-iface itab concretes that share a
			// mono origin with an already-live concrete (Nil[int]→Nil[bool]).
			if !g.isEmptyIfaceKey(it.ifaceKey) || !liveOrigins[monoOriginKey(it.concKey)] {
				continue
			}
		}
		seen[it.concKey] = true
		concretes = append(concretes, conc{key: it.concKey, typ: it.concrete})
	}
	// Field-closure / reflect concretes may be live without a prior itab
	// (ReflectIface builds a type-only itab at runtime). Still synthesize
	// assert itabs from their go/types (issue77779 ZeroSize).
	if restrict {
		keys := make([]string, 0, len(g.liveAnyConcretes))
		for k := range g.liveAnyConcretes {
			keys = append(keys, k)
		}
		sortStrings(keys)
		for _, k := range keys {
			if seen[k] {
				continue
			}
			tr := g.types[k]
			if tr == nil || tr.goType == nil {
				continue
			}
			seen[k] = true
			concretes = append(concretes, conc{key: k, typ: tr.goType})
		}
	}
	assertKeys := make([]string, 0, len(g.asserts))
	for k := range g.asserts {
		assertKeys = append(assertKeys, k)
	}
	sortStrings(assertKeys)
	// Hoist once: callsFunc walks the whole reachable call graph; invoking it
	// inside asserts×concretes never terminates in practice for encoding/json.
	addrLive := g.callsFunc("reflect.Value.Addr")
	for _, ifaceKey := range assertKeys {
		if ifaceKey == "any" || ifaceKey == "interface{}" {
			continue
		}
		iface := g.lookupIface(ifaceKey)
		if iface == nil || iface.Empty() {
			continue
		}
		if tr := g.types[ifaceKey]; tr != nil && tr.goType == nil {
			tr.goType = iface
		}
		var ifaceTy types.Type = iface
		if tr := g.types[ifaceKey]; tr != nil && tr.goType != nil {
			ifaceTy = tr.goType
		}
		// Assert itabs pull concrete methods that OpIfaceCall param ifaces
		// (Function[Cons[bool],any] in List.Match). Those methods may not be
		// Call-reachable, so scanModule never registered the itabtypes.
		g.needIfaceSigTypes(iface)
		for _, c := range concretes {
			cands := []conc{c}
			// json TypeAssert on va.Addr() → *T. Emit *T assert itabs for
			// object pointers (*Struct / *[N]T) always; for scalars/named
			// basics only when T itself implements (value methods) so
			// Addr(New().Elem()).(Iface) works (jsonbyte MarshalJSON) without
			// emitting *T itabs for every Stringer in fmt float.
			if _, isPtr := types.Unalias(c.typ).(*types.Pointer); !isPtr {
				elem := types.Unalias(c.typ)
				if n, ok := elem.(*types.Named); ok {
					elem = n.Underlying()
				}
				addPtr := false
				switch elem.(type) {
				case *types.Struct, *types.Array:
					addPtr = true
				case *types.Basic:
					// Only when Addr is live (json va.Addr().(Marshaler)); skip
					// in fmt float where Stringer×named-basics would bloat *T itabs.
					// Check *T implements (pointer-receiver methods like
					// *CallCheck.MarshalJSON), not only value-receiver T.
					addPtr = addrLive && g.implementsForItab(types.NewPointer(c.typ), iface)
				}
				if addPtr {
					pt := types.NewPointer(c.typ)
					cands = append(cands, conc{key: TypeKey(pt), typ: pt})
				}
			}
			for _, c := range cands {
				// js.Value / js.Func are externref-backed; Stringer/any itab
				// wrappers would emit illegal ref.cast across hierarchies.
				if containsJSExtern(c.typ) {
					continue
				}
				if !g.implementsForItab(c.typ, iface) {
					continue
				}
				g.needTypeKey(c.key)
				if tr := g.types[c.key]; tr != nil && tr.goType == nil {
					tr.goType = c.typ
				}
				name := ItabGlobal(ifaceTy, c.typ)
				// ItabGlobal uses TypeKey(ifaceTy); for anonymous interfaces that
				// matches ifaceKey. If a Named wrapper diverges, force the assert key.
				if TypeKey(ifaceTy) != ifaceKey {
					name = "$go.itab." + ifaceKey + ".@." + c.key
				}
				g.needItabFromName(name)
				g.assertItabs[name] = true
				if it := g.itabs[name]; it != nil {
					if it.concrete == nil {
						it.concrete = c.typ
					}
					if it.iface == nil {
						it.iface = iface
					}
				}
			}
		}
	}
	// rtlink AppendFiles types (e.g. runtime.plainError) are absent from
	// prog.Packages, so concretes above lack go/types. If the Error method
	// IR exists and any-itab was emitted, force error/@ itab; emitItab uses
	// ensureWrapperFromIR when concrete is nil.
	g.synthesizeAppendFilesErrorItabs()
}

// liveMonoOrigins returns TypeKey origins (strip $args) for live concretes.
func (g *gen) liveMonoOrigins() map[string]bool {
	out := map[string]bool{}
	for k := range g.liveAnyConcretes {
		out[monoOriginKey(k)] = true
	}
	for name, it := range g.itabs {
		if it.concKey == "" {
			continue
		}
		if g.assertItabs[name] || g.liveAnyConcretes[it.concKey] {
			out[monoOriginKey(it.concKey)] = true
		}
	}
	return out
}

func monoOriginKey(typeKey string) string {
	if i := strings.Index(typeKey, "$"); i > 0 {
		// Keep pointer / slice prefixes: *main.Nil$bool → *main.Nil
		return typeKey[:i]
	}
	return typeKey
}

func (g *gen) isEmptyIfaceKey(ifaceKey string) bool {
	if ifaceKey == "any" || ifaceKey == "interface{}" {
		return true
	}
	iface := g.lookupIface(ifaceKey)
	return iface != nil && iface.Empty()
}

// needIfaceSigTypes registers interface types appearing in iface method
// signatures so emitItabType runs for them (itabmethod bodies cast to those
// itabtypes even when no concrete itab for the param iface was made).
func (g *gen) needIfaceSigTypes(iface *types.Interface) {
	if iface == nil {
		return
	}
	var walk func(t types.Type)
	walk = func(t types.Type) {
		if t == nil {
			return
		}
		t = types.Unalias(t)
		if isIfaceType(t) {
			k := TypeKey(t)
			if k == "" || k == "any" || k == "interface{}" {
				return
			}
			if !g.ifaces[k] {
				g.ifaces[k] = true
				g.needTypeKey(k)
				if tr := g.types[k]; tr != nil && tr.goType == nil {
					tr.goType = t
				}
				if u, ok := t.Underlying().(*types.Interface); ok {
					g.needIfaceSigTypes(u)
				}
			}
			return
		}
		switch t := t.(type) {
		case *types.Pointer:
			walk(t.Elem())
		case *types.Slice:
			walk(t.Elem())
		case *types.Array:
			walk(t.Elem())
		case *types.Map:
			walk(t.Key())
			walk(t.Elem())
		case *types.Chan:
			walk(t.Elem())
		case *types.Signature:
			if t.Params() != nil {
				for i := 0; i < t.Params().Len(); i++ {
					walk(t.Params().At(i).Type())
				}
			}
			if t.Results() != nil {
				for i := 0; i < t.Results().Len(); i++ {
					walk(t.Results().At(i).Type())
				}
			}
		case *types.Named:
			walk(t.Underlying())
		}
	}
	for i := 0; i < iface.NumMethods(); i++ {
		walk(iface.Method(i).Type())
	}
}

func isIfaceType(t types.Type) bool {
	_, ok := types.Unalias(t).Underlying().(*types.Interface)
	return ok
}

// synthesizeAppendFilesErrorItabs registers $go.itab.error.@.<C> for
// AppendFiles concretes that implement error via IR methods only.
func (g *gen) synthesizeAppendFilesErrorItabs() {
	if !g.asserts["error"] {
		return
	}
	iface := g.lookupIface("error")
	if iface == nil {
		return
	}
	for _, it := range g.itabs {
		if it.ifaceKey != "any" && it.ifaceKey != "interface{}" {
			continue
		}
		if it.concKey == "" {
			continue
		}
		if len(g.liveAnyConcretes) > 0 && !g.liveAnyConcretes[it.concKey] {
			continue
		}
		if g.mod.LookupFunc(it.concKey+".Error") == nil {
			continue
		}
		name := "$go.itab.error.@." + it.concKey
		g.needItabFromName(name)
		g.assertItabs[name] = true
		if dest := g.itabs[name]; dest != nil {
			if dest.iface == nil {
				dest.iface = iface
			}
			// concrete stays nil → ensureWrapperFromIR
		}
	}
}

// collectNointerface records methods marked //go:nointerface.
// go/types does not set Func.nointerface (types2 does); scan AST pragmas.
func (g *gen) collectNointerface() {
	if g.prog == nil {
		return
	}
	for _, pkg := range g.prog.Packages {
		if pkg == nil || pkg.Info == nil {
			continue
		}
		for _, f := range pkg.Syntax {
			for _, d := range f.Decls {
				fd, ok := d.(*ast.FuncDecl)
				if !ok || fd.Recv == nil || fd.Name == nil || !hasNointerfacePragma(fd) {
					continue
				}
				fn, _ := pkg.Info.Defs[fd.Name].(*types.Func)
				if fn != nil {
					g.nointerface[fn.Id()] = true
					g.nointerface[fn.FullName()] = true
				}
			}
		}
	}
}

func hasNointerfacePragma(fd *ast.FuncDecl) bool {
	if fd.Doc == nil {
		return false
	}
	for _, c := range fd.Doc.List {
		if strings.Contains(c.Text, "go:nointerface") {
			return true
		}
	}
	return false
}

// implementsForItab is types.Implements plus //go:nointerface exclusion.
// Without this, iface→iface assert synthesis would emit itabs for methods the
// compiler must omit (fixedbugs/issue47928.go).
func (g *gen) implementsForItab(V types.Type, iface *types.Interface) bool {
	if !types.Implements(V, iface) {
		return false
	}
	if len(g.nointerface) == 0 {
		return true
	}
	ms := types.NewMethodSet(V)
	for i := 0; i < iface.NumMethods(); i++ {
		m := iface.Method(i)
		sel := ms.Lookup(m.Pkg(), m.Name())
		if sel == nil {
			return false
		}
		fn, ok := sel.Obj().(*types.Func)
		if !ok {
			return false
		}
		if g.nointerface[fn.Id()] || g.nointerface[fn.FullName()] {
			return false
		}
		// Promoted methods: the selection may point at the embedded type's
		// method; also check that object's identity.
		if g.nointerface[sel.Obj().Id()] {
			return false
		}
	}
	return true
}

// ensureArraySliceElems adds Elem and []Elem for every array type in B so
// reflect.Value.Slice([N]T) can materialize []T without dynSlice empty slots.
// Fixpoint on arrays only — does not run the *T/[]T/map constructor step, so
// fmt binary size stays within budgets.
func (g *gen) ensureArraySliceElems() {
	add := func(t types.Type) {
		k := TypeKey(t)
		g.needTypeKey(k)
		if tr := g.types[k]; tr != nil && tr.goType == nil {
			tr.goType = t
		}
	}
	for {
		before := len(g.types)
		var snap []types.Type
		for _, tr := range g.types {
			if tr.goType != nil {
				snap = append(snap, tr.goType)
			}
		}
		for _, t := range snap {
			u, ok := types.Unalias(t).Underlying().(*types.Array)
			if !ok {
				continue
			}
			add(u.Elem())
			add(types.NewSlice(u.Elem()))
		}
		if len(g.types) == before {
			break
		}
	}
}

// closeUniverse extends the descriptor set with one constructor step:
// *T, []T, and map[T]struct{} for every comparable T already in B.
// See docs/design/05-unsafe-and-reflect.md (universe U = B ∪ …).
//
// After the constructor step, array Elems and []Elem are registered so
// Slice([N][M]T) does not fall through to empty dynSlice slots.
func (g *gen) closeUniverse() {
	type pair struct {
		key string
		typ types.Type
	}
	empty := types.NewStruct(nil, nil)
	// One constructor step over B (not a fixpoint).
	var base []pair
	for key, tr := range g.types {
		if tr.goType == nil {
			continue
		}
		base = append(base, pair{key: key, typ: tr.goType})
	}
	for _, p := range base {
		t := p.typ
		// Skip runtime layout aliases and other runtime package types: their
		// Wasm shapes ($go.hmap, $go.semaEntry, …) are owned by lower/rtlink
		// and are not part of the user-visible reflect universe U.
		if n, ok := types.Unalias(t).(*types.Named); ok {
			if runtimeStructAliasName(n) != "" {
				continue
			}
			if obj := n.Obj(); obj != nil && obj.Pkg() != nil &&
				(obj.Pkg().Path() == "runtime" || obj.Pkg().Name() == "runtime") {
				continue
			}
		}
		// *T
		ptr := types.NewPointer(t)
		pk := TypeKey(ptr)
		g.needTypeKey(pk)
		if tr := g.types[pk]; tr != nil && tr.goType == nil {
			tr.goType = ptr
		}
		// []T
		sl := types.NewSlice(t)
		sk := TypeKey(sl)
		g.needTypeKey(sk)
		if tr := g.types[sk]; tr != nil && tr.goType == nil {
			tr.goType = sl
		}
		// map[T]struct{} when T is comparable
		if types.Comparable(t) {
			m := types.NewMap(t, empty)
			mk := TypeKey(m)
			g.needTypeKey(mk)
			if tr := g.types[mk]; tr != nil && tr.goType == nil {
				tr.goType = m
			}
		}
	}
	g.ensureArraySliceElems()
}

func (g *gen) attachGoType(t types.Type) {
	if t == nil {
		return
	}
	key := TypeKey(t)
	if key == "" {
		return
	}
	// Only fill types we already need (from iface.make / itabs / asserts).
	tr := g.types[key]
	if tr == nil {
		return
	}
	if tr.goType == nil {
		tr.goType = t
	}
}

func (g *gen) lookupType(key string) types.Type {
	if tr, ok := g.types[key]; ok && tr.goType != nil {
		return tr.goType
	}
	if g.prog == nil {
		return nil
	}
	for _, pkg := range g.prog.Packages {
		if pkg == nil || pkg.Types == nil {
			continue
		}
		if t := findTypeByKey(pkg.Types, key); t != nil {
			return t
		}
	}
	// Builtins / universe.
	if t := builtinType(key); t != nil {
		return t
	}
	// Unnamed compounds (map[string]int, []T, [N]T) are not in package scope.
	return g.compoundTypeFromKey(key)
}

// compoundTypeFromKey rebuilds unnamed map/slice/array/pointer types from
// TypeKey strings so MapOf(TypeFor[K](), TypeFor[V]()) can match a compiled
// descriptor even when the program never writes a Go value of map[K]V.
func (g *gen) compoundTypeFromKey(key string) types.Type {
	if key == "" {
		return nil
	}
	resolve := func(k string) types.Type {
		if t := builtinType(k); t != nil {
			return t
		}
		if k != key && (strings.HasPrefix(k, "*") || strings.HasPrefix(k, "[]") ||
			strings.HasPrefix(k, "map[") || strings.HasPrefix(k, "[")) {
			if t := g.compoundTypeFromKey(k); t != nil {
				return t
			}
		}
		if g != nil {
			if t := g.lookupType(k); t != nil {
				return t
			}
		}
		return nil
	}
	if strings.HasPrefix(key, "*") {
		if elem := resolve(strings.TrimPrefix(key, "*")); elem != nil {
			return types.NewPointer(elem)
		}
		return nil
	}
	if strings.HasPrefix(key, "[]") {
		if elem := resolve(key[2:]); elem != nil {
			return types.NewSlice(elem)
		}
		return nil
	}
	if strings.HasPrefix(key, "map[") {
		depth := 0
		for i := 4; i < len(key); i++ {
			switch key[i] {
			case '[':
				depth++
			case ']':
				if depth == 0 {
					kt := resolve(key[4:i])
					vt := resolve(key[i+1:])
					if kt != nil && vt != nil {
						return types.NewMap(kt, vt)
					}
					return nil
				}
				depth--
			}
		}
		return nil
	}
	if strings.HasPrefix(key, "[") {
		i := strings.IndexByte(key, ']')
		if i > 1 {
			n, err := strconv.Atoi(key[1:i])
			if err == nil && n >= 0 {
				if elem := resolve(key[i+1:]); elem != nil {
					return types.NewArray(elem, int64(n))
				}
			}
		}
	}
	return nil
}

func (g *gen) lookupIface(key string) *types.Interface {
	t := g.lookupType(key)
	if t == nil {
		if key == "error" {
			return errorInterface()
		}
		return nil
	}
	u := t.Underlying()
	if i, ok := u.(*types.Interface); ok {
		return i
	}
	return nil
}

func (g *gen) emitAll() error {
	// Rebuild field-meta tables each Populate (entries keyed by type id).
	g.fieldNameEntries = g.fieldNameEntries[:0]
	g.fieldTagEntries = g.fieldTagEntries[:0]
	g.fieldTypeEntries = g.fieldTypeEntries[:0]
	if g.mod.StructFieldGoKeys == nil {
		g.mod.StructFieldGoKeys = map[string][]string{}
	}
	// Assign dense ids and fill kind/name; extras may discover more types.
	for {
		keys := make([]string, 0, len(g.types))
		for k := range g.types {
			keys = append(keys, k)
		}
		sortStrings(keys)
		before := len(keys)
		// Adopt ids from already-emitted $go.type.* globals before minting
		// new ones so re-Populate cannot collide with frozen descriptors.
		for _, k := range keys {
			tr := g.types[k]
			if !tr.descOK || tr.id >= 0 {
				continue
			}
			if eg := g.mod.LookupGlobal(tr.global); eg != nil {
				if id, ok := typeGlobalID(eg); ok {
					tr.id = id
					if id >= g.nextID {
						g.nextID = id + 1
					}
				}
			}
		}
		for _, k := range keys {
			tr := g.types[k]
			if !tr.descOK {
				continue
			}
			if tr.id < 0 {
				tr.id = g.nextID
				g.nextID++
			}
			if tr.goType != nil {
				tr.kind = kindOf(tr.goType)
				if n, ok := types.Unalias(tr.goType).(*types.Named); ok {
					tr.name = n.Obj().Name()
				} else {
					tr.name = tr.goType.String()
				}
				tr.comparable = types.Comparable(tr.goType)
			} else if tr.kind == 0 {
				tr.kind, tr.name, tr.comparable = kindFromKey(k)
			}
		}
		// Discover extras' dependent types without emitting globals yet.
		for _, k := range keys {
			tr := g.types[k]
			if !tr.descOK {
				continue
			}
			g.discoverExtraDeps(tr)
		}
		// Array elems found late still need []Elem for reflect.Slice.
		g.ensureArraySliceElems()
		if len(g.types) == before {
			break
		}
	}
	keys := make([]string, 0, len(g.types))
	for k := range g.types {
		keys = append(keys, k)
	}
	sortStrings(keys)
	eqNeeded := g.structArrayEqNeeded()
	for _, k := range keys {
		tr := g.types[k]
		if tr == nil || !tr.descOK {
			continue
		}
		if err := g.emitTypeGlobal(tr); err != nil {
			return err
		}
		// Struct/array $go.eq.* are emitted only when dispatchEq / nested
		// field compare needs them (see eqNeeded). Scalars stay eager so
		// direct $go.eq.* from lowering always resolve.
		if tr.kind == KindStruct || tr.kind == KindArray {
			if !eqNeeded[tr.key] {
				continue
			}
		}
		if err := g.emitEqualFunc(tr); err != nil {
			return err
		}
	}
	// Re-Populate skips emitTypeExtra for existing globals; still rebuild
	// field-meta tables so shared walkers see every struct.
	g.recordAllStructFieldMeta()
	// Map keys that are fat *T (or structs/arrays containing them) need
	// $go.fatPtrEq so iface.eq / field eq match concrete pointer ==.
	g.ensureFatPtrEqForMapKeys()
	if err := g.fillReflectHelpers(); err != nil {
		return err
	}
	if err := g.emitDispatchEq(eqNeeded); err != nil {
		return err
	}
	// Group itabs by iface for Wasm type; also emit itabtypes for ifaces that
	// are only called (OpIfaceCall) without a concrete make.
	ifaceMethods := map[string][]*types.Func{}
	for _, it := range g.itabs {
		if it.iface == nil && it.ifaceKey == "error" {
			it.iface = errorInterface()
		}
		if it.iface == nil {
			// Empty interface: type-only itab.
			it.typeName = "$go.itab"
			continue
		}
		n := it.iface.NumMethods()
		ms := make([]*types.Func, n)
		for i := 0; i < n; i++ {
			ms[i] = it.iface.Method(i)
		}
		ifaceMethods[it.ifaceKey] = g.filterIfaceMethods(ms)
		it.typeName = "$go.itabtype." + sanitize(it.ifaceKey)
	}
	for ifaceKey := range g.ifaces {
		if _, ok := ifaceMethods[ifaceKey]; ok {
			continue
		}
		iface := g.lookupIface(ifaceKey)
		if iface == nil && ifaceKey == "error" {
			iface = errorInterface()
		}
		if iface == nil || iface.Empty() {
			continue
		}
		n := iface.NumMethods()
		ms := make([]*types.Func, n)
		for i := 0; i < n; i++ {
			ms[i] = iface.Method(i)
		}
		ifaceMethods[ifaceKey] = g.filterIfaceMethods(ms)
	}
	ifaceKeys := make([]string, 0, len(ifaceMethods))
	for ifaceKey := range ifaceMethods {
		ifaceKeys = append(ifaceKeys, ifaceKey)
	}
	sortStrings(ifaceKeys)
	for _, ifaceKey := range ifaceKeys {
		if err := g.emitItabType(ifaceKey, ifaceMethods[ifaceKey]); err != nil {
			return err
		}
	}
	for _, name := range sortedItabKeys(g.itabs) {
		it := g.itabs[name]
		if err := g.emitItab(it); err != nil {
			return err
		}
	}
	// emitItab may add wrappers that OpIfaceCall through an embedded interface
	// (e.g. concrete embeds io.ByteWriter). Those itabtypes are not in
	// ifaceMethods above — emit them now before RuntimeOps expands the casts.
	if err := g.emitMissingItabTypes(); err != nil {
		return err
	}
	g.emitCyclicTypeFixups()
	return nil
}

// emitCyclicTypeFixups writes $go.desc.fixupCyclicTypes when type T []T
// descriptors need a post-init global.set (Wasm forbids self global.get in
// constant initializers).
func (g *gen) emitCyclicTypeFixups() {
	if len(g.cyclicFixups) == 0 {
		return
	}
	if g.mod.LookupFunc(FixupCyclicTypesFunc) != nil {
		return
	}
	body := &ir.Seq{}
	for _, fx := range g.cyclicFixups {
		body.Stmts = append(body.Stmts, &ir.ExprStmt{
			X: &ir.Instr{
				Op:     ir.OpGlobalSet,
				Global: fx.global,
				Args:   []ir.Expr{fx.init},
			},
		})
	}
	body.Stmts = append(body.Stmts, &ir.Return{})
	g.mod.Funcs = append(g.mod.Funcs, &ir.Func{
		Name: FixupCyclicTypesFunc,
		Body: body,
	})
}

// emitMissingItabTypes declares any $go.itabtype.* referenced by OpIfaceCall
// that emitItabType has not yet produced (promoted embedded-iface wrappers).
// Without this, IR verify fails with "ref.cast to unknown type".
func (g *gen) emitMissingItabTypes() error {
	// ifaceKeys from OpIfaceCall.Global (unsanitized TypeKey).
	needed := map[string]bool{}
	// Sanitized suffixes from Type2 / casts when Global is absent.
	neededSan := map[string]bool{}
	for _, f := range g.mod.Funcs {
		if f == nil || f.Body == nil {
			continue
		}
		walkRegion(f.Body, func(e ir.Expr) {
			in, ok := e.(*ir.Instr)
			if !ok {
				return
			}
			if in.Op == ir.OpIfaceCall && in.Global != "" {
				needed[in.Global] = true
				return
			}
			var named string
			if in.Op == ir.OpIfaceCall {
				if r, ok := in.Type2.(*ir.Ref); ok {
					named = r.Named
				}
			}
			if in.Op == ir.OpRefCast {
				if r, ok := in.Type.(*ir.Ref); ok {
					named = r.Named
				}
			}
			const p = "$go.itabtype."
			if strings.HasPrefix(named, p) {
				neededSan[strings.TrimPrefix(named, p)] = true
			}
		})
	}
	emit := func(ifaceKey string, iface *types.Interface) error {
		if iface == nil || iface.Empty() {
			return nil
		}
		if g.mod.LookupType("$go.itabtype."+sanitize(ifaceKey)) != nil {
			return nil
		}
		n := iface.NumMethods()
		ms := make([]*types.Func, n)
		for i := 0; i < n; i++ {
			ms[i] = iface.Method(i)
		}
		return g.emitItabType(ifaceKey, g.filterIfaceMethods(ms))
	}
	neededKeys := make([]string, 0, len(needed))
	for ifaceKey := range needed {
		neededKeys = append(neededKeys, ifaceKey)
	}
	sortStrings(neededKeys)
	for _, ifaceKey := range neededKeys {
		iface := g.lookupIface(ifaceKey)
		if iface == nil && ifaceKey == "error" {
			iface = errorInterface()
		}
		if err := emit(ifaceKey, iface); err != nil {
			return err
		}
	}
	sanKeys := make([]string, 0, len(neededSan))
	for san := range neededSan {
		sanKeys = append(sanKeys, san)
	}
	sortStrings(sanKeys)
	for _, san := range sanKeys {
		if g.mod.LookupType("$go.itabtype."+san) != nil {
			continue
		}
		ifaceKey := strings.ReplaceAll(san, "_", ".")
		iface := g.lookupIface(ifaceKey)
		if iface == nil {
			iface = g.findIfaceBySanitized(san)
			if iface != nil {
				ifaceKey = TypeKey(iface)
			}
		}
		if err := emit(ifaceKey, iface); err != nil {
			return err
		}
	}
	return nil
}

// findIfaceBySanitized finds a named interface whose Sanitize(TypeKey) matches.
func (g *gen) findIfaceBySanitized(san string) *types.Interface {
	if g.prog == nil {
		return nil
	}
	for _, pkg := range g.prog.Packages {
		if pkg == nil || pkg.Types == nil {
			continue
		}
		scope := pkg.Types.Scope()
		for _, name := range scope.Names() {
			obj := scope.Lookup(name)
			tn, ok := obj.(*types.TypeName)
			if !ok || tn.Type() == nil {
				continue
			}
			if sanitize(TypeKey(tn.Type())) != san {
				continue
			}
			if iface, ok := tn.Type().Underlying().(*types.Interface); ok {
				return iface
			}
		}
	}
	return nil
}

func (g *gen) emitTypeGlobal(tr *typeRec) error {
	if g.mod.LookupGlobal(tr.global) != nil {
		return nil
	}
	if g.emitting[tr.global] {
		// Cycle: reserve a placeholder so callers can global.get us, then
		// return. The outermost frame fills Init once extras are ready.
		g.mod.Globals = append(g.mod.Globals, g.typeGlobalStub(tr))
		return nil
	}
	if g.emitting == nil {
		g.emitting = map[string]bool{}
	}
	g.emitting[tr.global] = true
	defer delete(g.emitting, tr.global)

	// Slice/map/pointer extras embed global.get of element descriptors in their
	// init, so those deps must appear earlier in the globals list.
	switch tr.kind {
	case KindSlice, KindArray, KindPointer:
		// Skip self elem (type T []T) — Wasm forbids self global.get in init;
		// emitSliceExtra uses cyclicSliceElemStandIn instead.
		if ek, _ := g.elemOf(tr); ek != "" && ek != tr.key {
			if dep := g.types[ek]; dep != nil {
				if err := g.emitTypeGlobal(dep); err != nil {
					return err
				}
			}
		}
	case KindMap:
		if tr.goType != nil {
			if m, ok := tr.goType.Underlying().(*types.Map); ok {
				for _, t := range []types.Type{m.Key(), m.Elem()} {
					if dep := g.types[TypeKey(t)]; dep != nil {
						if err := g.emitTypeGlobal(dep); err != nil {
							return err
						}
					}
				}
			}
		}
	case KindFunc:
		// Param/result descriptors must exist before emitParamTypeFunc's
		// global.get (typeparam/issue48645b: func(int) bool → $go.type.int).
		if tr.goType != nil {
			if sig, ok := tr.goType.Underlying().(*types.Signature); ok {
				var deps []types.Type
				if sig.Params() != nil {
					for i := 0; i < sig.Params().Len(); i++ {
						deps = append(deps, sig.Params().At(i).Type())
					}
				}
				if sig.Results() != nil {
					for i := 0; i < sig.Results().Len(); i++ {
						deps = append(deps, sig.Results().At(i).Type())
					}
				}
				for _, t := range deps {
					if dep := g.types[TypeKey(t)]; dep != nil {
						if err := g.emitTypeGlobal(dep); err != nil {
							return err
						}
					}
				}
			}
		}
	}
	// Keep $go.type at 4 fields (empty_main size budget). Heavy metadata in $extra.
	// Extra structs subtype $go.object — pass them directly (no ref.cast: Wasm
	// constant initializers disallow cast).
	extra := g.emitTypeExtra(tr)
	init := &ir.Instr{
		Op:   ir.OpStructNew,
		Type: &ir.Ref{Named: "$go.type"},
		Args: []ir.Expr{
			&ir.Const{Op: ir.OpI32Const, I64: int64(tr.id)},
			&ir.Const{Op: ir.OpI32Const, I64: int64(tr.kind)},
			g.nameExpr(tr),
			extra,
		},
	}
	if existing := g.mod.LookupGlobal(tr.global); existing != nil {
		// Placeholder reserved by a cyclic re-entry — fill real init.
		existing.Init = init
		return nil
	}
	g.mod.Globals = append(g.mod.Globals, &ir.Global{
		Name: tr.global,
		Typ:  &ir.Ref{Named: "$go.type"},
		Mut:  false,
		Init: init,
	})
	return nil
}

func (g *gen) typeGlobalStub(tr *typeRec) *ir.Global {
	return &ir.Global{
		Name: tr.global,
		Typ:  &ir.Ref{Named: "$go.type"},
		Mut:  false,
		Init: &ir.Instr{
			Op:   ir.OpStructNew,
			Type: &ir.Ref{Named: "$go.type"},
			Args: []ir.Expr{
				&ir.Const{Op: ir.OpI32Const, I64: int64(tr.id)},
				&ir.Const{Op: ir.OpI32Const, I64: int64(tr.kind)},
				&ir.Instr{Op: ir.OpRefNull, Type: &ir.Ref{Null: true, Named: "$go.string"}},
				&ir.Instr{Op: ir.OpRefNull, Type: &ir.Ref{Null: true, Named: "$go.object"}},
			},
		},
	}
}

// discoverExtraDeps registers type keys that extras will need, without emitting.
func (g *gen) discoverExtraDeps(tr *typeRec) {
	if tr.goType == nil {
		return
	}
	switch tr.kind {
	case KindStruct:
		st, _ := g.structShape(tr)
		if st == nil {
			return
		}
		// Include zero-size fields so reflect extras can describe [0]T / struct{}.
		for i := 0; i < st.NumFields(); i++ {
			f := st.Field(i)
			fk := TypeKey(f.Type())
			g.needTypeKey(fk)
			if t := g.types[fk]; t != nil && t.goType == nil {
				t.goType = f.Type()
			}
		}
	case KindSlice, KindArray, KindPointer:
		ek, et := g.elemOf(tr)
		if ek != "" {
			g.needTypeKey(ek)
			if t := g.types[ek]; t != nil && t.goType == nil {
				t.goType = et
			}
		}
	case KindMap:
		if m, ok := tr.goType.Underlying().(*types.Map); ok {
			kk, ek := TypeKey(m.Key()), TypeKey(m.Elem())
			g.needTypeKey(kk)
			g.needTypeKey(ek)
			if t := g.types[kk]; t != nil && t.goType == nil {
				t.goType = m.Key()
			}
			if t := g.types[ek]; t != nil && t.goType == nil {
				t.goType = m.Elem()
			}
		}
	case KindFunc:
		// Only pull param/result descriptors into the universe when NumIn/In
		// are actually used; otherwise fmt hello grows for unused func types.
		if !g.needsFuncParamAPI() {
			return
		}
		if sig, ok := tr.goType.Underlying().(*types.Signature); ok {
			if sig.Params() != nil {
				for i := 0; i < sig.Params().Len(); i++ {
					pt := sig.Params().At(i).Type()
					fk := TypeKey(pt)
					g.needTypeKey(fk)
					if t := g.types[fk]; t != nil && t.goType == nil {
						t.goType = pt
					}
				}
			}
			if sig.Results() != nil {
				for i := 0; i < sig.Results().Len(); i++ {
					rt := sig.Results().At(i).Type()
					fk := TypeKey(rt)
					g.needTypeKey(fk)
					if t := g.types[fk]; t != nil && t.goType == nil {
						t.goType = rt
					}
				}
			}
		}
	}
}

func (g *gen) emitEqualFunc(tr *typeRec) error {
	name := "$go.eq." + sanitize(tr.key)
	if g.equals[name] || g.mod.LookupFunc(name) != nil {
		return nil
	}
	g.equals[name] = true
	a := &ir.Var{Name: "a", Typ: &ir.Ref{Null: true, Heap: ir.HeapAny}}
	b := &ir.Var{Name: "b", Typ: &ir.Ref{Null: true, Heap: ir.HeapAny}}
	var body ir.Region
	if !tr.comparable {
		body = &ir.Seq{Stmts: []ir.Stmt{
			&ir.ExprStmt{X: &ir.Instr{Op: ir.OpCall, Func: "runtime.panicUncomparable"}},
			&ir.Unreachable{},
		}}
	} else {
		// Pointer / ref identity, boxed scalar compare, or struct field-wise.
		switch tr.kind {
		case KindInt, KindInt8, KindInt16, KindInt32, KindUint, KindUint8, KindUint16, KindUint32, KindUintptr, KindBool:
			body = g.boxEqualBody("$go.box.i32", ir.TypeI32, a, b)
		case KindInt64, KindUint64:
			body = g.boxEqualBody("$go.box.i64", ir.TypeI64, a, b)
		case KindFloat32:
			body = g.boxEqualBody("$go.box.f32", ir.TypeF32, a, b)
		case KindFloat64:
			body = g.boxEqualBody("$go.box.f64", ir.TypeF64, a, b)
		case KindString:
			body = g.stringEqualBody(a, b)
		case KindStruct:
			body = g.structEqualBody(tr, a, b)
		case KindArray:
			body = g.arrayEqualBody(tr, a, b)
		default:
			// Pointers, chans, interfaces, unsafe.Pointer: identity on the
			// data word. Fat *T content equality is $go.fatPtrEq, wired into
			// iface.eq when map/struct keys need it (ensureFatPtrEqFunc).
			eqT := &ir.Ref{Null: true, Heap: ir.HeapEq}
			ca := &ir.Instr{Op: ir.OpRefCast, Type: eqT, Args: []ir.Expr{&ir.Name{Raw: "a", Var: a}}}
			cb := &ir.Instr{Op: ir.OpRefCast, Type: eqT, Args: []ir.Expr{&ir.Name{Raw: "b", Var: b}}}
			body = &ir.Seq{Stmts: []ir.Stmt{
				&ir.Return{Results: []ir.Expr{&ir.Instr{
					Op:   ir.OpRefEq,
					Args: []ir.Expr{ca, cb},
				}}},
			}}
		}
	}
	g.mod.Funcs = append(g.mod.Funcs, &ir.Func{
		Name:    name,
		Params:  []*ir.Var{a, b},
		Results: []ir.Type{ir.TypeI32},
		Body:    body,
	})
	return nil
}

func (g *gen) boxEqualBody(box string, val ir.Type, a, b *ir.Var) ir.Region {
	ca := &ir.Instr{Op: ir.OpRefCast, Type: &ir.Ref{Named: box}, Args: []ir.Expr{&ir.Name{Raw: "a", Var: a}}}
	cb := &ir.Instr{Op: ir.OpRefCast, Type: &ir.Ref{Named: box}, Args: []ir.Expr{&ir.Name{Raw: "b", Var: b}}}
	va := &ir.Instr{Op: ir.OpStructGet, Type: &ir.Ref{Named: box}, Field: "v", Args: []ir.Expr{ca}}
	vb := &ir.Instr{Op: ir.OpStructGet, Type: &ir.Ref{Named: box}, Field: "v", Args: []ir.Expr{cb}}
	var eq ir.Op
	switch val {
	case ir.TypeI64:
		eq = ir.OpI64Eq
	case ir.TypeF32:
		eq = ir.OpF32Eq
	case ir.TypeF64:
		eq = ir.OpF64Eq
	default:
		eq = ir.OpI32Eq
	}
	return &ir.Seq{Stmts: []ir.Stmt{
		&ir.Return{Results: []ir.Expr{&ir.Instr{Op: eq, Args: []ir.Expr{va, vb}}}},
	}}
}

func (g *gen) stringEqualBody(a, b *ir.Var) ir.Region {
	// Content compare is iface.eq's stringDataEq → runtime.stringeq.
	// Descriptor equal for strings is identity (dispatchEq does not use KindString).
	eqT := &ir.Ref{Null: true, Heap: ir.HeapEq}
	ca := &ir.Instr{Op: ir.OpRefCast, Type: eqT, Args: []ir.Expr{&ir.Name{Raw: "a", Var: a}}}
	cb := &ir.Instr{Op: ir.OpRefCast, Type: eqT, Args: []ir.Expr{&ir.Name{Raw: "b", Var: b}}}
	return &ir.Seq{Stmts: []ir.Stmt{
		&ir.Return{Results: []ir.Expr{&ir.Instr{Op: ir.OpRefEq, Args: []ir.Expr{ca, cb}}}},
	}}
}

func (g *gen) hasIfaceEq() bool {
	var found bool
	var walkExpr func(ir.Expr)
	var walkRegion func(ir.Region)
	walkExpr = func(e ir.Expr) {
		if found || e == nil {
			return
		}
		in, ok := e.(*ir.Instr)
		if !ok {
			return
		}
		if (in.Op == ir.OpConv && in.Str == "iface.eq") ||
			(in.Op == ir.OpCall && in.Func == "$go.dispatchEq") {
			found = true
			return
		}
		for _, a := range in.Args {
			walkExpr(a)
		}
	}
	walkRegion = func(r ir.Region) {
		if found || r == nil {
			return
		}
		switch r := r.(type) {
		case *ir.Seq:
			for _, s := range r.Stmts {
				switch s := s.(type) {
				case *ir.ExprStmt:
					walkExpr(s.X)
				case *ir.Assign:
					walkExpr(s.Rhs)
				case *ir.Return:
					for _, e := range s.Results {
						walkExpr(e)
					}
				case *ir.Br:
					walkExpr(s.Cond)
				case ir.Region:
					walkRegion(s)
				}
			}
		case *ir.Block:
			walkRegion(r.Body)
		case *ir.Loop:
			walkRegion(r.Body)
		case *ir.If:
			walkExpr(r.Cond)
			walkRegion(r.Then)
			walkRegion(r.Else)
		case *ir.Switch:
			walkExpr(r.Tag)
			for _, c := range r.Cases {
				walkRegion(c.Body)
			}
			walkRegion(r.Default)
		case *ir.Try:
			walkRegion(r.Body)
			walkRegion(r.Handler)
		case *ir.Dispatch:
			for _, arm := range r.Arms {
				walkRegion(arm)
			}
		}
	}
	for _, f := range g.mod.Funcs {
		if f != nil {
			walkRegion(f.Body)
		}
		if found {
			break
		}
	}
	return found
}

// structArrayEqNeeded returns type keys whose $go.eq.* must stay live for
// iface.eq / map-key compare. Emitting dispatchEq for every descOK struct
// (io.teeReader, fmt.pp, …) kept ~9 KiB of unused eq helpers in fmt-float.
func (g *gen) structArrayEqNeeded() map[string]bool {
	need := map[string]bool{}
	var mark func(string)
	mark = func(key string) {
		if key == "" || need[key] {
			return
		}
		tr := g.types[key]
		if tr == nil || (tr.kind != KindStruct && tr.kind != KindArray) {
			return
		}
		need[key] = true
		// Nested field/elem compares call $go.eq.* of constituents.
		if tr.goType == nil {
			return
		}
		switch u := tr.goType.Underlying().(type) {
		case *types.Struct:
			for i := 0; i < u.NumFields(); i++ {
				f := u.Field(i)
				if f.Name() == "_" || isZeroSizeType(f.Type()) {
					continue
				}
				mark(TypeKey(f.Type()))
			}
		case *types.Array:
			mark(TypeKey(u.Elem()))
		}
	}
	// Boxed concretes that can appear as iface.eq dynamic types.
	for key := range g.liveAnyConcretes {
		mark(key)
	}
	// Map keys compared via iface.eq / $go.eq.*.
	for _, tr := range g.types {
		if tr == nil || tr.kind != KindMap || tr.goType == nil {
			continue
		}
		if m, ok := tr.goType.Underlying().(*types.Map); ok {
			mark(TypeKey(m.Key()))
		}
	}
	// Direct $go.eq.* calls already in the IR (struct/array == from lowering).
	sanToKey := map[string]string{}
	for k := range g.types {
		sanToKey[sanitize(k)] = k
	}
	var walkExpr func(ir.Expr)
	var walkRegion func(ir.Region)
	walkExpr = func(e ir.Expr) {
		in, ok := e.(*ir.Instr)
		if !ok {
			return
		}
		if in.Op == ir.OpCall && strings.HasPrefix(in.Func, "$go.eq.") {
			if k := sanToKey[strings.TrimPrefix(in.Func, "$go.eq.")]; k != "" {
				mark(k)
			}
		}
		for _, a := range in.Args {
			walkExpr(a)
		}
	}
	walkRegion = func(r ir.Region) {
		if r == nil {
			return
		}
		switch r := r.(type) {
		case *ir.Seq:
			for _, s := range r.Stmts {
				switch s := s.(type) {
				case *ir.ExprStmt:
					walkExpr(s.X)
				case *ir.Assign:
					walkExpr(s.Rhs)
				case *ir.Return:
					for _, e := range s.Results {
						walkExpr(e)
					}
				case *ir.Br:
					walkExpr(s.Cond)
					for _, e := range s.Args {
						walkExpr(e)
					}
				case ir.Region:
					walkRegion(s)
				}
			}
		case *ir.Block:
			walkRegion(r.Body)
		case *ir.Loop:
			walkRegion(r.Body)
		case *ir.If:
			walkExpr(r.Cond)
			walkRegion(r.Then)
			walkRegion(r.Else)
		case *ir.Switch:
			walkExpr(r.Tag)
			for _, c := range r.Cases {
				walkRegion(c.Body)
			}
			walkRegion(r.Default)
		case *ir.Try:
			walkRegion(r.Body)
			walkRegion(r.Handler)
		case *ir.Dispatch:
			for _, arm := range r.Arms {
				walkRegion(arm)
			}
		}
	}
	for _, f := range g.mod.Funcs {
		if f != nil {
			walkRegion(f.Body)
		}
	}
	return need
}

// emitDispatchEq builds $go.dispatchEq(id, a, b) → call $go.eq.* by dense id.
// iface.eq uses this for KindStruct so $go.type stays 4 fields (size budget).
// Only types in need get arms — keeps unused descriptor structs out of the
// call graph so DCE can drop their $go.eq.* bodies.
func (g *gen) emitDispatchEq(need map[string]bool) error {
	if g.mod.LookupFunc("$go.dispatchEq") != nil {
		return nil
	}
	// RuntimeOps expands iface.eq before a later Populate can grow `need`.
	// If iface.eq is already present (or still an OpConv), emit at least a
	// stub so the expansion wires to dispatchEq instead of ref.eq fallback.
	if len(need) == 0 && !g.hasIfaceEq() {
		return nil
	}
	if len(need) == 0 {
		id := &ir.Var{Name: "id", Typ: ir.TypeI32}
		a := &ir.Var{Name: "a", Typ: &ir.Ref{Null: true, Heap: ir.HeapAny}}
		b := &ir.Var{Name: "b", Typ: &ir.Ref{Null: true, Heap: ir.HeapAny}}
		g.mod.Funcs = append(g.mod.Funcs, &ir.Func{
			Name:    "$go.dispatchEq",
			Params:  []*ir.Var{id, a, b},
			Results: []ir.Type{ir.TypeI32},
			Body: &ir.Seq{Stmts: []ir.Stmt{
				&ir.Return{Results: []ir.Expr{&ir.Const{Op: ir.OpI32Const, I64: 0}}},
			}},
		})
		return nil
	}
	id := &ir.Var{Name: "id", Typ: ir.TypeI32}
	a := &ir.Var{Name: "a", Typ: &ir.Ref{Null: true, Heap: ir.HeapAny}}
	b := &ir.Var{Name: "b", Typ: &ir.Ref{Null: true, Heap: ir.HeapAny}}
	keys := make([]string, 0, len(need))
	for k := range need {
		keys = append(keys, k)
	}
	sortStrings(keys)
	// if/else chain of returns; Unreachable after so codegen sees no fallthru.
	var chain ir.Stmt = &ir.Return{Results: []ir.Expr{&ir.Const{Op: ir.OpI32Const, I64: 0}}}
	for i := len(keys) - 1; i >= 0; i-- {
		tr := g.types[keys[i]]
		if tr == nil || (tr.kind != KindStruct && tr.kind != KindArray) {
			continue
		}
		eqName := "$go.eq." + sanitize(tr.key)
		if g.mod.LookupFunc(eqName) == nil {
			if err := g.emitEqualFunc(tr); err != nil {
				return err
			}
		}
		call := &ir.Instr{Op: ir.OpCall, Func: eqName, Args: []ir.Expr{
			&ir.Name{Raw: "a", Var: a}, &ir.Name{Raw: "b", Var: b},
		}}
		chain = &ir.If{
			Cond: &ir.Instr{Op: ir.OpI32Eq, Args: []ir.Expr{
				&ir.Name{Raw: "id", Var: id},
				&ir.Const{Op: ir.OpI32Const, I64: int64(tr.id)},
			}},
			Then: &ir.Seq{Stmts: []ir.Stmt{&ir.Return{Results: []ir.Expr{call}}}},
			Else: &ir.Seq{Stmts: []ir.Stmt{chain}},
		}
	}
	g.mod.Funcs = append(g.mod.Funcs, &ir.Func{
		Name:    "$go.dispatchEq",
		Params:  []*ir.Var{id, a, b},
		Results: []ir.Type{ir.TypeI32},
		Body:    &ir.Seq{Stmts: []ir.Stmt{chain, &ir.Unreachable{}}},
	})
	return nil
}

// structEqualBody compares named/anon struct fields (Go ==). Empty structs are equal.
func (g *gen) structEqualBody(tr *typeRec, a, b *ir.Var) ir.Region {
	wasmName := ""
	var st *types.Struct
	if tr.goType != nil {
		t := types.Unalias(tr.goType)
		if n, ok := t.(*types.Named); ok {
			wasmName = structName(n)
			st, _ = n.Underlying().(*types.Struct)
		} else if s, ok := t.(*types.Struct); ok {
			st = s
			wasmName = anonStructWasmName(s)
		}
	}
	// Runtime structs alias to $go.g / $go.hmap / … with field layouts that
	// may not match go/types names; identity is enough (they are not map keys).
	if tr.goType != nil {
		if n, ok := types.Unalias(tr.goType).(*types.Named); ok {
			if runtimeStructAliasName(n) != "" {
				st = nil
				wasmName = ""
			}
		}
	}
	if st == nil || wasmName == "" || g.mod.LookupType(wasmName) == nil {
		// Fall back to identity if we lack a concrete Wasm struct shape.
		eqT := &ir.Ref{Null: true, Heap: ir.HeapEq}
		ca := &ir.Instr{Op: ir.OpRefCast, Type: eqT, Args: []ir.Expr{&ir.Name{Raw: "a", Var: a}}}
		cb := &ir.Instr{Op: ir.OpRefCast, Type: eqT, Args: []ir.Expr{&ir.Name{Raw: "b", Var: b}}}
		return &ir.Seq{Stmts: []ir.Stmt{
			&ir.Return{Results: []ir.Expr{&ir.Instr{Op: ir.OpRefEq, Args: []ir.Expr{ca, cb}}}},
		}}
	}
	sty := &ir.Ref{Named: wasmName}
	sa := &ir.Var{Name: "sa", Typ: sty}
	sb := &ir.Var{Name: "sb", Typ: sty}
	seq := &ir.Seq{Stmts: []ir.Stmt{
		&ir.VarDef{Var: sa}, &ir.VarDef{Var: sb},
		&ir.Assign{Lhs: []ir.Dest{{Name: "sa", Var: sa}}, Rhs: &ir.Instr{Op: ir.OpRefCast, Type: sty, Args: []ir.Expr{&ir.Name{Raw: "a", Var: a}}}},
		&ir.Assign{Lhs: []ir.Dest{{Name: "sb", Var: sb}}, Rhs: &ir.Instr{Op: ir.OpRefCast, Type: sty, Args: []ir.Expr{&ir.Name{Raw: "b", Var: b}}}},
	}}
	// Short-circuit left-to-right (issue8606): if an early field differs, do
	// not evaluate later fields (which may panic on incomparable concretes
	// boxed in interface{}).
	for i := 0; i < st.NumFields(); i++ {
		f := st.Field(i)
		// Blank fields are ignored by Go == (blank.go T/U via unsafe).
		if f.Name() == "_" || isZeroSizeType(f.Type()) {
			continue
		}
		fa := &ir.Instr{Op: ir.OpStructGet, Type: sty, Field: f.Name(), Args: []ir.Expr{&ir.Name{Raw: "sa", Var: sa}}}
		fb := &ir.Instr{Op: ir.OpStructGet, Type: sty, Field: f.Name(), Args: []ir.Expr{&ir.Name{Raw: "sb", Var: sb}}}
		fieldEq := g.fieldEqExpr(f.Type(), fa, fb)
		seq.Stmts = append(seq.Stmts, &ir.If{
			Cond: &ir.Instr{Op: ir.OpI32Eqz, Args: []ir.Expr{fieldEq}},
			Then: &ir.Seq{Stmts: []ir.Stmt{
				&ir.Return{Results: []ir.Expr{&ir.Const{Op: ir.OpI32Const, I64: 0}}},
			}},
		})
	}
	seq.Stmts = append(seq.Stmts, &ir.Return{Results: []ir.Expr{&ir.Const{Op: ir.OpI32Const, I64: 1}}})
	return seq
}

// arrayEqualBody compares [N]T element-wise (Go ==). Zero-length arrays are equal.
func (g *gen) arrayEqualBody(tr *typeRec, a, b *ir.Var) ir.Region {
	arrName := g.arrayIRName(tr)
	var arr *types.Array
	if tr.goType != nil {
		arr, _ = tr.goType.Underlying().(*types.Array)
	}
	if arr == nil || arrName == "" {
		eqT := &ir.Ref{Null: true, Heap: ir.HeapEq}
		ca := &ir.Instr{Op: ir.OpRefCast, Type: eqT, Args: []ir.Expr{&ir.Name{Raw: "a", Var: a}}}
		cb := &ir.Instr{Op: ir.OpRefCast, Type: eqT, Args: []ir.Expr{&ir.Name{Raw: "b", Var: b}}}
		return &ir.Seq{Stmts: []ir.Stmt{
			&ir.Return{Results: []ir.Expr{&ir.Instr{Op: ir.OpRefEq, Args: []ir.Expr{ca, cb}}}},
		}}
	}
	if arr.Len() == 0 {
		return &ir.Seq{Stmts: []ir.Stmt{
			&ir.Return{Results: []ir.Expr{&ir.Const{Op: ir.OpI32Const, I64: 1}}},
		}}
	}
	// Map-miss / unset array values are often ref.null (same IR type for all
	// [N]T). Treat null as a zero array of length N so == matches Go.
	aty := &ir.Ref{Named: arrName}
	atyNull := &ir.Ref{Named: arrName, Null: true}
	sa := &ir.Var{Name: "sa", Typ: atyNull}
	sb := &ir.Var{Name: "sb", Typ: atyNull}
	iv := &ir.Var{Name: "i", Typ: ir.TypeI32}
	getOp := ir.OpArrayGet
	switch arrName {
	case "$go.bytes", "$go.i16s":
		getOp = ir.OpArrayGetU
	}
	suf := sanitize(tr.key)
	doneL := "eqarr_" + suf + "_done"
	contL := "eqarr_" + suf + "_cont"
	n := arr.Len()
	elem := arr.Elem()
	ea := &ir.Instr{Op: getOp, Type: aty, Args: []ir.Expr{
		&ir.Name{Raw: "sa", Var: sa}, &ir.Name{Raw: "i", Var: iv},
	}}
	eb := &ir.Instr{Op: getOp, Type: aty, Args: []ir.Expr{
		&ir.Name{Raw: "sb", Var: sb}, &ir.Name{Raw: "i", Var: iv},
	}}
	elemEq := g.fieldEqExpr(elem, ea, eb)
	mkZeroArr := func() ir.Expr {
		if z := g.zeroValueExpr(tr); z != nil {
			return z
		}
		// Fallback: defaultable elems only (iface/numeric).
		return &ir.Instr{
			Op:   ir.OpArrayNewDefault,
			Type: aty,
			Args: []ir.Expr{&ir.Const{Op: ir.OpI32Const, I64: n}},
		}
	}
	return &ir.Seq{Stmts: []ir.Stmt{
		&ir.VarDef{Var: sa}, &ir.VarDef{Var: sb}, &ir.VarDef{Var: iv},
		&ir.Assign{Lhs: []ir.Dest{{Name: "sa", Var: sa}}, Rhs: &ir.Instr{
			Op: ir.OpRefCast, Type: atyNull, Args: []ir.Expr{&ir.Name{Raw: "a", Var: a}},
		}},
		&ir.Assign{Lhs: []ir.Dest{{Name: "sb", Var: sb}}, Rhs: &ir.Instr{
			Op: ir.OpRefCast, Type: atyNull, Args: []ir.Expr{&ir.Name{Raw: "b", Var: b}},
		}},
		&ir.If{
			Cond: &ir.Instr{Op: ir.OpI32And, Args: []ir.Expr{
				&ir.Instr{Op: ir.OpRefIsNull, Args: []ir.Expr{&ir.Name{Raw: "sa", Var: sa}}},
				&ir.Instr{Op: ir.OpRefIsNull, Args: []ir.Expr{&ir.Name{Raw: "sb", Var: sb}}},
			}},
			Then: &ir.Seq{Stmts: []ir.Stmt{
				&ir.Return{Results: []ir.Expr{&ir.Const{Op: ir.OpI32Const, I64: 1}}},
			}},
		},
		&ir.If{
			Cond: &ir.Instr{Op: ir.OpRefIsNull, Args: []ir.Expr{&ir.Name{Raw: "sa", Var: sa}}},
			Then: &ir.Seq{Stmts: []ir.Stmt{
				&ir.Assign{Lhs: []ir.Dest{{Name: "sa", Var: sa}}, Rhs: mkZeroArr()},
			}},
		},
		&ir.If{
			Cond: &ir.Instr{Op: ir.OpRefIsNull, Args: []ir.Expr{&ir.Name{Raw: "sb", Var: sb}}},
			Then: &ir.Seq{Stmts: []ir.Stmt{
				&ir.Assign{Lhs: []ir.Dest{{Name: "sb", Var: sb}}, Rhs: mkZeroArr()},
			}},
		},
		&ir.Assign{Lhs: []ir.Dest{{Name: "i", Var: iv}}, Rhs: &ir.Const{Op: ir.OpI32Const, I64: 0}},
		&ir.Block{
			Name: doneL,
			Body: &ir.Loop{
				Name: contL,
				Body: &ir.Seq{Stmts: []ir.Stmt{
					&ir.If{
						Cond: &ir.Instr{Op: ir.OpI32GeU, Args: []ir.Expr{
							&ir.Name{Raw: "i", Var: iv},
							&ir.Const{Op: ir.OpI32Const, I64: n},
						}},
						Then: &ir.Seq{Stmts: []ir.Stmt{
							&ir.Return{Results: []ir.Expr{&ir.Const{Op: ir.OpI32Const, I64: 1}}},
						}},
					},
					&ir.If{
						Cond: &ir.Instr{Op: ir.OpI32Eqz, Args: []ir.Expr{elemEq}},
						Then: &ir.Seq{Stmts: []ir.Stmt{
							&ir.Return{Results: []ir.Expr{&ir.Const{Op: ir.OpI32Const, I64: 0}}},
						}},
					},
					&ir.Assign{Lhs: []ir.Dest{{Name: "i", Var: iv}}, Rhs: &ir.Instr{
						Op: ir.OpI32Add, Args: []ir.Expr{
							&ir.Name{Raw: "i", Var: iv},
							&ir.Const{Op: ir.OpI32Const, I64: 1},
						},
					}},
					&ir.Br{Label: contL},
				}},
			},
		},
		&ir.Unreachable{},
	}}
}

func anonStructWasmName(t *types.Struct) string {
	var b strings.Builder
	b.WriteString("$go.struct.anon")
	for i := 0; i < t.NumFields(); i++ {
		f := t.Field(i)
		b.WriteByte('.')
		b.WriteString(f.Name())
		b.WriteByte('.')
		b.WriteString(strings.ReplaceAll(f.Type().String(), " ", "_"))
	}
	return b.String()
}

func (g *gen) fieldEqExpr(ft types.Type, a, b ir.Expr) ir.Expr {
	ft = types.Unalias(ft)
	switch u := ft.(type) {
	case *types.Basic:
		switch u.Kind() {
		case types.Float32:
			return &ir.Instr{Op: ir.OpF32Eq, Args: []ir.Expr{a, b}}
		case types.Float64:
			return &ir.Instr{Op: ir.OpF64Eq, Args: []ir.Expr{a, b}}
		case types.Int64, types.Uint64:
			return &ir.Instr{Op: ir.OpI64Eq, Args: []ir.Expr{a, b}}
		case types.String:
			return &ir.Instr{Op: ir.OpCall, Func: "runtime.stringeq", Args: []ir.Expr{a, b}}
		case types.Complex64, types.Complex128, types.UntypedComplex:
			// complex is a Wasm GC struct ref — compare real/imag, not object identity.
			name := "$go.complex128"
			feq := ir.OpF64Eq
			if u.Kind() == types.Complex64 {
				name, feq = "$go.complex64", ir.OpF32Eq
			}
			box := &ir.Ref{Named: name}
			are := &ir.Instr{Op: ir.OpStructGet, Type: box, Field: "real", Args: []ir.Expr{a}}
			aim := &ir.Instr{Op: ir.OpStructGet, Type: box, Field: "imag", Args: []ir.Expr{a}}
			bre := &ir.Instr{Op: ir.OpStructGet, Type: box, Field: "real", Args: []ir.Expr{b}}
			bim := &ir.Instr{Op: ir.OpStructGet, Type: box, Field: "imag", Args: []ir.Expr{b}}
			return &ir.Instr{Op: ir.OpI32And, Args: []ir.Expr{
				&ir.Instr{Op: feq, Args: []ir.Expr{are, bre}},
				&ir.Instr{Op: feq, Args: []ir.Expr{aim, bim}},
			}}
		case types.UnsafePointer:
			// anyref — reference identity, not i32.
			eqT := &ir.Ref{Null: true, Heap: ir.HeapEq}
			return &ir.Instr{Op: ir.OpRefEq, Args: []ir.Expr{
				&ir.Instr{Op: ir.OpRefCast, Type: eqT, Args: []ir.Expr{a}},
				&ir.Instr{Op: ir.OpRefCast, Type: eqT, Args: []ir.Expr{b}},
			}}
		default:
			return &ir.Instr{Op: ir.OpI32Eq, Args: []ir.Expr{a, b}}
		}
	case *types.Named:
		// syscall/js.Value is externref — not in the eqref hierarchy, so
		// ref.eq is illegal. Compare via host js.equal (Func embeds Value).
		if u.Obj() != nil && u.Obj().Pkg() != nil &&
			u.Obj().Pkg().Path() == "syscall/js" && u.Obj().Name() == "Value" {
			return &ir.Instr{Op: ir.OpCall, Func: "syscall.js.jsEqual", Args: []ir.Expr{a, b}}
		}
		switch u.Underlying().(type) {
		case *types.Struct, *types.Array:
			// Nested named struct/array values: field-/element-wise via that
			// type's equal (TypeKey of the Named, not the underlying).
			eqName := "$go.eq." + sanitize(TypeKey(u))
			anyT := &ir.Ref{Null: true, Heap: ir.HeapAny}
			return &ir.Instr{Op: ir.OpCall, Func: eqName, Args: []ir.Expr{
				&ir.Instr{Op: ir.OpRefCast, Type: anyT, Args: []ir.Expr{a}},
				&ir.Instr{Op: ir.OpRefCast, Type: anyT, Args: []ir.Expr{b}},
			}}
		}
		return g.fieldEqExpr(u.Underlying(), a, b)
	case *types.Array:
		// Nested [N]T: element-wise via that array type's equal.
		eqName := "$go.eq." + sanitize(TypeKey(u))
		anyT := &ir.Ref{Null: true, Heap: ir.HeapAny}
		return &ir.Instr{Op: ir.OpCall, Func: eqName, Args: []ir.Expr{
			&ir.Instr{Op: ir.OpRefCast, Type: anyT, Args: []ir.Expr{a}},
			&ir.Instr{Op: ir.OpRefCast, Type: anyT, Args: []ir.Expr{b}},
		}}
	case *types.Interface:
		// Interface values compare by type+data (iface.eq), not iface object identity.
		return &ir.Instr{Op: ir.OpConv, Type: ir.TypeI32, Str: "iface.eq", Args: []ir.Expr{a, b}}
	case *types.Pointer:
		if isObjectPointerApprox(u) {
			eqT := &ir.Ref{Null: true, Heap: ir.HeapEq}
			return &ir.Instr{Op: ir.OpRefEq, Args: []ir.Expr{
				&ir.Instr{Op: ir.OpRefCast, Type: eqT, Args: []ir.Expr{a}},
				&ir.Instr{Op: ir.OpRefCast, Type: eqT, Args: []ir.Expr{b}},
			}}
		}
		// Fat *T: base+index, not fat-pointer object identity.
		eqName := g.ensureFatPtrEqFunc()
		anyT := &ir.Ref{Null: true, Heap: ir.HeapAny}
		return &ir.Instr{Op: ir.OpCall, Func: eqName, Args: []ir.Expr{
			&ir.Instr{Op: ir.OpRefCast, Type: anyT, Args: []ir.Expr{a}},
			&ir.Instr{Op: ir.OpRefCast, Type: anyT, Args: []ir.Expr{b}},
		}}
	default:
		// Slices, maps, chans: reference identity.
		eqT := &ir.Ref{Null: true, Heap: ir.HeapEq}
		return &ir.Instr{Op: ir.OpRefEq, Args: []ir.Expr{
			&ir.Instr{Op: ir.OpRefCast, Type: eqT, Args: []ir.Expr{a}},
			&ir.Instr{Op: ir.OpRefCast, Type: eqT, Args: []ir.Expr{b}},
		}}
	}
}

func (g *gen) emitItabType(ifaceKey string, ms []*types.Func) error {
	name := "$go.itabtype." + sanitize(ifaceKey)
	if g.mod.LookupType(name) != nil {
		return nil
	}
	fields := []ir.Field{
		{Name: "type", Type: &ir.Ref{Named: "$go.type"}},
	}
	for i, m := range ms {
		sigName := "$go.ifacefn." + sanitize(ifaceKey) + "." + m.Name()
		g.ensureIfaceFnType(sigName, m)
		fields = append(fields, ir.Field{
			Name: fmt.Sprintf("m%d", i),
			Type: &ir.Ref{Named: sigName},
		})
	}
	g.mod.InternType(&ir.TypeDef{
		Name:   name,
		Kind:   ir.TypeStruct,
		Super:  "$go.itab",
		Fields: fields,
	})
	return nil
}

func (g *gen) ensureIfaceFnType(name string, m *types.Func) {
	if g.mod.LookupType(name) != nil {
		return
	}
	sig := m.Type().(*types.Signature)
	params := []ir.Type{&ir.Ref{Null: true, Heap: ir.HeapAny}} // data word receiver
	for i := 0; i < sig.Params().Len(); i++ {
		pt, err := mapTypeApprox(sig.Params().At(i).Type())
		if err != nil {
			pt = &ir.Ref{Null: true, Heap: ir.HeapAny}
		}
		params = append(params, pt)
	}
	var results []ir.Type
	for i := 0; i < sig.Results().Len(); i++ {
		rt, err := mapTypeApprox(sig.Results().At(i).Type())
		if err != nil {
			rt = &ir.Ref{Null: true, Heap: ir.HeapAny}
		}
		results = append(results, rt)
	}
	g.mod.InternType(&ir.TypeDef{
		Name:    name,
		Kind:    ir.TypeFunc,
		Params:  params,
		Results: results,
	})
}

func (g *gen) emitItab(it *itabRec) error {
	if g.mod.LookupGlobal(it.key) != nil {
		return nil
	}
	tr := g.types[it.concKey]
	if tr == nil {
		g.needTypeKey(it.concKey)
		tr = g.types[it.concKey]
		_ = g.emitTypeGlobal(tr)
	}
	typeName := it.typeName
	if typeName == "" || typeName == "$go.itab" {
		// Empty interface itab: only type field, use base $go.itab.
		init := &ir.Instr{
			Op:   ir.OpStructNew,
			Type: &ir.Ref{Named: "$go.itab"},
			Args: []ir.Expr{
				&ir.Instr{Op: ir.OpGlobalGet, Global: tr.global},
			},
		}
		g.mod.Globals = append(g.mod.Globals, &ir.Global{
			Name: it.key,
			Typ:  &ir.Ref{Named: "$go.itab"},
			Mut:  false,
			Init: init,
		})
		return nil
	}
	if it.iface == nil {
		return fmt.Errorf("desc: itab %s: missing interface type", it.key)
	}
	args := []ir.Expr{
		&ir.Instr{Op: ir.OpGlobalGet, Global: tr.global},
	}
	nMeth := it.iface.NumMethods()
	ms := make([]*types.Func, nMeth)
	for i := 0; i < nMeth; i++ {
		ms[i] = it.iface.Method(i)
	}
	ms = g.filterIfaceMethods(ms)
	for i, m := range ms {
		wrap, err := g.ensureWrapper(it, m, i)
		if err != nil {
			return err
		}
		args = append(args, &ir.Instr{Op: ir.OpRefFunc, Func: wrap})
	}
	init := &ir.Instr{
		Op:   ir.OpStructNew,
		Type: &ir.Ref{Named: typeName},
		Args: args,
	}
	g.mod.Globals = append(g.mod.Globals, &ir.Global{
		Name: it.key,
		Typ:  &ir.Ref{Named: typeName},
		Mut:  false,
		Init: init,
	})
	return nil
}

func (g *gen) ensureWrapper(it *itabRec, m *types.Func, idx int) (string, error) {
	concrete := it.concrete
	if concrete == nil {
		// rtlink-appended types (e.g. runtime.makeSliceError) are not in
		// prog.Packages, so concrete is unset. If PackageHigh/AppendFiles
		// already lowered the method, emit a thin cast+call wrapper.
		// Share across ifaces: key by concrete + method name (body is iface-free).
		name := wrapThunkName(it.concKey, it.concKey+"."+m.Name())
		if g.wrappers[name] || g.mod.LookupFunc(name) != nil {
			sigName := "$go.ifacefn." + sanitize(it.ifaceKey) + "." + m.Name()
			g.ensureIfaceFnType(sigName, m)
			return name, nil
		}
		if w, ok := g.ensureWrapperFromIR(it, m, name); ok {
			g.wrappers[name] = true
			return w, nil
		}
		return "", fmt.Errorf("desc: no concrete type for %s", it.concKey)
	}
	// Find the method implementation (handles promotion).
	sel := types.NewMethodSet(concrete).Lookup(m.Pkg(), m.Name())
	if sel == nil {
		// Try pointer if concrete is not pointer.
		if _, ok := concrete.Underlying().(*types.Pointer); !ok {
			sel = types.NewMethodSet(types.NewPointer(concrete)).Lookup(m.Pkg(), m.Name())
		}
	}
	if sel == nil {
		return "", fmt.Errorf("desc: %s does not implement %s.%s", it.concKey, it.ifaceKey, m.Name())
	}
	fn := sel.Obj().(*types.Func)
	// Share wrapper thunks across interfaces whenever the concrete method,
	// receiver unbox path, and Wasm signature match. Name by concrete + method
	// IR symbol (not iface) so output is deterministic and Dedup sees one copy.
	name := wrapThunkName(it.concKey, methodIRName(fn))
	sigName := "$go.ifacefn." + sanitize(it.ifaceKey) + "." + m.Name()
	g.ensureIfaceFnType(sigName, m)
	if g.wrappers[name] || g.mod.LookupFunc(name) != nil {
		g.wrappers[name] = true
		return name, nil
	}
	g.wrappers[name] = true
	recvPath := sel.Index() // embedding indices

	data := &ir.Var{Name: "data", Typ: &ir.Ref{Null: true, Heap: ir.HeapAny}}
	msig := m.Type().(*types.Signature)
	params := []*ir.Var{data}
	for i := 0; i < msig.Params().Len(); i++ {
		pt, _ := mapTypeApprox(msig.Params().At(i).Type())
		params = append(params, &ir.Var{Name: fmt.Sprintf("a%d", i), Typ: pt})
	}
	var results []ir.Type
	for i := 0; i < msig.Results().Len(); i++ {
		rt, _ := mapTypeApprox(msig.Results().At(i).Type())
		results = append(results, rt)
	}

	// Build receiver from data via embedding path.
	recvGo := fn.Type().(*types.Signature).Recv().Type()
	recvIR, _ := mapTypeApprox(recvGo)
	stmts, recvExpr, err := g.loadRecv(concrete, recvPath, recvGo, recvIR, data)
	if err != nil {
		return "", err
	}
	// Pointer concrete + value method: gc panicwrap before deref/call
	// (fixedbugs/issue19040: "value method main.T.F called using nil *T pointer").
	if _, concIsPtr := types.Unalias(concrete).Underlying().(*types.Pointer); concIsPtr {
		if _, recvIsPtr := types.Unalias(recvGo).Underlying().(*types.Pointer); !recvIsPtr {
			elem := derefIfPtr(concrete)
			method, typ := panicWrapNames(fn, elem)
			nilChk := &ir.If{
				Cond: &ir.Instr{Op: ir.OpRefIsNull, Args: []ir.Expr{&ir.Name{Raw: "data", Var: data}}},
				Then: &ir.Seq{Stmts: []ir.Stmt{
					&ir.ExprStmt{X: &ir.Instr{
						Op:   ir.OpCall,
						Func: "runtime.panicWrapNil",
						Args: []ir.Expr{
							&ir.Instr{Op: ir.OpStringLit, Str: method},
							&ir.Instr{Op: ir.OpStringLit, Str: typ},
						},
					}},
					&ir.Unreachable{},
				}},
			}
			stmts = append([]ir.Stmt{nilChk}, stmts...)
		}
	}
	callArgs := []ir.Expr{recvExpr}
	for i := 0; i < msig.Params().Len(); i++ {
		callArgs = append(callArgs, &ir.Name{Raw: fmt.Sprintf("a%d", i), Var: params[i+1]})
	}
	var call ir.Expr
	// Promoted method from an embedded interface: call through the itab.
	if _, ok := types.Unalias(recvGo).Underlying().(*types.Interface); ok {
		ifaceKey := TypeKey(recvGo)
		methodIdx := 0
		var iface *types.Interface
		if i, ok := types.Unalias(recvGo).Underlying().(*types.Interface); ok {
			iface = i
			for i := 0; i < iface.NumMethods(); i++ {
				if iface.Method(i).Name() == m.Name() {
					methodIdx = i
					break
				}
			}
		}
		fnSig := "$go.ifacefn." + sanitize(ifaceKey) + "." + m.Name()
		g.ensureIfaceFnType(fnSig, m)
		// emitItabType may not have run for this embedded iface yet (itab was
		// for the outer interface). Declare it before RuntimeOps expands.
		if iface != nil && !iface.Empty() {
			ms := make([]*types.Func, iface.NumMethods())
			for i := 0; i < iface.NumMethods(); i++ {
				ms[i] = iface.Method(i)
			}
			_ = g.emitItabType(ifaceKey, ms)
		}
		var res ir.Type
		if len(results) > 0 {
			res = results[0]
		}
		call = &ir.Instr{
			Op:     ir.OpIfaceCall,
			Type:   res,
			Type2:  &ir.Ref{Named: "$go.itabtype." + sanitize(ifaceKey)},
			Global: ifaceKey,
			Func:   m.Name(),
			Field:  strconv.Itoa(methodIdx),
			Str:    fnSig,
			Args:   callArgs,
		}
	} else {
		call = &ir.Instr{Op: ir.OpCall, Func: methodIRName(fn), Args: callArgs}
	}
	if len(results) == 0 {
		stmts = append(stmts, &ir.ExprStmt{X: call}, &ir.Return{})
	} else {
		// Assign call to N temps typed as ifacefn results. Call may produce a
		// more specific ref ([]byte vs any); cast on the return edge.
		temps := make([]*ir.Temp, len(results))
		lhs := make([]ir.Dest, len(results))
		rets := make([]ir.Expr, len(results))
		for i, rt := range results {
			temps[i] = &ir.Temp{Name: fmt.Sprintf("%%wr%d", i), Typ: rt}
			lhs[i] = ir.Dest{Temp: temps[i], Name: temps[i].Name}
			var ex ir.Expr = &ir.Name{Raw: temps[i].Name, Temp: temps[i]}
			if _, ok := rt.(*ir.Ref); ok {
				ex = &ir.Instr{Op: ir.OpRefCast, Type: rt, Args: []ir.Expr{ex}}
			}
			rets[i] = ex
		}
		stmts = append(stmts, &ir.Assign{Lhs: lhs, Rhs: call})
		stmts = append(stmts, &ir.Return{Results: rets})
	}
	g.mod.Funcs = append(g.mod.Funcs, &ir.Func{
		Name:    name,
		Params:  params,
		Results: results,
		Body:    &ir.Seq{Stmts: stmts},
	})
	return name, nil
}

// ensureWrapperFromIR builds an itab method wrapper when go/types concrete is
// unavailable but the method IR already exists (rtlink AppendFiles types).
func (g *gen) ensureWrapperFromIR(it *itabRec, m *types.Func, wrapName string) (string, bool) {
	impl := it.concKey + "." + m.Name()
	if g.mod.LookupFunc(impl) == nil {
		// Pointer-recv: runtime.makeSliceError → runtime.(*makeSliceError).Error
		if i := strings.LastIndex(it.concKey, "."); i >= 0 {
			alt := it.concKey[:i+1] + "(*" + it.concKey[i+1:] + ")." + m.Name()
			if g.mod.LookupFunc(alt) != nil {
				impl = alt
			}
		}
		if g.mod.LookupFunc(impl) == nil {
			return "", false
		}
	}
	sigName := "$go.ifacefn." + sanitize(it.ifaceKey) + "." + m.Name()
	g.ensureIfaceFnType(sigName, m)
	msig := m.Type().(*types.Signature)
	data := &ir.Var{Name: "data", Typ: &ir.Ref{Null: true, Heap: ir.HeapAny}}
	params := []*ir.Var{data}
	for i := 0; i < msig.Params().Len(); i++ {
		pt, _ := mapTypeApprox(msig.Params().At(i).Type())
		params = append(params, &ir.Var{Name: fmt.Sprintf("a%d", i), Typ: pt})
	}
	var results []ir.Type
	for i := 0; i < msig.Results().Len(); i++ {
		rt, _ := mapTypeApprox(msig.Results().At(i).Type())
		results = append(results, rt)
	}
	// Value concretes are $go.struct.<concKey>; cast data then call.
	recvTy := &ir.Ref{Null: true, Named: "$go.struct." + it.concKey}
	recv := &ir.Instr{Op: ir.OpRefCast, Type: recvTy, Args: []ir.Expr{
		&ir.Instr{Op: ir.OpRefCast, Type: recvTy, Args: []ir.Expr{&ir.Name{Raw: "data", Var: data}}},
	}}
	callArgs := []ir.Expr{recv}
	for i := 0; i < msig.Params().Len(); i++ {
		callArgs = append(callArgs, &ir.Name{Raw: fmt.Sprintf("a%d", i), Var: params[i+1]})
	}
	call := &ir.Instr{Op: ir.OpCall, Func: impl, Args: callArgs}
	var stmts []ir.Stmt
	if len(results) == 0 {
		stmts = []ir.Stmt{&ir.ExprStmt{X: call}, &ir.Return{}}
	} else {
		temps := make([]*ir.Temp, len(results))
		lhs := make([]ir.Dest, len(results))
		rets := make([]ir.Expr, len(results))
		for i, rt := range results {
			temps[i] = &ir.Temp{Name: fmt.Sprintf("%%wr%d", i), Typ: rt}
			lhs[i] = ir.Dest{Temp: temps[i], Name: temps[i].Name}
			var ex ir.Expr = &ir.Name{Raw: temps[i].Name, Temp: temps[i]}
			if _, ok := rt.(*ir.Ref); ok {
				ex = &ir.Instr{Op: ir.OpRefCast, Type: rt, Args: []ir.Expr{ex}}
			}
			rets[i] = ex
		}
		stmts = []ir.Stmt{&ir.Assign{Lhs: lhs, Rhs: call}, &ir.Return{Results: rets}}
	}
	g.mod.Funcs = append(g.mod.Funcs, &ir.Func{
		Name:    wrapName,
		Params:  params,
		Results: results,
		Body:    &ir.Seq{Stmts: stmts},
	})
	return wrapName, true
}

func (g *gen) loadRecv(concrete types.Type, index []int, wantRecv types.Type, wantIR ir.Type, data *ir.Var) ([]ir.Stmt, ir.Expr, error) {
	// Start from data as the concrete value boxed in the interface.
	// For pointer concrete types, data is the object ref.
	// For value concrete types that are structs, data is the struct ref.
	cur := types.Type(concrete)
	expr := ir.Expr(&ir.Name{Raw: "data", Var: data})
	var stmts []ir.Stmt

	// Cast data to the concrete IR shape first.
	baseIR, err := mapTypeApprox(derefIfPtr(concrete))
	if err != nil {
		baseIR = &ir.Ref{Null: true, Heap: ir.HeapAny}
	}
	if isPointer(concrete) {
		elem := derefIfPtr(concrete)
		if isStruct(elem) || isArray(elem) {
			// *Struct / *[N]T: data is already the object/array ref
			// (matches mapTypeApprox / lower.mapPointer).
			expr = &ir.Instr{Op: ir.OpRefCast, Type: baseIR, Args: []ir.Expr{expr}}
		} else {
			// *scalar / *string: New(T) packs $go.box.* as *T iface data;
			// ValueOf(&x) packs $go.ptr.*. Accept either shape.
			ptrIR, _ := mapTypeApprox(concrete)
			boxName, _ := scalarBoxOf(baseIR)
			if boxName == "" {
				if r, ok := baseIR.(*ir.Ref); ok && r.Named == "$go.string" {
					g.ensureBoxString()
					boxName = "$go.box.string"
				}
			}
			if boxName != "" && !isPointer(wantRecv) {
				recv, err := g.loadRecvScalarViaReflect(data, boxName, wantIR)
				if err != nil {
					return nil, nil, err
				}
				return nil, recv, nil
			}
			if boxName != "" {
				recv, st, err := g.loadRecvPtrFromBoxOrFatPtr(data, ptrIR, boxName)
				if err != nil {
					return nil, nil, err
				}
				stmts = append(stmts, st...)
				expr = recv
			} else {
				expr = &ir.Instr{Op: ir.OpRefCast, Type: ptrIR, Args: []ir.Expr{expr}}
			}
		}
		cur = concrete
	} else if isStruct(concrete) || isArray(concrete) {
		expr = &ir.Instr{Op: ir.OpRefCast, Type: baseIR, Args: []ir.Expr{expr}}
	} else {
		// Numeric scalars are stored as $go.box.{i32,i64,f32,f64}.
		// Strings / named strings / slices / other refs are stored directly
		// as the value ref (boxKind "ref"), optionally via $go.box.string.
		boxName, elem := scalarBoxOf(wantIR)
		if boxName == "" {
			boxName, elem = scalarBoxOf(baseIR)
		}
		if boxName != "" {
			boxTy := &ir.Ref{Named: boxName}
			boxed := &ir.Instr{Op: ir.OpRefCast, Type: boxTy, Args: []ir.Expr{expr}}
			expr = &ir.Instr{Op: ir.OpStructGet, Type: boxTy, Field: "v", Args: []ir.Expr{boxed}}
			_ = elem
			return stmts, expr, nil
		}
		recvIR := wantIR
		if _, ok := recvIR.(*ir.Ref); !ok {
			recvIR = baseIR
		}
		if _, ok := recvIR.(*ir.Ref); !ok {
			return nil, nil, fmt.Errorf("desc: cannot unbox scalar receiver %s", concrete)
		}
		expr = &ir.Instr{Op: ir.OpRefCast, Type: recvIR, Args: []ir.Expr{expr}}
		return stmts, expr, nil
	}

	// Walk embedding index path except the last (method index on the final type).
	// Selection.Index() is field indices then method index at the end.
	if len(index) == 0 {
		return stmts, expr, nil
	}
	fieldPath := index[:len(index)-1]
	obj := derefNamed(cur)
	var lastParent ir.Expr
	var lastOwner ir.Type
	var lastField string
	for _, fi := range fieldPath {
		st, ok := underlyingStruct(obj)
		if !ok {
			return nil, nil, fmt.Errorf("desc: embedding path through non-struct %s", obj)
		}
		field := st.Field(fi)
		ft := field.Type()
		fieldIR, err := mapTypeApprox(ft)
		if err != nil {
			return nil, nil, err
		}
		owner := baseIROf(obj)
		// Zero-size fields (empty struct{}) are omitted from the Wasm struct
		// (03-type-mapping). Synthesize a default value for promotion instead.
		if isZeroSizeType(ft) {
			expr = &ir.Instr{Op: ir.OpStructNewDefault, Type: fieldIR}
			lastParent, lastOwner, lastField = nil, nil, ""
		} else {
			lastParent = expr
			lastOwner = owner
			lastField = field.Name()
			expr = &ir.Instr{
				Op:    ir.OpStructGet,
				Type:  owner,
				Field: field.Name(),
				Args:  []ir.Expr{expr},
			}
		}
		obj = ft
		baseIR = fieldIR
		_ = baseIR
	}
	// Match wanted receiver pointer-ness.
	havePtr := isPointer(obj)
	needPtr := isPointer(wantRecv)
	castWant := func(e ir.Expr) ir.Expr {
		// Scalar receivers (named int, etc.) are plain i32/i64 — no ref.cast.
		if _, ok := wantIR.(*ir.Ref); !ok {
			return e
		}
		return &ir.Instr{Op: ir.OpRefCast, Type: wantIR, Args: []ir.Expr{e}}
	}
	switch {
	case needPtr && !havePtr:
		// Pointer method on value embed. Struct/array shares object ref;
		// scalar embeds need OpAddr of the field (interface/receiver S.P).
		if isStruct(obj) || isArray(obj) {
			expr = castWant(expr)
		} else if lastParent != nil && lastField != "" {
			ownerName := ""
			if r, ok := lastOwner.(*ir.Ref); ok {
				ownerName = r.Named
			}
			expr = &ir.Instr{
				Op:    ir.OpAddr,
				Args:  []ir.Expr{lastParent},
				Field: lastField,
				Str:   ownerName,
				Type:  wantIR,
			}
		} else {
			expr = castWant(expr)
		}
	case !needPtr && havePtr:
		// Pointer concrete, value method. *Struct / *[N]T data is already the
		// object ref (cast above); *scalar/*string/*slice data is a fat pointer — deref.
		elem := derefIfPtr(obj)
		if isStruct(elem) || isArray(elem) {
			expr = castWant(expr)
		} else {
			expr = &ir.Instr{Op: ir.OpDeref, Type: wantIR, Args: []ir.Expr{expr}}
		}
	default:
		expr = castWant(expr)
	}
	return stmts, expr, nil
}

// --- helpers ---

func TypeKey(t types.Type) string {
	t = types.Unalias(t)
	switch t := t.(type) {
	case *types.Basic:
		// byte/rune are specified aliases; one descriptor so type switches
		// and asserts treat them as identical (alias1.go).
		switch t.Kind() {
		case types.Byte:
			return "uint8"
		case types.Rune:
			return "int32"
		}
		return t.Name()
	case *types.Named:
		// Function-local types inside a generic instantiation include outer
		// mono args in the key (typeparam/nested.go: F[int].T ≠ F[Int].T).
		return namedTypeKey(t)
	case *types.Pointer:
		return "*" + TypeKey(t.Elem())
	case *types.Interface:
		if t.Empty() {
			return "any"
		}
		// error is a named interface in universe — handled as Named.
		return "iface." + t.String()
	case *types.Slice:
		return "[]" + TypeKey(t.Elem())
	case *types.Array:
		return fmt.Sprintf("[%d]%s", t.Len(), TypeKey(t.Elem()))
	case *types.Map:
		return "map[" + TypeKey(t.Key()) + "]" + TypeKey(t.Elem())
	case *types.Struct:
		// Build from field names + TypeKey(field type) so:
		// - struct{int} vs struct{Int} (alias) differ by field name (issue50190)
		// - block-local type C=int32 vs C=uint32 don't collapse to the same
		//   String() key "pkg.C" (issue50190 second half)
		// go/types.String keeps alias names without LocalTypeSuffix and would
		// make both local C aliases look identical.
		if t.NumFields() == 0 {
			return "struct{}"
		}
		var b strings.Builder
		b.WriteString("struct{")
		for i := 0; i < t.NumFields(); i++ {
			if i > 0 {
				b.WriteByte(';')
			}
			f := t.Field(i)
			b.WriteString(f.Name())
			b.WriteByte(':')
			b.WriteString(TypeKey(f.Type()))
			if tag := t.Tag(i); tag != "" {
				b.WriteString("_`")
				b.WriteString(strings.ReplaceAll(tag, " ", "_"))
				b.WriteByte('`')
			}
		}
		b.WriteByte('}')
		return b.String()
	case *types.Chan:
		return strings.ReplaceAll(t.String(), " ", "_")
	case *types.Signature:
		// Param/result names are not part of Go type identity; omit them so
		// func(x int) int and func(int) int share one descriptor (needed for
		// Interface().(func(...))(...) and similar type-assert callees).
		return signatureTypeKey(t)
	default:
		return strings.ReplaceAll(t.String(), " ", "_")
	}
}

// signatureTypeKey is TypeKey for *types.Signature without parameter names.
// Mirrors go/types.WriteSignature shape so keys stay stable vs prior String()-based keys.
func signatureTypeKey(sig *types.Signature) string {
	var b strings.Builder
	b.WriteString("func")
	if recv := sig.Recv(); recv != nil {
		b.WriteByte('(')
		b.WriteString(TypeKey(recv.Type()))
		b.WriteByte(')')
	}
	b.WriteByte('(')
	params := sig.Params()
	for i := 0; i < params.Len(); i++ {
		if i > 0 {
			b.WriteString(", ")
		}
		if sig.Variadic() && i == params.Len()-1 {
			b.WriteString("...")
			pt := params.At(i).Type()
			if sl, ok := types.Unalias(pt).Underlying().(*types.Slice); ok {
				b.WriteString(TypeKey(sl.Elem()))
			} else {
				b.WriteString(TypeKey(pt))
			}
			continue
		}
		b.WriteString(TypeKey(params.At(i).Type()))
	}
	b.WriteByte(')')
	results := sig.Results()
	switch results.Len() {
	case 0:
		// func(...)
	case 1:
		b.WriteByte(' ')
		b.WriteString(TypeKey(results.At(0).Type()))
	default:
		b.WriteString(" (")
		for i := 0; i < results.Len(); i++ {
			if i > 0 {
				b.WriteString(", ")
			}
			b.WriteString(TypeKey(results.At(i).Type()))
		}
		b.WriteByte(')')
	}
	// Match historical TypeKey(String()) spacing: spaces → underscores.
	return strings.ReplaceAll(b.String(), " ", "_")
}

// ItabGlobal returns the IR global name for (iface, concrete).
func ItabGlobal(iface, concrete types.Type) string {
	return "$go.itab." + TypeKey(iface) + ".@." + TypeKey(concrete)
}

// TypeGlobal returns the descriptor global name.
func TypeGlobal(t types.Type) string {
	return "$go.type." + TypeKey(t)
}

func pkgIRPrefix(pkg *types.Package) string {
	if pkg == nil {
		return "main"
	}
	if pkg.Name() == "main" {
		return "main"
	}
	path := pkg.Path()
	if path == "" || path == pkg.Name() {
		return pkg.Name()
	}
	return strings.ReplaceAll(path, "/", ".")
}

// wrapThunkName is the canonical $go.wrap.* symbol for an itab method thunk.
// It deliberately omits the interface key so identical concrete-method wrappers
// are shared across every interface that lists that method.
func wrapThunkName(concKey, methodKey string) string {
	return "$go.wrap." + sanitize(concKey) + "." + sanitize(methodKey)
}

func methodIRName(fn *types.Func) string {
	sig := fn.Type().(*types.Signature)
	recv := sig.Recv()
	pkg := pkgIRPrefix(fn.Pkg())
	if recv == nil {
		return pkg + "." + fn.Name()
	}
	rt := recv.Type()
	ptr := false
	if p, ok := types.Unalias(rt).(*types.Pointer); ok {
		ptr = true
		rt = p.Elem()
	}
	named, _ := types.Unalias(rt).(*types.Named)
	tname := "T"
	if named != nil {
		tname = named.Obj().Name()
		if targs := named.TypeArgs(); targs != nil && targs.Len() > 0 {
			var b strings.Builder
			ok := true
			for i := 0; i < targs.Len(); i++ {
				a := targs.At(i)
				if _, isTP := types.Unalias(a).(*types.TypeParam); isTP {
					ok = false
					break
				}
				if i > 0 {
					b.WriteByte('$')
				}
				b.WriteString(TypeKey(a))
			}
			if ok {
				tname += "$" + b.String()
			}
		}
		tname += mono.LocalTypeSuffix(named.Obj())
	}
	if ptr {
		return pkg + ".(*" + tname + ")." + fn.Name()
	}
	return pkg + "." + tname + "." + fn.Name()
}

func mapTypeApprox(t types.Type) (ir.Type, error) {
	t = types.Unalias(t)
	switch t := t.(type) {
	case *types.Basic:
		switch t.Kind() {
		case types.Bool, types.Int, types.Int8, types.Int16, types.Int32,
			types.Uint, types.Uint8, types.Uint16, types.Uint32, types.Uintptr:
			return ir.TypeI32, nil
		case types.Int64, types.Uint64:
			return ir.TypeI64, nil
		case types.Float32:
			return ir.TypeF32, nil
		case types.Float64:
			return ir.TypeF64, nil
		case types.String:
			return &ir.Ref{Named: "$go.string"}, nil
		case types.Complex64:
			return &ir.Ref{Null: true, Named: "$go.complex64"}, nil
		case types.Complex128, types.UntypedComplex:
			return &ir.Ref{Null: true, Named: "$go.complex128"}, nil
		}
	case *types.Interface:
		return &ir.Ref{Null: true, Named: "$go.iface"}, nil
	case *types.Pointer:
		elem := types.Unalias(t.Elem())
		if isJSValueType(elem) {
			// *js.Value is not meaningful for externref; same shape as Value.
			return ir.TypeExtern, nil
		}
		if n, ok := elem.(*types.Named); ok {
			switch u := n.Underlying().(type) {
			case *types.Struct:
				// *Struct shares the struct ref (matches lower.mapPointer).
				return &ir.Ref{Null: true, Named: structName(n)}, nil
			case *types.Array:
				// *[N]T / *byteReplacer → same array ref as [N]T.
				return mapArrayApprox(u)
			}
		}
		if st, ok := elem.(*types.Struct); ok {
			// *anonStruct shares the struct object ref (same as *Named struct).
			return &ir.Ref{Null: true, Named: anonStructWasmName(st)}, nil
		}
		if a, ok := elem.(*types.Array); ok {
			return mapArrayApprox(a)
		}
		// *string / *int / *[]T → fat pointer ($go.ptr.ref / .i32 / …).
		return &ir.Ref{Null: true, Named: "$go.ptr." + fatPtrKindApprox(elem)}, nil
	case *types.Struct:
		return &ir.Ref{Null: true, Named: anonStructWasmName(t)}, nil
	case *types.Named:
		if isJSValueType(t) {
			// syscall/js.Value is externref (docs/design/07), not an empty struct.
			return ir.TypeExtern, nil
		}
		switch u := t.Underlying().(type) {
		case *types.Struct:
			return &ir.Ref{Null: true, Named: structName(t)}, nil
		case *types.Array:
			return mapArrayApprox(u)
		case *types.Slice:
			// type RecursiveSlice []RecursiveSlice — match lower.mapNamedSlice
			// so descriptor approx does not recurse forever (json UnsupportedValues).
			if namedSliceElemRefersApprox(t, u.Elem()) {
				return &ir.Ref{Null: true, Named: namedSliceTypeNameApprox(t)}, nil
			}
		}
		return mapTypeApprox(t.Underlying())
	case *types.Slice:
		return sliceIRApprox(t.Elem()), nil
	case *types.Array:
		return mapArrayApprox(t)
	case *types.Map:
		// Match lower.mapMap — itab wrappers must pass $go.hmap, not anyref.
		return &ir.Ref{Null: true, Named: "$go.hmap"}, nil
	case *types.Chan:
		// Match lower.mapChan — itab wrappers must pass $go.chan, not anyref.
		return &ir.Ref{Null: true, Named: "$go.chan"}, nil
	case *types.Signature:
		// Func values are (ref null $go.clos) — see design 03 / M5.
		return &ir.Ref{Null: true, Named: "$go.clos"}, nil
	}
	return &ir.Ref{Null: true, Heap: ir.HeapAny}, nil
}

// fatPtrKindApprox mirrors lower.fatPtrKind for descriptor wrappers.
func fatPtrKindApprox(elem types.Type) string {
	elem = types.Unalias(elem)
	switch u := elem.Underlying().(type) {
	case *types.Basic:
		switch u.Kind() {
		case types.Int64, types.Uint64:
			return "i64"
		case types.Float32:
			return "f32"
		case types.Float64:
			return "f64"
		case types.String, types.UnsafePointer,
			types.Complex64, types.Complex128, types.UntypedComplex:
			return "ref"
		default:
			return "i32"
		}
	case *types.Slice, *types.Pointer, *types.Map, *types.Chan, *types.Signature, *types.Interface,
		*types.Struct, *types.Array:
		return "ref"
	case *types.Named:
		return fatPtrKindApprox(u.Underlying())
	}
	return "ref"
}

// mapArrayApprox mirrors lower.mapArray / ensureArrayType for descriptor wrappers.
func mapArrayApprox(t *types.Array) (ir.Type, error) {
	elem := types.Unalias(t.Elem())
	if b, ok := elem.Underlying().(*types.Basic); ok {
		switch b.Kind() {
		case types.Int8, types.Uint8, types.Bool:
			return &ir.Ref{Null: true, Named: "$go.bytes"}, nil
		case types.Int16, types.Uint16:
			return &ir.Ref{Null: true, Named: "$go.i16s"}, nil
		}
	}
	elemIR, err := mapTypeApprox(elem)
	if err != nil {
		elemIR = &ir.Ref{Null: true, Heap: ir.HeapAny}
	}
	// Match lower.ensureArrayType / arrayNameForElem (*Struct → $go.array.ptr.*).
	return &ir.Ref{Null: true, Named: arrayNameForElem(elem, elemIR)}, nil
}

// sliceIRApprox maps []T to the WasmGC slice header name used by the lowerer.
// Must match lower.mapSlice / sliceTypeName so itab wrappers cast data to the
// same $go.slice.* the method expects (named []struct receivers like intPairs).
func sliceIRApprox(elem types.Type) ir.Type {
	elem = types.Unalias(elem)
	if n, ok := elem.(*types.Named); ok {
		if u, ok := n.Underlying().(*types.Slice); ok && namedSliceElemRefersApprox(n, u.Elem()) {
			return &ir.Ref{Null: true, Named: namedSliceTypeNameApprox(n)}
		}
	}
	elemIR, err := mapTypeApprox(elem)
	if err != nil {
		elemIR = &ir.Ref{Null: true, Heap: ir.HeapAny}
	}
	// Basics that pack into $go.bytes / $go.i16s (matches mapArrayApprox).
	if b, ok := elem.Underlying().(*types.Basic); ok {
		switch b.Kind() {
		case types.Int8, types.Uint8, types.Bool:
			return &ir.Ref{Null: true, Named: "$go.slice.i8"}
		case types.Int16, types.Uint16:
			return &ir.Ref{Null: true, Named: "$go.slice.i16"}
		}
	}
	return &ir.Ref{Null: true, Named: sliceNameFor(arrayNameForElem(elem, elemIR))}
}

// namedSliceTypeNameApprox mirrors lower.namedSliceTypeName.
func namedSliceTypeNameApprox(t *types.Named) string {
	pkg := pkgIRPrefix(t.Obj().Pkg())
	return "$go.slice.named." + pkg + "." + t.Obj().Name() + mono.NamedIRSuffix(t) + mono.LocalTypeSuffix(t.Obj())
}

// namedSliceElemRefersApprox mirrors lower.namedSliceElemRefers.
func namedSliceElemRefersApprox(named *types.Named, elem types.Type) bool {
	seen := map[types.Type]bool{}
	var walk func(types.Type) bool
	walk = func(t types.Type) bool {
		t = types.Unalias(t)
		if t == nil || seen[t] {
			return false
		}
		seen[t] = true
		if n, ok := t.(*types.Named); ok {
			if n == named {
				return true
			}
			return walk(n.Underlying())
		}
		switch e := t.(type) {
		case *types.Pointer:
			return walk(e.Elem())
		case *types.Slice:
			return walk(e.Elem())
		case *types.Array:
			return walk(e.Elem())
		case *types.Map:
			return walk(e.Key()) || walk(e.Elem())
		}
		return false
	}
	return walk(elem)
}

func structName(t *types.Named) string {
	if alias := runtimeStructAliasName(t); alias != "" {
		return alias
	}
	// Must match lower.structTypeName / pkgIRPrefix (full import path), not
	// pkg.Name() alone — else iface method params get $go.struct.jsontext.T
	// while values are $go.struct.encoding.json.jsontext.T and call_ref fails.
	pkg := "main"
	if t.Obj().Pkg() != nil {
		pkg = pkgIRPrefix(t.Obj().Pkg())
	}
	suffix := ""
	if targs := t.TypeArgs(); targs != nil && targs.Len() > 0 {
		var b strings.Builder
		ok := true
		for i := 0; i < targs.Len(); i++ {
			a := targs.At(i)
			if _, isTP := types.Unalias(a).(*types.TypeParam); isTP {
				ok = false
				break
			}
			if i > 0 {
				b.WriteByte('$')
			}
			b.WriteString(TypeKey(a))
		}
		if ok {
			suffix = "$" + b.String()
		}
	}
	return "$go.struct." + pkg + "." + t.Obj().Name() + suffix + mono.LocalTypeSuffix(t.Obj())
}

// runtimeStructAliasName mirrors lower.runtimeStructAlias for eq bodies.
func runtimeStructAliasName(t *types.Named) string {
	obj := t.Obj()
	if obj == nil || obj.Pkg() == nil {
		return ""
	}
	if obj.Pkg().Path() != "runtime" && obj.Pkg().Name() != "runtime" {
		return ""
	}
	switch obj.Name() {
	case "hchan":
		return "$go.chan"
	case "waiter":
		return "$go.waiter"
	case "waitq":
		return "$go.waitq"
	case "g":
		return "$go.g"
	case "hmap":
		return "$go.hmap"
	case "mapIter":
		return "$go.mapIter"
	case "scase":
		return "$go.scase"
	case "select_":
		return "$go.select"
	case "chanOps":
		return "$go.chanOps"
	case "panicObj":
		return "$go.panicObj"
	case "semaRoot":
		return "$go.semaRoot"
	case "semaEntry":
		return "$go.semaEntry"
	case "Rtype":
		return "$go.type"
	default:
		return ""
	}
}

// Sanitize turns a TypeKey into a Wasm-safe type/global name fragment.
// Lower and desc must use the same rules so itabtype / ifacefn names match.
func Sanitize(s string) string {
	s = strings.ReplaceAll(s, "*", "ptr_")
	s = strings.ReplaceAll(s, "[", "arr_")
	s = strings.ReplaceAll(s, "]", "")
	s = strings.ReplaceAll(s, ".", "_")
	s = strings.ReplaceAll(s, "/", "_")
	s = strings.ReplaceAll(s, " ", "_")
	s = strings.ReplaceAll(s, "{}", "empty")
	// Anonymous iface keys include braces/parens (e.g. interface{Unwrap() error}).
	s = strings.ReplaceAll(s, "{", "_")
	s = strings.ReplaceAll(s, "}", "_")
	s = strings.ReplaceAll(s, "(", "_")
	s = strings.ReplaceAll(s, ")", "_")
	s = strings.ReplaceAll(s, ",", "_")
	// Mono / local-type suffixes use '$' in TypeKey; '$' starts a new IR name
	// token, so main.I$int would lex as main.I + $int and break itabtype lookup.
	s = strings.ReplaceAll(s, "$", "_")
	return s
}

func sanitize(s string) string { return Sanitize(s) }

func kindOf(t types.Type) int {
	t = types.Unalias(t)
	switch u := t.Underlying().(type) {
	case *types.Basic:
		switch u.Kind() {
		case types.Bool:
			return KindBool
		case types.Int:
			return KindInt
		case types.Int8:
			return KindInt8
		case types.Int16:
			return KindInt16
		case types.Int32:
			return KindInt32
		case types.Int64:
			return KindInt64
		case types.Uint:
			return KindUint
		case types.Uint8:
			return KindUint8
		case types.Uint16:
			return KindUint16
		case types.Uint32:
			return KindUint32
		case types.Uint64:
			return KindUint64
		case types.Uintptr:
			return KindUintptr
		case types.Float32:
			return KindFloat32
		case types.Float64:
			return KindFloat64
		case types.Complex64:
			return KindComplex64
		case types.Complex128, types.UntypedComplex:
			return KindComplex128
		case types.String:
			return KindString
		case types.UnsafePointer:
			return KindUnsafePointer
		}
	case *types.Array:
		return KindArray
	case *types.Chan:
		return KindChan
	case *types.Signature:
		return KindFunc
	case *types.Interface:
		return KindInterface
	case *types.Map:
		return KindMap
	case *types.Pointer:
		return KindPointer
	case *types.Slice:
		return KindSlice
	case *types.Struct:
		return KindStruct
	}
	return KindInvalid
}

const KindInvalid = 0

func kindFromKey(key string) (kind int, name string, comparable bool) {
	name = key
	comparable = true
	switch key {
	case "bool":
		return KindBool, key, true
	case "int":
		return KindInt, key, true
	case "int8":
		return KindInt8, key, true
	case "int16":
		return KindInt16, key, true
	case "int32":
		return KindInt32, key, true
	case "int64":
		return KindInt64, key, true
	case "uint":
		return KindUint, key, true
	case "uint8", "byte":
		return KindUint8, key, true
	case "uint16":
		return KindUint16, key, true
	case "uint32":
		return KindUint32, key, true
	case "uint64":
		return KindUint64, key, true
	case "uintptr":
		return KindUintptr, key, true
	case "float32":
		return KindFloat32, key, true
	case "float64":
		return KindFloat64, key, true
	case "complex64":
		return KindComplex64, key, true
	case "complex128":
		return KindComplex128, key, true
	case "string":
		return KindString, key, true
	case "error", "any":
		return KindInterface, key, true
	}
	if strings.HasPrefix(key, "*") {
		return KindPointer, key, true
	}
	if strings.HasPrefix(key, "[]") {
		return KindSlice, key, false
	}
	if strings.HasPrefix(key, "map[") {
		return KindMap, key, false
	}
	if strings.HasPrefix(key, "chan ") || strings.HasPrefix(key, "chan_") ||
		strings.HasPrefix(key, "<-chan") || strings.HasPrefix(key, "chan<-") {
		return KindChan, key, true
	}
	if strings.HasPrefix(key, "[") {
		// [N]T array
		return KindArray, key, true
	}
	if key == "struct{}" || strings.HasPrefix(key, "struct{") {
		return KindStruct, key, true
	}
	return KindStruct, key, true
}

func errorInterface() *types.Interface {
	// Reconstruct error as interface{ Error() string }.
	sig := types.NewSignatureType(nil, nil, nil, nil,
		types.NewTuple(types.NewVar(0, nil, "", types.Typ[types.String])),
		false)
	m := types.NewFunc(0, nil, "Error", sig)
	return types.NewInterfaceType([]*types.Func{m}, nil).Complete()
}

func builtinType(key string) types.Type {
	switch key {
	case "bool":
		return types.Typ[types.Bool]
	case "int":
		return types.Typ[types.Int]
	case "int8":
		return types.Typ[types.Int8]
	case "int16":
		return types.Typ[types.Int16]
	case "int32":
		return types.Typ[types.Int32]
	case "int64":
		return types.Typ[types.Int64]
	case "uint":
		return types.Typ[types.Uint]
	case "uint8", "byte":
		return types.Typ[types.Uint8]
	case "uint16":
		return types.Typ[types.Uint16]
	case "uint32":
		return types.Typ[types.Uint32]
	case "uint64":
		return types.Typ[types.Uint64]
	case "uintptr":
		return types.Typ[types.Uintptr]
	case "float32":
		return types.Typ[types.Float32]
	case "float64":
		return types.Typ[types.Float64]
	case "complex64":
		return types.Typ[types.Complex64]
	case "complex128":
		return types.Typ[types.Complex128]
	case "string":
		return types.Typ[types.String]
	case "error":
		return errorInterface()
	case "any":
		return types.NewInterfaceType(nil, nil).Complete()
	}
	if strings.HasPrefix(key, "*") {
		elem := builtinType(strings.TrimPrefix(key, "*"))
		if elem != nil {
			return types.NewPointer(elem)
		}
	}
	return nil
}

func findTypeByKey(pkg *types.Package, key string) types.Type {
	want := key
	pkgPrefix := pkgIRPrefix(pkg) + "."
	if strings.HasPrefix(key, "*") {
		elemKey := strings.TrimPrefix(key, "*")
		if t := findTypeByKey(pkg, elemKey); t != nil {
			return types.NewPointer(t)
		}
		return nil
	}
	if strings.HasPrefix(key, pkgPrefix) {
		want = strings.TrimPrefix(key, pkgPrefix)
	} else if strings.Contains(key, ".") && !strings.HasPrefix(key, pkgPrefix) && !strings.HasPrefix(key, pkg.Name()+".") {
		return nil
	} else if strings.HasPrefix(key, pkg.Name()+".") && pkgIRPrefix(pkg) != pkg.Name() {
		// Legacy short keys (pkg.Name only) still resolve.
		want = strings.TrimPrefix(key, pkg.Name()+".")
	}
	if obj := pkg.Scope().Lookup(want); obj != nil {
		if tn, ok := obj.(*types.TypeName); ok {
			return tn.Type()
		}
	}
	// Instantiated generics: TypeKey is Origin$arg1$arg2 (see mono.NamedIRSuffix).
	// Package scope only holds the origin; rebuild via types.Instantiate.
	if i := strings.Index(want, "$"); i > 0 {
		originName := want[:i]
		argKeys := strings.Split(want[i+1:], "$")
		obj := pkg.Scope().Lookup(originName)
		if tn, ok := obj.(*types.TypeName); ok {
			named, _ := types.Unalias(tn.Type()).(*types.Named)
			if named != nil && named.TypeParams().Len() == len(argKeys) {
				args := make([]types.Type, len(argKeys))
				ok := true
				for j, ak := range argKeys {
					args[j] = resolveTypeArgKey(pkg, ak)
					if args[j] == nil {
						ok = false
						break
					}
				}
				if ok {
					if inst, err := types.Instantiate(nil, named, args, false); err == nil {
						return inst
					}
				}
			}
		}
	}
	return nil
}

// resolveTypeArgKey resolves one mono.TypeArgKey fragment within pkg.
func resolveTypeArgKey(pkg *types.Package, key string) types.Type {
	if key == "" {
		return nil
	}
	if t := builtinType(key); t != nil {
		return t
	}
	if strings.HasPrefix(key, "*") {
		if elem := resolveTypeArgKey(pkg, strings.TrimPrefix(key, "*")); elem != nil {
			return types.NewPointer(elem)
		}
		return nil
	}
	// Named args use pkg.Name().Type (TypeArgKey), not the full import path.
	shortPrefix := pkg.Name() + "."
	if strings.HasPrefix(key, shortPrefix) {
		return findTypeByKey(pkg, pkgIRPrefix(pkg)+"."+strings.TrimPrefix(key, shortPrefix))
	}
	if strings.Contains(key, ".") {
		return findTypeByKey(pkg, key)
	}
	// Bare name in this package.
	return findTypeByKey(pkg, pkgIRPrefix(pkg)+"."+key)
}

// scalarBoxOf returns the $go.box.* type and element type for a scalar IR type.
func scalarBoxOf(t ir.Type) (boxName string, elem ir.Type) {
	switch t {
	case ir.TypeI32, ir.TypeI8, ir.TypeI16:
		return "$go.box.i32", ir.TypeI32
	case ir.TypeI64:
		return "$go.box.i64", ir.TypeI64
	case ir.TypeF32:
		return "$go.box.f32", ir.TypeF32
	case ir.TypeF64:
		return "$go.box.f64", ir.TypeF64
	}
	return "", nil
}

// loadRecvScalarViaReflect loads a value-method receiver from iface data that
// may be $go.box.* (reflect.New) or $go.ptr.* (ValueOf(&x)), via Reflect*
// helpers that already accept both shapes.
func (g *gen) loadRecvScalarViaReflect(data *ir.Var, boxName string, wantIR ir.Type) (ir.Expr, error) {
	fn := ""
	switch boxName {
	case "$go.box.string":
		g.ensureBoxString()
		g.ensureReflectString()
		fn = "runtime.ReflectString"
	case "$go.box.i32":
		g.ensureReflectUnbox("runtime.ReflectUnboxI32", boxName, ir.TypeI32)
		fn = "runtime.ReflectUnboxI32"
	case "$go.box.i64":
		g.ensureReflectUnbox("runtime.ReflectUnboxI64", boxName, ir.TypeI64)
		fn = "runtime.ReflectUnboxI64"
	case "$go.box.f32":
		g.ensureReflectUnbox("runtime.ReflectUnboxF32", boxName, ir.TypeF32)
		fn = "runtime.ReflectUnboxF32"
	case "$go.box.f64":
		g.ensureReflectUnbox("runtime.ReflectUnboxF64", boxName, ir.TypeF64)
		fn = "runtime.ReflectUnboxF64"
	default:
		return nil, fmt.Errorf("desc: no Reflect unbox for %s", boxName)
	}
	return &ir.Instr{
		Op:   ir.OpCall,
		Func: fn,
		Type: wantIR,
		Args: []ir.Expr{&ir.Name{Raw: "data", Var: data}},
	}, nil
}

// loadRecvPtrFromBoxOrFatPtr normalizes *scalar iface data to a fat pointer:
// boxes from New become addr-of-.v; existing $go.ptr.* are cast through.
// Typed-nil iface data stays null so pointer methods with nil receivers
// (json nilJSONMarshaler.MarshalJSON) run instead of trapping on as_non_null.
func (g *gen) loadRecvPtrFromBoxOrFatPtr(data *ir.Var, ptrIR ir.Type, boxName string) (ir.Expr, []ir.Stmt, error) {
	g.ensureFatPtrRefTypes()
	if boxName == "$go.box.string" {
		g.ensureBoxString()
	}
	boxTy := &ir.Ref{Named: boxName}
	ptrName := "$go.ptr.ref"
	if r, ok := ptrIR.(*ir.Ref); ok && r.Named != "" {
		ptrName = r.Named
	}
	recvTy := &ir.Ref{Null: true, Named: ptrName}
	g.uniqLocal++
	lname := fmt.Sprintf("boxOrPtr%d", g.uniqLocal)
	recv := &ir.Var{Name: lname, Typ: recvTy}
	dataName := &ir.Name{Raw: "data", Var: data}
	stmts := []ir.Stmt{
		&ir.VarDef{Var: recv},
		&ir.If{
			Cond: &ir.Instr{Op: ir.OpRefIsNull, Args: []ir.Expr{dataName}},
			Then: &ir.Seq{Stmts: []ir.Stmt{
				&ir.Assign{Lhs: []ir.Dest{{Name: lname, Var: recv}}, Rhs: &ir.Instr{
					Op: ir.OpRefNull, Type: recvTy,
				}},
			}},
			Else: &ir.Seq{Stmts: []ir.Stmt{
				&ir.If{
					Cond: &ir.Instr{Op: ir.OpRefTest, Type: boxTy, Args: []ir.Expr{dataName}},
					Then: &ir.Seq{Stmts: []ir.Stmt{
						// Keep Args typed as the box so expandAddr resolves
						// $go.class.<box>.v (not $go.object).
						&ir.Assign{Lhs: []ir.Dest{{Name: lname, Var: recv}}, Rhs: &ir.Instr{
							Op:    ir.OpAddr,
							Type:  recvTy,
							Field: "v",
							Str:   boxName,
							Args: []ir.Expr{&ir.Instr{
								Op: ir.OpRefCast, Type: boxTy, Args: []ir.Expr{dataName},
							}},
						}},
					}},
					Else: &ir.Seq{Stmts: []ir.Stmt{
						&ir.Assign{Lhs: []ir.Dest{{Name: lname, Var: recv}}, Rhs: &ir.Instr{
							Op: ir.OpRefCast, Type: recvTy, Args: []ir.Expr{dataName},
						}},
					}},
				},
			}},
		},
	}
	// Nullable: pointer methods may legally run with a nil receiver.
	out := ir.Expr(&ir.Name{Raw: lname, Var: recv})
	if ptrIR != nil {
		out = &ir.Instr{Op: ir.OpRefCast, Type: recvTy, Args: []ir.Expr{out}}
	}
	return out, stmts, nil
}

// panicWrapNames builds gc-shaped args for runtime.panicWrapNil:
// method="main.T.F", typ="*T".
func panicWrapNames(fn *types.Func, elem types.Type) (method, typ string) {
	typName := types.TypeString(elem, func(p *types.Package) string {
		if p == nil {
			return ""
		}
		return p.Name()
	})
	// Prefer short named form without package for the "*T" slot (issue19040).
	short := typName
	if n, ok := types.Unalias(elem).(*types.Named); ok {
		short = n.Obj().Name()
		pkg := "main"
		if p := n.Obj().Pkg(); p != nil && p.Name() != "" {
			pkg = p.Name()
		}
		method = pkg + "." + short + "." + fn.Name()
		return method, "*" + short
	}
	pkg := "main"
	if fn.Pkg() != nil && fn.Pkg().Name() != "" {
		pkg = fn.Pkg().Name()
	}
	method = pkg + "." + short + "." + fn.Name()
	return method, "*" + short
}

func isPointer(t types.Type) bool {
	_, ok := types.Unalias(t).(*types.Pointer)
	return ok
}

func isStruct(t types.Type) bool {
	_, ok := underlyingStruct(t)
	return ok
}

func isArray(t types.Type) bool {
	t = types.Unalias(t)
	_, ok := t.Underlying().(*types.Array)
	return ok
}

// isZeroSizeType mirrors lower.isZeroSize: empty structs and arrays of them
// are omitted from Wasm struct field lists (03-type-mapping).
func isZeroSizeType(t types.Type) bool {
	t = types.Unalias(t)
	switch t := t.(type) {
	case *types.Struct:
		for i := 0; i < t.NumFields(); i++ {
			if !isZeroSizeType(t.Field(i).Type()) {
				return false
			}
		}
		return true
	case *types.Array:
		return t.Len() == 0 || isZeroSizeType(t.Elem())
	case *types.Named:
		// js.Value is externref in IR despite an empty Go struct underlying
		// (same exception as lower.isZeroSize). Without this, getField for
		// structs that embed Value (js.Func) maps id onto the Value slot.
		if t.Obj() != nil && t.Obj().Pkg() != nil &&
			t.Obj().Pkg().Path() == "syscall/js" && t.Obj().Name() == "Value" {
			return false
		}
		return isZeroSizeType(t.Underlying())
	default:
		return false
	}
}

func underlyingStruct(t types.Type) (*types.Struct, bool) {
	t = types.Unalias(t)
	if p, ok := t.(*types.Pointer); ok {
		t = types.Unalias(p.Elem())
	}
	if n, ok := t.(*types.Named); ok {
		t = n.Underlying()
	}
	st, ok := t.(*types.Struct)
	return st, ok
}

func derefIfPtr(t types.Type) types.Type {
	if p, ok := types.Unalias(t).(*types.Pointer); ok {
		return p.Elem()
	}
	return t
}

func derefNamed(t types.Type) types.Type {
	return t
}

func baseIROf(t types.Type) ir.Type {
	t = types.Unalias(derefIfPtr(t))
	if n, ok := t.(*types.Named); ok {
		if _, ok := n.Underlying().(*types.Struct); ok {
			return &ir.Ref{Named: structName(n)}
		}
	}
	// Anonymous structs (e.g. struct{encoding.TextAppender}) need their
	// $go.struct.anon.* name for StructGet in synthesized itab wrappers.
	if st, ok := t.(*types.Struct); ok {
		return &ir.Ref{Named: anonStructWasmName(st)}
	}
	return &ir.Ref{Null: true, Heap: ir.HeapAny}
}

func sortStrings(s []string) {
	for i := 0; i < len(s); i++ {
		for j := i + 1; j < len(s); j++ {
			if s[j] < s[i] {
				s[i], s[j] = s[j], s[i]
			}
		}
	}
}

func sortedItabKeys(m map[string]*itabRec) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sortStrings(keys)
	return keys
}

func walkRegion(r ir.Region, fn func(ir.Expr)) {
	if r == nil {
		return
	}
	var walkStmt func(ir.Stmt)
	var walkExpr func(ir.Expr)
	var walkReg func(ir.Region)
	walkExpr = func(e ir.Expr) {
		if e == nil {
			return
		}
		fn(e)
		if in, ok := e.(*ir.Instr); ok {
			for _, a := range in.Args {
				walkExpr(a)
			}
		}
	}
	walkStmt = func(s ir.Stmt) {
		switch s := s.(type) {
		case ir.Region:
			walkReg(s)
		case *ir.Assign:
			walkExpr(s.Rhs)
		case *ir.ExprStmt:
			walkExpr(s.X)
		case *ir.Return:
			for _, e := range s.Results {
				walkExpr(e)
			}
		case *ir.Br:
			if s.Cond != nil {
				walkExpr(s.Cond)
			}
			for _, a := range s.Args {
				walkExpr(a)
			}
		}
	}
	walkReg = func(r ir.Region) {
		switch r := r.(type) {
		case *ir.Seq:
			for _, s := range r.Stmts {
				walkStmt(s)
			}
		case *ir.Block:
			walkReg(r.Body)
		case *ir.Loop:
			walkReg(r.Body)
		case *ir.If:
			walkExpr(r.Cond)
			walkReg(r.Then)
			if r.Else != nil {
				walkReg(r.Else)
			}
		case *ir.Switch:
			walkExpr(r.Tag)
			for _, c := range r.Cases {
				walkReg(c.Body)
			}
			if r.Default != nil {
				walkReg(r.Default)
			}
		case *ir.Try:
			walkReg(r.Body)
			walkReg(r.Handler)
		case *ir.Dispatch:
			for _, a := range r.Arms {
				if a != nil {
					walkReg(a)
				}
			}
		}
	}
	walkReg(r)
}
