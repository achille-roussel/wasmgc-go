package runtime

import "unsafe"

// Rtype is the Go view of $go.type (docs/design/03). Field names match the
// Wasm layout; the concrete Wasm typedef is the prelude's $go.type (aliased).
// name/extra are unsafe.Pointer stand-ins for (ref null $go.string) /
// (ref null $go.object) — read them only via the Reflect* helpers below.
type Rtype struct {
	id    int32
	kind  int32
	name  unsafe.Pointer
	extra unsafe.Pointer
}

// Kind returns the abi/reflect kind discriminant stored on the descriptor.
func (t *Rtype) Kind() int32 {
	if t == nil {
		return 0
	}
	return t.kind
}

// ID returns the dense descriptor id.
func (t *Rtype) ID() int32 {
	if t == nil {
		return 0
	}
	return t.id
}

// ReflectType returns the concrete type descriptor of a non-nil interface.
// Body-less: desc fills the IR (iface.itab.type).
func ReflectType(i any) *Rtype

// ReflectData returns the interface data word (anyref).
// Body-less: desc fills the IR (iface.data).
func ReflectData(i any) unsafe.Pointer

// ReflectTypeName returns the descriptor name, or "" when null.
// Body-less: desc fills the IR.
func ReflectTypeName(t *Rtype) string

// ReflectExtra returns the kind-specific $extra object (may be nil).
// Body-less: desc fills the IR.
func ReflectExtra(t *Rtype) unsafe.Pointer

// ReflectCallGetField calls $go.extra.struct.getField(data, i) → anyref.
// Body-less: desc fills when struct extras exist.
func ReflectCallGetField(extra unsafe.Pointer, data unsafe.Pointer, i int) unsafe.Pointer

// ReflectCallSetField calls $go.extra.struct.setField(data, i, v).
func ReflectCallSetField(extra unsafe.Pointer, data unsafe.Pointer, i int, v unsafe.Pointer)

// ReflectCallAddrField calls $go.extra.struct.addrField(data, i) → fat/*T ptr.
func ReflectCallAddrField(extra unsafe.Pointer, data unsafe.Pointer, i int) unsafe.Pointer

// ReflectCallAddrIndex calls $go.extra.slice.addrIndex(data, i) → fat/*T ptr
// to a slice/array element slot (json CallCheck Addr().(Marshaler)).
func ReflectCallAddrIndex(extra unsafe.Pointer, data unsafe.Pointer, i int) unsafe.Pointer

// ReflectCallIndex calls $go.extra.slice.index(data, i) → anyref.
func ReflectCallIndex(extra unsafe.Pointer, data unsafe.Pointer, i int) unsafe.Pointer

// ReflectCallSetIndex calls $go.extra.slice.setIndex(data, i, v).
func ReflectCallSetIndex(extra unsafe.Pointer, data unsafe.Pointer, i int, v unsafe.Pointer)

// ReflectCallLen calls $go.extra.slice.len(data) → i32.
func ReflectCallLen(extra unsafe.Pointer, data unsafe.Pointer) int

// ReflectCallCap calls $go.extra.slice.cap(data) → i32 (slices; arrays use Len).
func ReflectCallCap(extra unsafe.Pointer, data unsafe.Pointer) int

// ReflectCallSetLen calls $go.extra.slice.setLen(data, n) for addressable slices.
func ReflectCallSetLen(extra unsafe.Pointer, data unsafe.Pointer, n int)

// ReflectSliceData returns the backing array of a slice header (as anyref).
// Body-less: desc fills via $go.extra.slice.data when json cycle detection
// is live; otherwise a null stub (fmt float must not pay per-slice data fns).
func ReflectSliceData(extra unsafe.Pointer, data unsafe.Pointer) unsafe.Pointer

// ReflectArrayLen returns the fixed length stored on $go.extra.slice.n
// (arrays only; 0 for slices). Body-less: desc fills the IR.
func ReflectArrayLen(extra unsafe.Pointer) int

// ReflectString unboxes a string data word to a Go string.
// Body-less: desc fills (ref.cast to $go.string).
func ReflectString(data unsafe.Pointer) string

// ReflectUnboxI32 reads $go.box.i32.v (bool/int/uint family).
func ReflectUnboxI32(data unsafe.Pointer) int32

// ReflectUnboxI64 reads $go.box.i64.v.
func ReflectUnboxI64(data unsafe.Pointer) int64

// ReflectUnboxF32 reads $go.box.f32.v.
func ReflectUnboxF32(data unsafe.Pointer) float32

// ReflectUnboxF64 reads $go.box.f64.v.
func ReflectUnboxF64(data unsafe.Pointer) float64

// ReflectComplex64 reads a $go.complex64 data word as complex128.
// Body-less: desc fills the IR.
func ReflectComplex64(data unsafe.Pointer) complex128

// ReflectComplex128 reads a $go.complex128 data word.
// Body-less: desc fills the IR.
func ReflectComplex128(data unsafe.Pointer) complex128

// ReflectSetComplex copies src's real/imag into dst (both $go.complex* refs).
// Body-less: desc fills the IR. Used by reflect.Value.SetComplex on New().Elem().
func ReflectSetComplex(dst, src unsafe.Pointer)

// ReflectMapLen returns len of a map whose data word is an hmap ref.
// Body requires hmap from map.go — EnsureReflect typechecks them together.
func ReflectMapLen(data unsafe.Pointer) int {
	if data == nil {
		return 0
	}
	h := (*hmap)(data)
	if h == nil {
		return 0
	}
	return int(h.used)
}

// ReflectMapPairs returns snapshot key/value slices for map ranging (fmtsort).
func ReflectMapPairs(data unsafe.Pointer) (keys, vals []any) {
	if data == nil {
		return nil, nil
	}
	h := (*hmap)(data)
	if h == nil || h.ctrl == nil {
		return nil, nil
	}
	n := int(h.used)
	keys = make([]any, 0, n)
	vals = make([]any, 0, n)
	for i := 0; i < len(h.ctrl); i++ {
		if h.ctrl[i] == ctrlFull {
			keys = append(keys, h.keys[i])
			vals = append(vals, h.vals[i])
		}
	}
	return keys, vals
}

// ReflectMapClear empties a map (reflect.Value.Clear).
func ReflectMapClear(data unsafe.Pointer) {
	if data == nil {
		return
	}
	mapClear((*hmap)(data))
}

// ReflectMapClearSeq returns h.clearSeq so MapRange can stop after Clear.
func ReflectMapClearSeq(data unsafe.Pointer) int32 {
	if data == nil {
		return 0
	}
	h := (*hmap)(data)
	if h == nil {
		return 0
	}
	return h.clearSeq
}

// ReflectIface returns a non-nil interface from a type descriptor and data word.
// Body-less: desc builds $go.iface{itab-for-any, data}.
func ReflectIface(typ *Rtype, data unsafe.Pointer) any

// ReflectIfaceFromData reinterprets a data word that already holds a $go.iface
// as an any. Struct interface fields store the iface ref itself; Elem/Interface
// must not re-wrap it with ReflectIface (that nests iface-in-iface).
// Body-less: desc fills (ref.cast any → $go.iface).
func ReflectIfaceFromData(data unsafe.Pointer) any

// ReflectPackAny returns the $go.iface ref of an any as a data word so
// ReflectSetBoxRef / SetField can store an interface value. Unlike ReflectData,
// this does not unwrap .data — the iface itself is the stored representation.
// Body-less: desc fills (identity cast).
func ReflectPackAny(i any) unsafe.Pointer

// ReflectPtrRefOrKeep: if loaded is $go.ptr.ref (New(*[]T) cell pointer),
// return loaded so Cap/Set address the cell; otherwise return keep (fat ptr
// to an &local slot that already holds the slice/map ref).
// Body-less: desc fills via ref.test.
func ReflectPtrRefOrKeep(keep, loaded unsafe.Pointer) unsafe.Pointer

// ReflectStructNumField reads $go.extra.struct.numField.
func ReflectStructNumField(extra unsafe.Pointer) int

// ReflectStructFieldType calls extra.fieldType(i).
func ReflectStructFieldType(extra unsafe.Pointer, i int) *Rtype

// ReflectStructFieldName calls extra.fieldName(i).
func ReflectStructFieldName(extra unsafe.Pointer, i int) string

// ReflectStructFieldTag calls extra.fieldTag(i) → (*types.Struct).Tag(i).
func ReflectStructFieldTag(extra unsafe.Pointer, i int) string

// ReflectStructFieldAnonymous returns 1 when field i is embedded (anonBits).
func ReflectStructFieldAnonymous(extra unsafe.Pointer, i int) int

// ReflectSliceElem reads $go.extra.slice.elem.
func ReflectSliceElem(extra unsafe.Pointer) *Rtype

// ReflectPtrElem reads $go.extra.ptr.elem.
func ReflectPtrElem(extra unsafe.Pointer) *Rtype

// ReflectMapKey reads $go.extra.map.key.
func ReflectMapKey(extra unsafe.Pointer) *Rtype

// ReflectMapElem reads $go.extra.map.elem.
func ReflectMapElem(extra unsafe.Pointer) *Rtype

// ReflectSliceOf returns the descriptor for []T given T's descriptor.
// Body-less: desc fills an id→global.get table over the closed universe.
func ReflectSliceOf(t *Rtype) *Rtype

// ReflectArrayOf returns the descriptor for [n]T when that array type is
// already in the program (Wasm GC cannot mint array types at run time).
// Body-less: desc fills from types present after closeUniverse.
func ReflectArrayOf(n int, t *Rtype) *Rtype

// ReflectImplements reports whether concrete type t implements interface u.
// Body-less: desc fills from emitted itabs ($go.itab.<iface>.@.<concrete>).
func ReflectImplements(t, u *Rtype) bool

// ReflectPointerTo returns the descriptor for *T given T's descriptor.
// Body-less: desc fills an id→global.get table over the closed universe.
func ReflectPointerTo(t *Rtype) *Rtype

// ReflectMapOfEmpty returns the descriptor for map[K]struct{} given K's descriptor.
// Body-less: desc fills an id→global.get table over the closed universe.
func ReflectMapOfEmpty(key *Rtype) *Rtype

// ReflectNew allocates a zero value of t (data word for New(t).Elem()).
// Body-less: desc fills an id→alloc table over the closed universe.
func ReflectNew(t *Rtype) unsafe.Pointer

// ReflectMakeSlice allocates a slice header for typ with the given len/cap.
// Body-less: desc fills an id→make.slice table.
func ReflectMakeSlice(t *Rtype, len, cap int) unsafe.Pointer

// ReflectBytesFromArray returns a []byte whose backing store is the $go.bytes
// array at data (len=cap=n). Mutations write through to the array — required
// for reflect.Value.Bytes on addressable [N]byte (json v2 binary unmarshal).
// Body-less: desc fills the IR.
func ReflectBytesFromArray(data unsafe.Pointer, n int) []byte

// ReflectBytesFromSlice reinterprets a []byte data word as a Go []byte (alias).
// Body-less: desc fills (ref.cast to $go.slice.i8).
func ReflectBytesFromSlice(data unsafe.Pointer) []byte

// ReflectSetBoxI32 writes v into a $go.box.i32 data word (New().Elem() scalars).
func ReflectSetBoxI32(data unsafe.Pointer, v int32)

// ReflectSetBoxI64 writes v into a $go.box.i64 data word.
func ReflectSetBoxI64(data unsafe.Pointer, v int64)

// ReflectSetBoxF32 writes v into a $go.box.f32 data word.
func ReflectSetBoxF32(data unsafe.Pointer, v float32)

// ReflectSetBoxF64 writes v into a $go.box.f64 data word.
func ReflectSetBoxF64(data unsafe.Pointer, v float64)

// ReflectSetBoxString writes v into a $go.box.string data word.
func ReflectSetBoxString(data unsafe.Pointer, v string)

// ReflectNewRefBox allocates a $go.box.ref holding v (may be nil).
// Used by reflect.New for map/slice/iface so Elem().Set is addressable.
func ReflectNewRefBox(v unsafe.Pointer) unsafe.Pointer

// ReflectSetBoxRef writes v into a $go.box.ref data word.
func ReflectSetBoxRef(data unsafe.Pointer, v unsafe.Pointer)

// ReflectUnboxRef reads the anyref from a $go.box.ref data word.
func ReflectUnboxRef(data unsafe.Pointer) unsafe.Pointer

// ReflectFatPtrGet loads through a $go.ptr.ref fat pointer (e.g. *map, *slice).
// Body-less: desc fills call_ref through ptr.class.get.
func ReflectFatPtrGet(data unsafe.Pointer) unsafe.Pointer

// ReflectFatPtrSet stores through a $go.ptr.ref fat pointer.
// Body-less: desc fills call_ref through ptr.class.set.
func ReflectFatPtrSet(data unsafe.Pointer, v unsafe.Pointer)

// ReflectNormalizeScalarPtr converts reflect.New's $go.box.* (scalars or
// $go.box.ref for *T/map/slice) into a $go.ptr.* fat pointer (or leaves fat
// ptrs / null unchanged) so Set into an addressable pointer slot type-checks
// (json InterfaceSet nil *int / **int fill).
func ReflectNormalizeScalarPtr(v unsafe.Pointer) unsafe.Pointer

// ReflectMakeMap allocates an empty hmap (all map types share one layout).
func ReflectMakeMap() unsafe.Pointer {
	return unsafe.Pointer(makemap(0))
}

// ReflectMapAssign inserts or updates key→val in the map data word.
func ReflectMapAssign(data unsafe.Pointer, key, val any) {
	if data == nil {
		throw("assignment to entry in nil map")
	}
	mapAssign((*hmap)(data), key, val)
}

// ReflectMapAccess looks up key in the map data word.
func ReflectMapAccess(data unsafe.Pointer, key any) (any, bool) {
	if data == nil {
		return nil, false
	}
	return mapAccess((*hmap)(data), key)
}

// ReflectNumMethod returns the number of methods on t (exported methods of a
// concrete type, or all methods of an interface). Body-less: desc fills.
func ReflectNumMethod(t *Rtype) int

// ReflectMethodName returns the name of method i on t.
// Body-less: desc fills.
func ReflectMethodName(t *Rtype, i int) string

// ReflectMethodType returns the type descriptor of method i's Func
// (method expression: receiver is the first parameter).
// Body-less: desc fills.
func ReflectMethodType(t *Rtype, i int) *Rtype

// ReflectMethodFunc returns a method-expression closure for method i
// (no receiver bound). Body-less: desc fills.
func ReflectMethodFunc(t *Rtype, i int) unsafe.Pointer

// ReflectMethodValueType returns the type descriptor of a bound method value
// (receiver removed from the signature). Body-less: desc fills.
func ReflectMethodValueType(t *Rtype, i int) *Rtype

// ReflectMethodValue returns a method-value closure for method i bound to the
// receiver data word. Body-less: desc fills.
func ReflectMethodValue(t *Rtype, i int, recv unsafe.Pointer) unsafe.Pointer

// ReflectMakeFuncClos returns a $go.clos trampoline for a MakeFunc impl so
// Value.Interface().(func…) type-asserts. Body-less: desc fills for func()
// and func(func()) shapes used by GOROOT recover.go.
func ReflectMakeFuncClos(t *Rtype, impl unsafe.Pointer) unsafe.Pointer

// ClosFuncPC returns the synthetic PC stored on a $go.clos.named func value
// (issue58300 Value.Pointer), or 0 if clos is not a named top-level func.
// Body-less: desc fills when $go.clos.named is present.
func ClosFuncPC(clos unsafe.Pointer) uintptr

// FatPtrBaseIndex extracts base and index from a $go.ptr.* fat pointer.
// ok is false when data is nil or not a fat pointer.
// Body-less: desc fills when reflect.Value.Pointer / fmt %p needs it.
func FatPtrBaseIndex(data unsafe.Pointer) (base unsafe.Pointer, index int32, ok bool)

// Synthetic pointer addresses for reflect.Value.Pointer / fmt %p.
// Wasm GC has no integer address space; invent stable uintptrs so consecutive
// array element pointers differ by the Go element size (fixedbugs/bug260).
//
// &arr[i] for struct/array elems is an object pointer (the element ref), not a
// fat pointer — lower.NoteElemAddr records baseID+index*elemsize keyed by that
// element so Pointer/%p can still recover the packing delta.
//
// Use slices rather than map[unsafe.Pointer]T so int-only map programs do not
// pull every runtime.hash* through this package (TestSpecializeMapHashesIntOnly).
type synthPair struct {
	p    unsafe.Pointer
	addr uintptr
}

var (
	synthBaseIDs   []synthPair
	synthElemAddrs []synthPair
	nextSynthBase  uintptr = 0x1000
)

func synthLookup(tab []synthPair, p unsafe.Pointer) (uintptr, bool) {
	for i := range tab {
		if tab[i].p == p {
			return tab[i].addr, true
		}
	}
	return 0, false
}

func synthStore(tab *[]synthPair, p unsafe.Pointer, addr uintptr) {
	for i := range *tab {
		if (*tab)[i].p == p {
			(*tab)[i].addr = addr
			return
		}
	}
	*tab = append(*tab, synthPair{p: p, addr: addr})
}

// SynthBaseID returns a stable non-zero identity for a heap object used as a
// fat-pointer base (or as a non-fat pointer value).
func SynthBaseID(base unsafe.Pointer) uintptr {
	if base == nil {
		return 0
	}
	if id, ok := synthLookup(synthBaseIDs, base); ok {
		return id
	}
	id := nextSynthBase
	// Large stride so index*elemsize for one base cannot collide with the next.
	nextSynthBase += 1 << 20
	synthStore(&synthBaseIDs, base, id)
	return id
}

// SynthPtrAddr builds baseID + index*elemSize for %p / Value.Pointer.
func SynthPtrAddr(base unsafe.Pointer, index int32, elemSize uintptr) uintptr {
	if base == nil {
		return 0
	}
	if elemSize == 0 {
		elemSize = 1
	}
	return SynthBaseID(base) + uintptr(index)*elemSize
}

// NoteElemAddr records a synthetic address for an object-pointer element of an
// array/slice (lower injects this at &arr[i] for struct/array elems).
func NoteElemAddr(elem, base unsafe.Pointer, index int32, elemSize uintptr) {
	if elem == nil {
		return
	}
	synthStore(&synthElemAddrs, elem, SynthPtrAddr(base, index, elemSize))
}

// LookupSynthAddr returns a previously NoteElemAddr'd synthetic address.
func LookupSynthAddr(p unsafe.Pointer) (uintptr, bool) {
	if p == nil {
		return 0, false
	}
	return synthLookup(synthElemAddrs, p)
}

// ReflectFuncNumIn reads $go.extra.func.numIn.
func ReflectFuncNumIn(extra unsafe.Pointer) int

// ReflectFuncNumOut reads $go.extra.func.numOut.
func ReflectFuncNumOut(extra unsafe.Pointer) int

// ReflectFuncIn calls extra.inType(i).
func ReflectFuncIn(extra unsafe.Pointer, i int) *Rtype

// ReflectFuncOut calls extra.outType(i).
func ReflectFuncOut(extra unsafe.Pointer, i int) *Rtype
