// overlay of go1.27.4 hash/maphash/maphash.go
// wasmgc: pure-Go hash; no go:linkname to runtime.rand/memhash, no
// abi.EscapeNonString / maps.Use64BitHash (rewrite stubs lack those).

package maphash

import (
	"hash"
	"math"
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
		return mix64(s, uint64(math.Float32bits(x)))
	case float64:
		return mix64(s, math.Float64bits(x))
	case complex64:
		return mix64(mix64(s, uint64(math.Float32bits(real(x)))), uint64(math.Float32bits(imag(x))))
	case complex128:
		return mix64(mix64(s, math.Float64bits(real(x))), math.Float64bits(imag(x)))
	default:
		// Rare path: keep seed-dependent so distinct calls still mix.
		return mix64(s, 0x9e3779b97f4a7c15)
	}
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

// Seeded FNV-1a 64-bit.
func fnv1a(buf []byte, seed uint64) uint64 {
	h := seed ^ 14695981039346656037
	for _, c := range buf {
		h ^= uint64(c)
		h *= 1099511628211
	}
	return h
}

func fnv1aString(s string, seed uint64) uint64 {
	h := seed ^ 14695981039346656037
	for i := 0; i < len(s); i++ {
		h ^= uint64(s[i])
		h *= 1099511628211
	}
	return h
}
