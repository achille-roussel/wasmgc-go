package main

type holder struct{ P *int }

func main() {
	x := 42
	xp := &x
	s := holder{P: xp}
	if s.P == nil {
		println("BUG struct: nil")
	} else {
		println("struct", *s.P)
	}

	y := 7
	yp := &y
	a := [1]*int{yp}
	if a[0] == nil {
		println("BUG array: nil")
	} else {
		println("array", *a[0])
	}
}
