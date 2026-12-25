package main

import "reflect"

type Pair[T any] struct {
	A T
	B int
}

func main() {
	t1 := reflect.TypeFor[Pair[[]byte]]()
	s1 := t1.Field(0).Type.String()
	if s1 != "[]uint8" {
		panic("Pair[[]byte]: " + s1)
	}
	t2 := reflect.TypeFor[[]Pair[string]]()
	s2 := t2.Elem().Field(0).Type.String()
	if s2 != "string" {
		panic("[]Pair[string]: " + s2)
	}
	println("r11 typefor generic ok")
}
