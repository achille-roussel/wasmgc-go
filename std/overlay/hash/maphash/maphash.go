// overlay of go1.27.4 hash/maphash/maphash.go
// wasmgc: pure-Go hash; no go:linkname to runtime.rand/memhash, no
// abi.EscapeNonString / maps.Use64BitHash (rewrite stubs lack those).

package maphash

import (
	"hash"
	"math"
	"reflect"
	"sync"
)

// A Seed is a random value that selects the specific hash function
// computed by a [Hash].
type Seed struct {
	s uint64
}

// Bytes returns the hash of b with the given seed.
func Bytes(seed Seed, b []byte) uint64 {
	state := seed.s
	if state == 0 {
		panic("maphash: use of uninitialized Seed")
	}
	if len(b) > bufSize {
		b = b[:len(b):len(b)]
		for len(b) > bufSize {
			state = rthash(b[:bufSize], state)
			b = b[bufSize:]
		}
	}
	return rthash(b, state)
}

// String returns the hash of s with the given seed.
func String(seed Seed, s string) uint64 {
	state := seed.s
	if state == 0 {
		panic("maphash: use of uninitialized Seed")
	}
	for len(s) > bufSize {
		state = rthashString(s[:bufSize], state)
		s = s[bufSize:]
	}
	return rthashString(s, state)
}

// A Hash computes a seeded hash of a byte sequence.
type Hash struct {
	_     [0]func()
	seed  Seed
	state Seed
	buf   [bufSize]byte
	n     int
}

const bufSize = 128

func (h *Hash) initSeed() {
	if h.seed.s == 0 {
		seed := MakeSeed()
		h.seed = seed
		h.state = seed
	}
}

func (h *Hash) WriteByte(b byte) error {
	if h.n == len(h.buf) {
		h.flush()
	}
	h.buf[h.n] = b
	h.n++
	return nil
}

func (h *Hash) Write(b []byte) (int, error) {
	size := len(b)
	if h.n > 0 && h.n <= bufSize {
		k := copy(h.buf[h.n:], b)
		h.n += k
		if h.n < bufSize {
			return size, nil
		}
		b = b[k:]
		h.flush()
	}
	if len(b) > bufSize {
		h.initSeed()
		for len(b) > bufSize {
			h.state.s = rthash(b[:bufSize], h.state.s)
			b = b[bufSize:]
		}
	}
	copy(h.buf[:], b)
	h.n = len(b)
	return size, nil
}

func (h *Hash) WriteString(s string) (int, error) {
	size := len(s)
	if h.n > 0 && h.n <= bufSize {
		k := copy(h.buf[h.n:], s)
		h.n += k
		if h.n < bufSize {
			return size, nil
		}
		s = s[k:]
		h.flush()
	}
	if len(s) > bufSize {
		h.initSeed()
		for len(s) > bufSize {
			h.state.s = rthashString(s[:bufSize], h.state.s)
			s = s[bufSize:]
		}
	}
	copy(h.buf[:], s)
	h.n = len(s)
	return size, nil
}

func (h *Hash) Seed() Seed {
	h.initSeed()
	return h.seed
}

func (h *Hash) SetSeed(seed Seed) {
	if seed.s == 0 {
		panic("maphash: use of uninitialized Seed")
	}
	h.seed = seed
	h.state = seed
	h.n = 0
}

func (h *Hash) Reset() {
	h.initSeed()
	h.state = h.seed
	h.n = 0
}

func (h *Hash) flush() {
	if h.n != len(h.buf) {
		panic("maphash: flush of partially full buffer")
	}
	h.initSeed()
	h.state.s = rthash(h.buf[:h.n], h.state.s)
	h.n = 0
}

func (h *Hash) Sum64() uint64 {
	h.initSeed()
	return rthash(h.buf[:h.n], h.state.s)
}

func MakeSeed() Seed {
	var s uint64
	for {
		s = randUint64()
		if s != 0 {
			break
		}
	}
	return Seed{s: s}
}

func (h *Hash) Sum(b []byte) []byte {
	x := h.Sum64()
	return append(b,
		byte(x>>0),
		byte(x>>8),
		byte(x>>16),
		byte(x>>24),
		byte(x>>32),
		byte(x>>40),
		byte(x>>48),
		byte(x>>56))
}

func (h *Hash) Size() int { return 8 }

func (h *Hash) BlockSize() int { return len(h.buf) }

func (h *Hash) Clone() (hash.Cloner, error) {
	h.initSeed()
	r := *h
	return &r, nil
}

// Comparable returns the hash of comparable value v with the given seed.
func Comparable[T comparable](seed Seed, v T) uint64 {
	return comparableHash(v, seed)
}

// WriteComparable adds x to the data hashed by h.
func WriteComparable[T comparable](h *Hash, x T) {
	if h.n != 0 {
		writeComparable(h, h.n)
	}
	writeComparable(h, x)
}

func rthash(buf []byte, seed uint64) uint64 {
	return fnv1a(buf, seed)
}

func rthashString(s string, state uint64) uint64 {
	return fnv1aString(s, state)
}

var randState uint64 = 0x4d595df4d0f33173

func randUint64() uint64 {
	s := randState
	if s == 0 {
		s = 1
	}
	s ^= s << 13
	s ^= s >> 7
	s ^= s << 17
	randState = s
	return s
}

func writeComparable[T comparable](h *Hash, v T) {
	h.state.s = comparableHash(v, h.state)
}

func comparableHash[T comparable](v T, seed Seed) uint64 {
	s := seed.s
	switch x := any(v).(type) {
	case string:
		return rthashString(x, s)
	case bool:
		var b byte
		if x {
			b = 1
		}
		return rthash([]byte{b}, s)
	case int:
		return mix64(s, uint64(x))
	case int8:
		return mix64(s, uint64(uint8(x)))
	case int16:
		return mix64(s, uint64(uint16(x)))
	case int32:
		return mix64(s, uint64(uint32(x)))
	case int64:
		return mix64(s, uint64(x))
	case uint:
		return mix64(s, uint64(x))
	case uint8:
		return mix64(s, uint64(x))
	case uint16:
		return mix64(s, uint64(x))
	case uint32:
		return mix64(s, uint64(x))
	case uint64:
		return mix64(s, x)
	case uintptr:
		return mix64(s, uint64(x))
	case float32:
		return mix64(s, float32bits(x))
	case float64:
		return mix64(s, float64bits(x))
	case complex64:
		return mix64(mix64(s, float32bits(real(x))), float32bits(imag(x)))
	case complex128:
		return mix64(mix64(s, float64bits(real(x))), float64bits(imag(x)))
	default:
		// Named types, structs, arrays, pointers, interfaces: hash by value.
		rv := reflect.ValueOf(v)
		// Pointer identity must use the Go value (any(v)), not
		// reflect.Value.UnsafePointer(): ValueOf of a temporary &x boxes a
		// fresh ref each call, while interface == still treats them equal.
		if rv.Kind() == reflect.Pointer || rv.Kind() == reflect.UnsafePointer {
			s = mix64(s, uint64(rv.Kind()))
			if rv.IsNil() {
				return mix64(s, 0)
			}
			return mix64(s, pointerIdentity(any(v)))
		}
		return reflectHash(rv, s)
	}
}

// float32bits / float64bits normalize -0 to +0 so Comparable respects ==.
func float32bits(x float32) uint64 {
	if x == 0 {
		x = 0
	}
	return uint64(math.Float32bits(x))
}

func float64bits(x float64) uint64 {
	if x == 0 {
		x = 0
	}
	return math.Float64bits(x)
}

func reflectHash(v reflect.Value, s uint64) uint64 {
	if !v.IsValid() {
		return mix64(s, 0)
	}
	s = mix64(s, uint64(v.Kind()))
	switch v.Kind() {
	case reflect.Bool:
		var b byte
		if v.Bool() {
			b = 1
		}
		return rthash([]byte{b}, s)
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		return mix64(s, uint64(v.Int()))
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64, reflect.Uintptr:
		return mix64(s, v.Uint())
	case reflect.Float32, reflect.Float64:
		return mix64(s, float64bits(v.Float()))
	case reflect.Complex64, reflect.Complex128:
		c := v.Complex()
		return mix64(mix64(s, float64bits(real(c))), float64bits(imag(c)))
	case reflect.String:
		return rthashString(v.String(), s)
	case reflect.Pointer, reflect.UnsafePointer:
		// Value.Pointer() is a wasmgc placeholder (always 1 for non-nil heap
		// refs). Hash by boxing the pointer value itself: two conversions of
		// the same *T to unsafe.Pointer are not identity-stable on wasmgc, so
		// UnsafePointer cannot key the identity table (including unexported
		// fields, where this rewrite's Interface still returns the *T).
		if v.IsNil() {
			return mix64(s, 0)
		}
		return mix64(s, pointerIdentity(v.Interface()))
	case reflect.Array:
		n := v.Len()
		s = mix64(s, uint64(n))
		for i := 0; i < n; i++ {
			s = reflectHash(v.Index(i), s)
		}
		return s
	case reflect.Struct:
		n := v.NumField()
		s = mix64(s, uint64(n))
		for i := 0; i < n; i++ {
			s = reflectHash(v.Field(i), s)
		}
		return s
	case reflect.Interface:
		if v.IsNil() {
			return mix64(s, 0)
		}
		return reflectHash(v.Elem(), s)
	default:
		return mix64(s, 0x9e3779b97f4a7c15)
	}
}

// pointerIdentity assigns a stable uint64 to each distinct pointer value.
// Wasm GC has no integer addresses, so reflect.Value.Pointer cannot distinguish
// heap pointers; keys are compared with Go == (interface / unsafe.Pointer).
var (
	ptrIDMu sync.Mutex
	ptrIDs  = map[any]uint64{}
	ptrNext uint64 = 1
)

func pointerIdentity(p any) uint64 {
	if p == nil {
		return 0
	}
	ptrIDMu.Lock()
	defer ptrIDMu.Unlock()
	if id, ok := ptrIDs[p]; ok {
		return id
	}
	id := ptrNext
	ptrNext++
	ptrIDs[p] = id
	return id
}

func mix64(a, b uint64) uint64 {
	x := a ^ b
	x ^= x >> 33
	x *= 0xff51afd7ed558ccd
	x ^= x >> 33
	x *= 0xc4ceb9fe1a85ec53
	x ^= x >> 33
	return x
}

// Seeded FNV-1a 64-bit. Empty input must leave seed unchanged so a flush that
// empties the buffer (exact multiple of bufSize) matches a single Write of
// the same bytes (upstream memhash also returns seed for len==0).
func fnv1a(buf []byte, seed uint64) uint64 {
	if len(buf) == 0 {
		return seed
	}
	h := seed ^ 14695981039346656037
	for _, c := range buf {
		h ^= uint64(c)
		h *= 1099511628211
	}
	return h
}

func fnv1aString(s string, seed uint64) uint64 {
	if len(s) == 0 {
		return seed
	}
	h := seed ^ 14695981039346656037
	for i := 0; i < len(s); i++ {
		h ^= uint64(s[i])
		h *= 1099511628211
	}
	return h
}
