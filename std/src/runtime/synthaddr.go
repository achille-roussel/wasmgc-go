package runtime

import "unsafe"

// Synthetic pointer addresses for reflect.Value.Pointer / fmt %p.
// Wasm GC has no integer address space; invent stable uintptrs so consecutive
// array element pointers differ by the Go element size (fixedbugs/bug260).
//
// &arr[i] for struct/array elems is an object pointer (the element ref), not a
// fat pointer — lower.NoteElemAddr records baseID+index*elemsize keyed by that
// element so Pointer/%p can still recover the packing delta.
//
// Kept in this file (not rtype.go) so EnsureMaps' typecheck of rtype.go does
// not see map[unsafe.Pointer] and keep every hash* (TestSpecializeMapHashesIntOnly).
// Map keys use the map runtime's iface-boxed equality — not unsafe.Pointer ==,
// which ref.cast→eqref traps on non-eq anyrefs (bug257 / crypto).
var (
	synthBaseIDs   map[unsafe.Pointer]uintptr
	synthElemAddrs map[unsafe.Pointer]uintptr
	nextSynthBase  uintptr = 0x1000
)

// SynthBaseID returns a stable non-zero identity for a heap object used as a
// fat-pointer base (or as a non-fat pointer value).
func SynthBaseID(base unsafe.Pointer) uintptr {
	if base == nil {
		return 0
	}
	if synthBaseIDs == nil {
		synthBaseIDs = make(map[unsafe.Pointer]uintptr)
	}
	if id, ok := synthBaseIDs[base]; ok {
		return id
	}
	id := nextSynthBase
	// Large stride so index*elemsize for one base cannot collide with the next.
	nextSynthBase += 1 << 20
	synthBaseIDs[base] = id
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
	if synthElemAddrs == nil {
		synthElemAddrs = make(map[unsafe.Pointer]uintptr)
	}
	synthElemAddrs[elem] = SynthPtrAddr(base, index, elemSize)
}

// LookupSynthAddr returns a previously NoteElemAddr'd synthetic address.
func LookupSynthAddr(p unsafe.Pointer) (uintptr, bool) {
	if p == nil || synthElemAddrs == nil {
		return 0, false
	}
	u, ok := synthElemAddrs[p]
	return u, ok
}
