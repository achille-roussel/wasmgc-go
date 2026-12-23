// Package unique is a wasmgc rewrite of unique.Make / Handle.
// Handles for equal comparable values share one canonical pointer so
// Make(a) == Make(b) when a == b.
package unique

import "sync"

// Handle is a globally unique identity for some value of type T.
type Handle[T comparable] struct {
	value *T
}

// Value returns a shallow copy of the T value that produced the Handle.
func (h Handle[T]) Value() T {
	return *h.value
}

// maps indexes a per-type intern table. Keys are typed nil pointers
// ((*T)(nil)), so each T gets its own map.
var maps sync.Map

type canonMap[T comparable] struct {
	mu sync.Mutex
	m  map[T]*T
}

// Make returns a globally unique handle for value. Handles compare equal
// if and only if the values used to produce them compare equal.
func Make[T comparable](value T) Handle[T] {
	key := any((*T)(nil))
	mi, ok := maps.Load(key)
	if !ok {
		mi, _ = maps.LoadOrStore(key, new(canonMap[T]))
	}
	cm := mi.(*canonMap[T])
	cm.mu.Lock()
	if cm.m == nil {
		cm.m = make(map[T]*T)
	}
	if p, ok := cm.m[value]; ok {
		cm.mu.Unlock()
		return Handle[T]{value: p}
	}
	p := new(T)
	*p = value
	cm.m[value] = p
	cm.mu.Unlock()
	return Handle[T]{value: p}
}
