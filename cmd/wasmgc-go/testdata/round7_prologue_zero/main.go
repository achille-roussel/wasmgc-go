// run

package main

// Value struct read before write must keep a real zero (including nested array).
type Box struct {
	N int
	A [4]byte
}

func useZero() {
	var b Box
	if b.N != 0 || b.A[0] != 0 || b.A[3] != 0 {
		panic("zero")
	}
	println(b.N)
}

// Pointer temps must not allocate a value zero; nil deref must panic.
func nilDeref() {
	defer func() {
		if recover() == nil {
			panic("want nil panic")
		}
		println("caught")
	}()
	var p *Box
	_ = p.N
}

// Reassign pointer to nil mid-function must still panic.
func reassignNil() {
	defer func() {
		if recover() == nil {
			panic("want nil panic")
		}
		println("caught2")
	}()
	p := &Box{N: 1}
	println(p.N)
	p = nil
	_ = p.N
}

func main() {
	useZero()
	nilDeref()
	reassignNil()
}
