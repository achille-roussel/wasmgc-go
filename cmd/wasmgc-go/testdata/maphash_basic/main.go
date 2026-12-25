package main

import (
	"hash/maphash"
	"math"
)

type NS string
type NI int

type unexp struct {
	p *int
	s string
}

type unexpNest struct {
	u unexp
}

type unexpPP struct {
	p **int
}

func mustEq(name string, a, b uint64) {
	if a != b {
		panic(name)
	}
}

func mustNe(name string, a, b uint64) {
	if a == b {
		panic(name)
	}
}

func negFloat64() float64 {
	var z float64
	return -z
}

func negFloat32() float32 {
	var z float32
	return -z
}

func main() {
	seed := maphash.MakeSeed()
	a := maphash.String(seed, "hello")
	b := maphash.String(seed, "hello")
	c := maphash.String(seed, "world")
	mustEq("same string", a, b)
	mustNe("diff string", a, c)

	var h maphash.Hash
	h.SetSeed(seed)
	h.WriteString("hel")
	h.WriteString("lo")
	mustEq("incremental string", h.Sum64(), a)

	// Empty input leaves seed unchanged (exact bufSize flush → Sum64).
	var empty maphash.Hash
	empty.SetSeed(seed)
	emptySum := empty.Sum64()
	mustEq("empty Bytes", maphash.Bytes(seed, nil), emptySum)
	mustEq("empty String", maphash.String(seed, ""), emptySum)

	buf128 := make([]byte, 128)
	for i := range buf128 {
		buf128[i] = byte(i)
	}
	single128 := maphash.Bytes(seed, buf128)
	var h128 maphash.Hash
	h128.SetSeed(seed)
	h128.Write(buf128[:1])
	h128.Write(buf128[1:])
	mustEq("128 chunked vs single", h128.Sum64(), single128)

	buf256 := make([]byte, 256)
	for i := range buf256 {
		buf256[i] = byte(i * 3)
	}
	single256 := maphash.Bytes(seed, buf256)
	var h256 maphash.Hash
	h256.SetSeed(seed)
	h256.Write(buf256[:128])
	h256.Write(buf256[128:])
	mustEq("256 chunked vs single", h256.Sum64(), single256)

	var h256b maphash.Hash
	h256b.SetSeed(seed)
	h256b.Write(buf256[:1])
	h256b.Write(buf256[1:128])
	h256b.Write(buf256[128:])
	mustEq("256 1+127+128 vs single", h256b.Sum64(), single256)

	// -0.0 must hash like +0.0 (Comparable respects ==).
	mustEq("float64 ±0", maphash.Comparable(seed, 0.0), maphash.Comparable(seed, negFloat64()))
	mustEq("float32 ±0", maphash.Comparable(seed, float32(0)), maphash.Comparable(seed, negFloat32()))
	mustEq("complex128 ±0",
		maphash.Comparable(seed, complex(0, 0)),
		maphash.Comparable(seed, complex(negFloat64(), negFloat64())))
	mustEq("complex64 ±0",
		maphash.Comparable(seed, complex64(0)),
		maphash.Comparable(seed, complex64(complex(float64(negFloat32()), float64(negFloat32())))))
	_ = math.NaN() // kept imported; NaN != NaN so hashes need not match

	// Named types / structs / arrays / pointers must not all collide.
	mustNe("named string", maphash.Comparable(seed, NS("a")), maphash.Comparable(seed, NS("b")))
	mustNe("named int", maphash.Comparable(seed, NI(1)), maphash.Comparable(seed, NI(2)))
	mustNe("struct fields",
		maphash.Comparable(seed, struct{ A, B int }{1, 2}),
		maphash.Comparable(seed, struct{ A, B int }{2, 1}))
	mustNe("array order",
		maphash.Comparable(seed, [2]string{"a", ""}),
		maphash.Comparable(seed, [2]string{"", "a"}))
	x, y := 1, 2
	mustNe("pointers", maphash.Comparable(seed, &x), maphash.Comparable(seed, &y))
	mustEq("same pointer", maphash.Comparable(seed, &x), maphash.Comparable(seed, &x))

	// Unexported pointer fields: a == b must imply equal hashes. UnsafePointer
	// conversions are not identity-stable on wasmgc, so hashing must box *T.
	mustEq("unexported ptr field",
		maphash.Comparable(seed, unexp{&x, "a"}),
		maphash.Comparable(seed, unexp{&x, "a"}))
	mustEq("nested unexported ptr",
		maphash.Comparable(seed, unexpNest{unexp{&x, "a"}}),
		maphash.Comparable(seed, unexpNest{unexp{&x, "a"}}))
	px := &x
	mustEq("unexported **int",
		maphash.Comparable(seed, unexpPP{&px}),
		maphash.Comparable(seed, unexpPP{&px}))

	maphash.WriteComparable(&h, int64(42))
	_ = h.Sum64()
	println("ok")
}
