package main

import "hash/maphash"

func main() {
	seed := maphash.MakeSeed()
	a := maphash.String(seed, "hello")
	b := maphash.String(seed, "hello")
	c := maphash.String(seed, "world")
	if a != b {
		panic("same string different hash")
	}
	if a == c {
		panic("different strings same hash")
	}
	var h maphash.Hash
	h.SetSeed(seed)
	h.WriteString("hel")
	h.WriteString("lo")
	if h.Sum64() != a {
		panic("incremental mismatch")
	}
	maphash.WriteComparable(&h, int64(42))
	_ = h.Sum64()
	println("ok")
}
