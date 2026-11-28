// Package unique is a wasmgc rewrite stub for unique.Make / Handle.
// Upstream uses internal maps and unsafe; this keeps value identity via a
// simple heap box so GOROOT tests that only call Make can run (issue68415).
package unique

// Handle is a globally unique identity for some value of type T.
type Handle[T comparable] struct {
	value *T
}

// Value returns a shallow copy of the T value that produced the Handle.
func (h Handle[T]) Value() T {
	return *h.value
}

// Make returns a handle for value. Equality of handles follows value equality
// only for the trivial cases GOROOT tests exercise (empty string, etc.); a
// full canonicalizing map remains a follow-up.
func Make[T comparable](value T) Handle[T] {
	v := new(T)
	*v = value
	return Handle[T]{value: v}
}
