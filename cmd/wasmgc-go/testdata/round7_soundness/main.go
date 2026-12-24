// run

package main

type Inner struct{ X int }
type Outer struct{ Inner Inner }
type S struct{ X int }
type Box struct{ N int }

// Nested value struct named result: must allocate Inner, not null.
func nestedNamed() (o Outer) {
	o.Inner.X = 7
	return
}

func namedNaked() (r S) { return }

func switchNoDefault(k int) S {
	var s S
	switch k {
	case 1:
		s = S{X: 10}
	}
	return s
}

func gotoSkip(skip bool) S {
	var s S
	if skip {
		goto done
	}
	s = S{X: 10}
done:
	return s
}

func multiLHS() int {
	var s S
	s, s.X = S{X: 1}, 2
	return s.X
}

// Non-null proof must not leak from then-branch into else.
func ifBranchNil() {
	defer func() {
		if recover() == nil {
			panic("want nil panic")
		}
		println("caught-if")
	}()
	var p *Box
	q := &Box{N: 1}
	if false {
		_ = q.N // would prove q — must not leak into else
	} else {
		_ = p.N
	}
}

// Non-null proof from if must not survive p=nil in the other path join.
func ifAssignNil() {
	defer func() {
		if recover() == nil {
			panic("want nil panic")
		}
		println("caught-if-assign")
	}()
	p := &Box{N: 1}
	if true {
		p = nil
	}
	_ = p.N
}

// Short-circuit RHS proofs must not escape.
func andNil() {
	defer func() {
		if recover() == nil {
			panic("want nil panic")
		}
		println("caught-and")
	}()
	var p *Box
	q := &Box{N: 1}
	if q != nil && q.N > 0 {
		_ = q.N
	}
	_ = p.N
}

// Address-taken local: *pp = nil must still panic on p.N.
func addrTakenNil() {
	defer func() {
		if recover() == nil {
			panic("want nil panic")
		}
		println("caught-addr")
	}()
	p := &Box{N: 1}
	pp := &p
	_ = p.N
	*pp = nil
	_ = p.N
}

// Closure capture can assign nil.
func closureNil() {
	defer func() {
		if recover() == nil {
			panic("want nil panic")
		}
		println("caught-closure")
	}()
	p := &Box{N: 1}
	setnil := func() { p = nil }
	_ = p.N
	setnil()
	_ = p.N
}

var gp *Box

func globalNil() {
	defer func() {
		if recover() == nil {
			panic("want nil panic")
		}
		println("caught-global")
	}()
	gp = &Box{N: 1}
	_ = gp.N
	gp = nil
	_ = gp.N
}

// BCE must not apply when a closure shrinks s.
func bceClosureShrink() {
	defer func() {
		if recover() == nil {
			panic("want bounds panic")
		}
		println("caught-bce-closure")
	}()
	s := []int{1, 2, 3}
	shrink := func() { s = s[:0] }
	for i := range s {
		shrink()
		_ = s[i]
	}
}

var gs []int

func shrinkGlobal() { gs = gs[:0] }

func bceGlobalShrink() {
	defer func() {
		if recover() == nil {
			panic("want bounds panic")
		}
		println("caught-bce-global")
	}()
	gs = []int{1, 2, 3}
	for i := range gs {
		shrinkGlobal()
		_ = gs[i]
	}
}

func bceAddrTaken() {
	defer func() {
		if recover() == nil {
			panic("want bounds panic")
		}
		println("caught-bce-addr")
	}()
	s := []int{1, 2, 3}
	ps := &s
	for i := range s {
		*ps = nil
		_ = s[i]
	}
}

func bceShadowedLen() {
	defer func() {
		if recover() == nil {
			panic("want bounds panic")
		}
		println("caught-bce-len")
	}()
	len := func([]int) int { return 100 }
	s := []int{1}
	for i := 0; i < len(s); i++ {
		_ = s[i]
	}
}

func bceInnerRangeAssign() {
	defer func() {
		if recover() == nil {
			panic("want bounds panic")
		}
		println("caught-bce-inner")
	}()
	s := []int{1, 2, 3}
	for i := range s {
		for _, s = range [][]int{nil} {
		}
		_ = s[i]
	}
}

func checkSlice3Defer() {
	defer func() {
		if recover() == nil {
			panic("want bounds panic")
		}
		println("caught-slice3")
	}()
	s := []int{1, 2, 3}
	_ = s[1:2:10]
}

// goto into a label must not inherit a non-null proof from the fall-through path.
func fGoto(skip bool) {
	defer func() {
		if recover() == nil {
			panic("want nil panic")
		}
		println("caught-goto")
	}()
	var p *Box
	if skip {
		goto L
	}
	_ = p.N
L:
	_ = p.N
}

// break after p=nil must not let a later loop-body deref re-prove p for after-loop use.
func forBreakNil() {
	defer func() {
		if recover() == nil {
			panic("want nil panic")
		}
		println("caught-for-break")
	}()
	p := &Box{N: 1}
	for i := 0; i < 2; i++ {
		if i == 0 {
			p = nil
			break
		}
		_ = p.N
	}
	_ = p.N
}

// Same pattern with range.
func rangeBreakNil() {
	defer func() {
		if recover() == nil {
			panic("want nil panic")
		}
		println("caught-range-break")
	}()
	p := &Box{N: 1}
	s := []int{0, 1}
	for i := range s {
		if i == 0 {
			p = nil
			break
		}
		_ = p.N
	}
	_ = p.N
}

func main() {
	println(nestedNamed().Inner.X)
	println(namedNaked().X)
	println(switchNoDefault(2).X)
	println(gotoSkip(true).X)
	println(multiLHS())
	ifBranchNil()
	ifAssignNil()
	andNil()
	addrTakenNil()
	closureNil()
	globalNil()
	bceClosureShrink()
	bceGlobalShrink()
	bceAddrTaken()
	bceShadowedLen()
	bceInnerRangeAssign()
	checkSlice3Defer()
	fGoto(true)
	forBreakNil()
	rangeBreakNil()
}
