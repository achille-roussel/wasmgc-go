package runtime

import "unsafe"

// Shared open-addressed map (docs/design/03, 04) with SwissTable-style ctrl.
// Per-type hash is computed here from the boxed key; equality uses Go's
// interface == (NaN, ±0, structs).
//
// Ctrl encoding (H2 tag):
//
//	0x00          empty
//	0x01          tombstone
//	0x80|uint8(h>>25)  full with 7-bit H2 tag (0x80..0xFF)
//
// Probe is linear from hash&mask. Load factor 3/4 on used+tombstones → grow
// or rehash in place when deletes dominate. First insert allocates 8 slots.
//
// Concurrent map write detection: writing is set for the duration of
// assign/delete/clear. A nested or overlapping write throws. Same idea as
// upstream hashWriting; wasmgc is single-activation so this mainly catches
// re-entrant writes from within a range callback or after a park.

const (
	ctrlEmpty     uint8 = 0x00
	ctrlTombstone uint8 = 0x01

	mapMinCap    int32 = 8
	mapLoadNum   int32 = 3
	mapLoadDen   int32 = 4
	nanHashConst uint32 = 0x7ff80000
)

// ctrlFull reports whether c is a full slot (H2-tagged).
func ctrlFull(c uint8) bool { return c >= 0x80 }

// h2Tag extracts the SwissTable H2 control byte from a hash.
func h2Tag(h uint32) uint8 { return uint8(0x80 | (h >> 25)) }

// hmap is $go.hmap (03). Keys and vals are boxed as any; typed arrays are a
// later size win. used is field 0 so len can be a struct.get.
type hmap struct {
	used       int32
	seed       uint32
	mask       int32 // cap-1; 0 when table is nil
	writing    int32 // 1 while a write is in progress
	tombstones int32 // deleted slots still occupying the table
	ctrl       []uint8
	keys       []any
	vals       []any
	clearSeq   int32 // bumped by mapClear; iterators stop when mismatched
}

// mapIter holds a snapshot of the table arrays so growth during range is safe.
type mapIter struct {
	keys     []any
	vals     []any
	ctrl     []uint8
	start    int32
	i        int32 // steps taken
	n        int32 // table length
	clearSeq int32 // h.clearSeq at start; mapIterNext compares against h
}

// makemap allocates a map. hint 0 leaves the table nil until first insert.
func makemap(hint int32) *hmap {
	h := &hmap{seed: fastrand()}
	if hint > 0 {
		cap := mapCapForHint(hint)
		h.growTo(cap)
	}
	return h
}

func mapCapForHint(hint int32) int32 {
	// next power of two above hint / load
	need := (hint*mapLoadDen + mapLoadNum - 1) / mapLoadNum
	if need < mapMinCap {
		need = mapMinCap
	}
	cap := mapMinCap
	for cap < need {
		cap <<= 1
	}
	return cap
}

func (h *hmap) growTo(newCap int32) {
	oldCtrl := h.ctrl
	oldKeys := h.keys
	oldVals := h.vals
	oldMask := h.mask
	h.ctrl = make([]uint8, newCap)
	h.keys = make([]any, newCap)
	h.vals = make([]any, newCap)
	h.mask = newCap - 1
	h.used = 0
	h.tombstones = 0
	if oldCtrl == nil {
		return
	}
	oldCap := oldMask + 1
	for i := int32(0); i < oldCap; i++ {
		if !ctrlFull(oldCtrl[i]) {
			continue
		}
		k := oldKeys[i]
		v := oldVals[i]
		hash := mapKeyHash(k, h.seed)
		h.insertNew(k, v, hash)
	}
}

func (h *hmap) insertNew(key, val any, hash uint32) {
	mask := uint32(h.mask)
	i := hash & mask
	h2 := h2Tag(hash)
	n := h.mask + 1
	for step := int32(0); step < n; step++ {
		if !ctrlFull(h.ctrl[i]) {
			h.ctrl[i] = h2
			h.keys[i] = key
			h.vals[i] = val
			h.used++
			return
		}
		i = (i + 1) & mask
	}
}

func (h *hmap) maybeGrow() {
	cap := h.mask + 1
	if cap == 0 {
		h.growTo(mapMinCap)
		return
	}
	// Count used+tombstones against load; grow or rehash when next insert
	// would exceed 3/4 occupancy.
	if (h.used+h.tombstones+1)*mapLoadDen > cap*mapLoadNum {
		if h.used*2 < cap {
			// Mostly tombstones — rehash into the same capacity.
			h.growTo(cap)
		} else {
			h.growTo(cap << 1)
		}
	}
}

// mapAccess looks up key. Nil map → (nil, false). Uncomparable keys panic
// even on nil/empty maps (same as gc): hash before the empty short-circuit.
func mapAccess(h *hmap, key any) (any, bool) {
	if h == nil {
		mapKeyHash(key, 0)
		return nil, false
	}
	mapCheckWrite(h)
	if h.ctrl == nil {
		mapKeyHash(key, h.seed)
		return nil, false
	}
	hash := mapKeyHash(key, h.seed)
	h2 := h2Tag(hash)
	mask := uint32(h.mask)
	i := hash & mask
	n := h.mask + 1
	for step := int32(0); step < n; step++ {
		c := h.ctrl[i]
		if c == ctrlEmpty {
			return nil, false
		}
		if c == h2 && h.keys[i] == key {
			return h.vals[i], true
		}
		i = (i + 1) & mask
	}
	return nil, false
}

func mapCheckWrite(h *hmap) {
	if h != nil && h.writing != 0 {
		throw("concurrent map read and map write")
	}
}

// mapAssign inserts or updates. Nil map panics with the gc message.
func mapAssign(h *hmap, key, val any) {
	if h == nil {
		throw("assignment to entry in nil map")
	}
	if h.writing != 0 {
		throw("concurrent map writes")
	}
	h.writing = 1
	for attempt := 0; attempt < 2; attempt++ {
		h.maybeGrow()
		hash := mapKeyHash(key, h.seed)
		h2 := h2Tag(hash)
		mask := uint32(h.mask)
		i := hash & mask
		var tomb int32 = -1
		n := h.mask + 1
		placed := false
		for step := int32(0); step < n; step++ {
			c := h.ctrl[i]
			if c == ctrlEmpty {
				if tomb >= 0 {
					i = uint32(tomb)
					h.tombstones--
				}
				h.ctrl[i] = h2
				h.keys[i] = key
				h.vals[i] = val
				h.used++
				placed = true
				break
			}
			if c == ctrlTombstone {
				if tomb < 0 {
					tomb = int32(i)
				}
			} else if c == h2 && h.keys[i] == key {
				h.vals[i] = val
				placed = true
				break
			}
			i = (i + 1) & mask
		}
		if placed {
			break
		}
		// Table full of tombstones; grow and retry once (still under writing).
		h.growTo(n << 1)
	}
	h.writing = 0
}

// mapDelete removes key. Nil or missing is a no-op. Uncomparable keys panic
// even when the map is nil or empty (gc behavior).
func mapDelete(h *hmap, key any) {
	if h == nil {
		mapKeyHash(key, 0)
		return
	}
	if h.writing != 0 {
		throw("concurrent map writes")
	}
	h.writing = 1
	if h.ctrl == nil {
		mapKeyHash(key, h.seed)
	} else {
		hash := mapKeyHash(key, h.seed)
		h2 := h2Tag(hash)
		mask := uint32(h.mask)
		i := hash & mask
		n := h.mask + 1
		for step := int32(0); step < n; step++ {
			c := h.ctrl[i]
			if c == ctrlEmpty {
				break
			}
			if c == h2 && h.keys[i] == key {
				h.ctrl[i] = ctrlTombstone
				h.keys[i] = nil
				h.vals[i] = nil
				h.used--
				h.tombstones++
				break
			}
			i = (i + 1) & mask
		}
	}
	h.writing = 0
}

// mapClear removes all entries. Nil is a no-op.
func mapClear(h *hmap) {
	if h == nil || h.ctrl == nil {
		return
	}
	if h.writing != 0 {
		throw("concurrent map writes")
	}
	h.writing = 1
	n := h.mask + 1
	for i := int32(0); i < n; i++ {
		h.ctrl[i] = ctrlEmpty
		h.keys[i] = nil
		h.vals[i] = nil
	}
	h.used = 0
	h.tombstones = 0
	h.clearSeq++
	h.writing = 0
}

// mapLen returns used, or 0 for nil.
func mapLen(h *hmap) int32 {
	if h == nil {
		return 0
	}
	return h.used
}

// mapIterStart snapshots the table and picks a randomized start index.
func mapIterStart(h *hmap) *mapIter {
	mapCheckWrite(h)
	if h == nil || h.ctrl == nil || h.used == 0 {
		return &mapIter{}
	}
	n := h.mask + 1
	start := int32(0)
	if n > 0 {
		start = int32(fastrandn(uint32(n)))
	}
	return &mapIter{
		keys:     h.keys,
		vals:     h.vals,
		ctrl:     h.ctrl,
		start:    start,
		n:        n,
		clearSeq: h.clearSeq,
	}
}

// mapIterNext returns the next full slot, skipping tombstones.
// After clear(m) during range, iteration stops (issue70189 / issue59411).
func mapIterNext(h *hmap, it *mapIter) (key, val any, ok bool) {
	if it == nil || it.n == 0 {
		return nil, nil, false
	}
	if h != nil && it.clearSeq != h.clearSeq {
		return nil, nil, false
	}
	for it.i < it.n {
		idx := (it.start + it.i) % it.n
		it.i++
		if ctrlFull(it.ctrl[idx]) {
			return it.keys[idx], it.vals[idx], true
		}
	}
	return nil, nil, false
}

// mapKeyHash hashes a boxed key mixed with seed. Uncomparable dynamic types
// panic directly (no defer/recover on the hot path). Per-type helpers keep
// non-defaultable assert locals scoped to one frame (codegen rejects
// uninitialized $go.string locals).
func mapKeyHash(key any, seed uint32) uint32 {
	if key == nil {
		return seed
	}
	if h, ok := hashBool(key, seed); ok {
		return h
	}
	if h, ok := hashInt(key, seed); ok {
		return h
	}
	if h, ok := hashInt64(key, seed); ok {
		return h
	}
	if h, ok := hashUint(key, seed); ok {
		return h
	}
	if h, ok := hashUint64(key, seed); ok {
		return h
	}
	if h, ok := hashFloat32(key, seed); ok {
		return h
	}
	if h, ok := hashFloat64(key, seed); ok {
		return h
	}
	if h, ok := hashComplex64(key, seed); ok {
		return h
	}
	if h, ok := hashComplex128(key, seed); ok {
		return h
	}
	if h, ok := hashString(key, seed); ok {
		return h
	}
	return mapKeyHashSlow(key, seed)
}

// mapKeyHashSlow hashes pointers, chans, structs, arrays, and interface keys
// (and named scalars that missed the type-assert cascade). Panics directly
// on unhashable dynamic types — no defer/recover.
func mapKeyHashSlow(key any, seed uint32) uint32 {
	t := ReflectType(key)
	if t == nil {
		return mix32(seed, 0)
	}
	data := ReflectData(key)
	switch t.Kind() {
	case 22, 26: // Pointer, UnsafePointer
		return hashPtrIdentity(data, seed)
	case 18: // Chan
		return hashObjIdentity(data, seed)
	case 25: // Struct
		return hashTypeValue(t.ID(), data, seed)
	case 17: // Array
		return hashTypeValue(t.ID(), data, seed)
	case 20: // Interface (dynamic type is never interface for empty any;
		// still handle nested iface fields / non-empty iface map keys).
		return hashIfaceData(data, seed)
	case 23, 21, 19: // Slice, Map, Func
		panicUnhashable(t)
	default:
		// Named scalar kinds that failed key.(T) — hash via Reflect unbox.
		return hashScalarByKind(t, data, seed)
	}
	return mix32(seed, 0) // unreachable
}

func panicUnhashable(t *Rtype) {
	name := ReflectTypeName(t)
	if name == "" {
		name = "<unknown>"
	}
	throwPanic(panicErr("runtime error: hash of unhashable type " + name))
}

// hashIfaceData hashes an interface data word (the iface itself stored as
// a struct field or non-empty interface map key). Nil → mix(seed,0);
// otherwise mix type id with the dynamic value hash.
func hashIfaceData(data unsafe.Pointer, seed uint32) uint32 {
	if data == nil {
		return mix32(seed, 0)
	}
	iface := ReflectIfaceFromData(data)
	if iface == nil {
		return mix32(seed, 0)
	}
	t := ReflectType(iface)
	if t == nil {
		return mix32(seed, 0)
	}
	switch t.Kind() {
	case 23, 21, 19: // Slice, Map, Func
		panicUnhashable(t)
	}
	inner := mapKeyHash(iface, seed)
	return mix32(inner, uint32(t.ID()))
}

func hashScalarByKind(t *Rtype, data unsafe.Pointer, seed uint32) uint32 {
	switch t.Kind() {
	case 1: // Bool
		if ReflectUnboxI32(data) != 0 {
			return mix32(seed, 1)
		}
		return mix32(seed, 0)
	case 2, 3, 4, 5: // Int, Int8, Int16, Int32
		return mix32(seed, uint32(ReflectUnboxI32(data)))
	case 6: // Int64
		x := uint64(ReflectUnboxI64(data))
		return mix32(mix32(seed, uint32(x)), uint32(x>>32))
	case 7, 8, 9, 10, 12: // Uint*, Uintptr
		return mix32(seed, uint32(ReflectUnboxI32(data)))
	case 11: // Uint64
		x := uint64(ReflectUnboxI64(data))
		return mix32(mix32(seed, uint32(x)), uint32(x>>32))
	case 13: // Float32
		return mix32(seed, f32hash(ReflectUnboxF32(data)))
	case 14: // Float64
		return mix32(seed, f64hash(ReflectUnboxF64(data)))
	case 15: // Complex64
		c := ReflectComplex64(data)
		return mix32(seed, f32hash(float32(real(c)))) ^ (f32hash(float32(imag(c))) * 0x01000193)
	case 16: // Complex128
		c := ReflectComplex128(data)
		return mix32(seed, f64hash(real(c))) ^ (f64hash(imag(c)) * 0x01000193)
	case 24: // String
		return strhash(ReflectString(data), seed)
	}
	// Unknown comparable — treat as identity of the data word.
	return hashObjIdentity(data, seed)
}

// hashPtrIdentity hashes a pointer data word consistently with $go.fatPtrEq:
// nil → mix(seed,0); fat $go.ptr.* → mix(seed, objId(base), index);
// object pointer → mix(seed, objId(ptr)).
func hashPtrIdentity(data unsafe.Pointer, seed uint32) uint32 {
	if data == nil {
		return mix32(seed, 0)
	}
	if base, index, ok := FatPtrBaseIndex(data); ok {
		return mix32(mix32(seed, uint32(objId(base))), uint32(index))
	}
	return mix32(seed, uint32(objId(data)))
}

// hashObjIdentity hashes a non-fat GC reference (chan, object pointer).
func hashObjIdentity(data unsafe.Pointer, seed uint32) uint32 {
	if data == nil {
		return mix32(seed, 0)
	}
	return mix32(seed, uint32(objId(data)))
}

// objId is a host import (JS WeakMap). Nil → 0; otherwise a stable i32 id.
// Reachability-gated: only imported when map hashing of pointers is live.
func objId(ref unsafe.Pointer) int32

// hashTypeValue hashes a struct/array data word via $go.dispatchHash(id, data, seed).
// Body-less: desc fills when struct/array map keys (or nested fields) are live.
func hashTypeValue(id int32, data unsafe.Pointer, seed uint32) uint32

// mix32 is a Murmur3-style fmix32 avalanche of seed^x.
func mix32(seed, x uint32) uint32 {
	h := seed ^ x
	h ^= h >> 16
	h *= 0x85ebca6b
	h ^= h >> 13
	h *= 0xc2b2ae35
	h ^= h >> 16
	return h
}

func hashBool(key any, seed uint32) (uint32, bool) {
	x, ok := key.(bool)
	if !ok {
		return 0, false
	}
	if x {
		return mix32(seed, 1), true
	}
	return mix32(seed, 0), true
}

func hashInt(key any, seed uint32) (uint32, bool) {
	if x, ok := key.(int); ok {
		return mix32(seed, uint32(x)), true
	}
	if x, ok := key.(int8); ok {
		return mix32(seed, uint32(uint8(x))), true
	}
	if x, ok := key.(int16); ok {
		return mix32(seed, uint32(uint16(x))), true
	}
	if x, ok := key.(int32); ok {
		return mix32(seed, uint32(x)), true
	}
	t := ReflectType(key)
	if t == nil {
		return 0, false
	}
	switch t.Kind() {
	case 2, 3, 4, 5: // Int, Int8, Int16, Int32
		return mix32(seed, uint32(ReflectUnboxI32(ReflectData(key)))), true
	}
	return 0, false
}

func hashInt64(key any, seed uint32) (uint32, bool) {
	x, ok := key.(int64)
	if !ok {
		return 0, false
	}
	u := uint64(x)
	return mix32(mix32(seed, uint32(u)), uint32(u>>32)), true
}

func hashUint(key any, seed uint32) (uint32, bool) {
	if x, ok := key.(uint); ok {
		return mix32(seed, uint32(x)), true
	}
	if x, ok := key.(uint8); ok {
		return mix32(seed, uint32(x)), true
	}
	if x, ok := key.(uint16); ok {
		return mix32(seed, uint32(x)), true
	}
	if x, ok := key.(uint32); ok {
		return mix32(seed, x), true
	}
	if x, ok := key.(uintptr); ok {
		return mix32(seed, uint32(x)), true
	}
	// Named uint kinds (json map[u8]string) fail key.(uint8) — hash by rtype kind.
	t := ReflectType(key)
	if t == nil {
		return 0, false
	}
	switch t.Kind() {
	case 7, 8, 9, 10, 12: // Uint, Uint8, Uint16, Uint32, Uintptr
		return mix32(seed, uint32(ReflectUnboxI32(ReflectData(key)))), true
	}
	return 0, false
}

func hashUint64(key any, seed uint32) (uint32, bool) {
	x, ok := key.(uint64)
	if !ok {
		return 0, false
	}
	return mix32(mix32(seed, uint32(x)), uint32(x>>32)), true
}

func hashFloat32(key any, seed uint32) (uint32, bool) {
	x, ok := key.(float32)
	if !ok {
		return 0, false
	}
	return mix32(seed, f32hash(x)), true
}

func hashFloat64(key any, seed uint32) (uint32, bool) {
	x, ok := key.(float64)
	if !ok {
		return 0, false
	}
	return mix32(seed, f64hash(x)), true
}

func hashString(key any, seed uint32) (uint32, bool) {
	if x, ok := key.(string); ok {
		return strhash(x, seed), true
	}
	// Named string types (json stringKind map keys) fail key.(string) but
	// still carry string data — hash by kind so MapIndex does not fall through
	// to iface.eq's bare ref.cast $go.string (Zero may box).
	t := ReflectType(key)
	if t == nil || t.Kind() != 24 { // reflect.String
		return 0, false
	}
	return strhash(ReflectString(ReflectData(key)), seed), true
}

func hashComplex64(key any, seed uint32) (uint32, bool) {
	x, ok := key.(complex64)
	if !ok {
		return 0, false
	}
	return mix32(seed, f32hash(real(x))) ^ (f32hash(imag(x)) * 0x01000193), true
}

func hashComplex128(key any, seed uint32) (uint32, bool) {
	x, ok := key.(complex128)
	if !ok {
		return 0, false
	}
	return mix32(seed, f64hash(real(x))) ^ (f64hash(imag(x)) * 0x01000193), true
}

func f32hash(f float32) uint32 {
	u := f32bits(f)
	// NaN: exp all 1s, mantissa nonzero. ±0 → 0. Avoids f32.eq/ne (codegen).
	abs := u & 0x7fffffff
	if abs > 0x7f800000 {
		return fastrand()
	}
	if abs == 0 {
		return 0
	}
	return u
}

func f64hash(f float64) uint32 {
	u := f64bits(f)
	abs := u &^ (uint64(1) << 63)
	if abs > 0x7ff0000000000000 {
		return fastrand()
	}
	if abs == 0 {
		return 0
	}
	return uint32(u) ^ uint32(u>>32)
}

// strhash hashes the string bytes (len from the header).
func strhash(s string, seed uint32) uint32 {
	h := seed
	n := len(s)
	for i := 0; i < n; i++ {
		h ^= uint32(s[i])
		h *= 0x01000193 // FNV-1a prime
	}
	h ^= uint32(n)
	return h
}

// f32bits / f64bits are body-less; codegen fills reinterpret (design 12 nosuspend).
//
//go:wasmgc nosuspend
func f32bits(f float32) uint32

//go:wasmgc nosuspend
func f64bits(f float64) uint64
