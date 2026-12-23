package main

import (
	"os"
	"unique"
)

type namedString string

type pair struct {
	A int
	B string
}

func fail(msg string) {
	println("FAIL " + msg)
	os.Exit(1)
}

func main() {
	h1 := unique.Make("hello")
	h2 := unique.Make("hello")
	h3 := unique.Make("world")
	if h1 != h2 {
		fail("string intern")
	}
	if h1 == h3 {
		fail("string distinct")
	}
	if h1.Value() != "hello" || h3.Value() != "world" {
		fail("string Value")
	}

	p1 := unique.Make(pair{A: 1, B: "x"})
	p2 := unique.Make(pair{A: 1, B: "x"})
	p3 := unique.Make(pair{A: 2, B: "x"})
	if p1 != p2 {
		fail("struct intern")
	}
	if p1 == p3 {
		fail("struct distinct")
	}
	if p1.Value().A != 1 || p1.Value().B != "x" {
		fail("struct Value")
	}

	a1 := unique.Make([2]int{3, 4})
	a2 := unique.Make([2]int{3, 4})
	a3 := unique.Make([2]int{3, 5})
	if a1 != a2 {
		fail("array intern")
	}
	if a1 == a3 {
		fail("array distinct")
	}
	if a1.Value()[0] != 3 || a1.Value()[1] != 4 {
		fail("array Value")
	}

	n1 := unique.Make(namedString("hello"))
	n2 := unique.Make(namedString("hello"))
	if n1 != n2 {
		fail("named intern")
	}
	if n1.Value() != namedString("hello") {
		fail("named Value")
	}
	// Distinct named type must not share the string intern table.
	if any(h1) == any(n1) {
		fail("named vs string must differ")
	}

	// Pointer keys: two fat pointers to the same variable must intern equal.
	x := 1
	p := &x
	var q *int = &x
	if p != q {
		fail("concrete pointer eq")
	}
	up1 := unique.Make(p)
	up2 := unique.Make(q)
	if up1 != up2 {
		fail("unique.Make pointer intern")
	}
	y := 1
	up3 := unique.Make(&y)
	if up1 == up3 {
		fail("unique.Make distinct pointers")
	}

	type holder struct{ P *int }
	cell := 7
	hp1 := unique.Make(holder{P: &cell})
	cellPtr := &cell
	hp2 := unique.Make(holder{P: cellPtr})
	if hp1 != hp2 {
		fail("unique.Make struct-with-pointer intern")
	}

	// map[*int] must treat equal fat pointers as the same key.
	m := make(map[*int]int)
	m[p] = 42
	if m[q] != 42 {
		fail("map[*int] equal fat pointers")
	}
	m[q] = 99
	if m[p] != 99 || len(m) != 1 {
		fail("map[*int] overwrite via equal fat pointer")
	}

	println("ok")
}
