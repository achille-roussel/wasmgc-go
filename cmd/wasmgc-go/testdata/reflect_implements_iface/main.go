package main

import "reflect"

type I interface{ M() string }
type J interface {
	M() string
	N() int
}
type L interface{ M() string }
type C int

func (C) M() string { return "c" }
func (C) N() int    { return 1 }

func main() {
	ti := reflect.TypeOf((*I)(nil)).Elem()
	tj := reflect.TypeOf((*J)(nil)).Elem()
	tl := reflect.TypeOf((*L)(nil)).Elem()
	ta := reflect.TypeOf((*any)(nil)).Elem()
	tc := reflect.TypeOf(C(0))
	// Positive iface→iface and concrete→iface.
	println(tj.Implements(ti))
	println(ti.Implements(tl))
	println(ti.Implements(ta))
	println(tc.Implements(ti))
	// Negative: I does not implement J (missing N).
	println(ti.Implements(tj))
}
