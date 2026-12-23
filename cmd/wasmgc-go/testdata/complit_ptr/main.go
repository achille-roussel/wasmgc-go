package main

import "fmt"

type holder struct{ P *int }

// Regression: a pointer variable used only inside a struct or array composite
// literal must keep its OpAddr materialization (escape analysis used to drop
// xp := &x and leave a nil field).
func main() {
	x := 42
	xp := &x
	s := holder{P: xp}
	if s.P == nil || *s.P != 42 {
		fmt.Println("struct fail", s.P == nil)
		return
	}

	y := 7
	yp := &y
	a := [1]*int{yp}
	if a[0] == nil || *a[0] != 7 {
		fmt.Println("array fail", a[0] == nil)
		return
	}
	fmt.Println("ok", *s.P, *a[0])
}
