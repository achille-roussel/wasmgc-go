package main

import "reflect"

type Pair[T any] struct {
	A T
	B int
}

type NeverSlice []Pair[string]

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
	t3 := reflect.TypeFor[NeverSlice]()
	s3 := t3.Elem().Field(0).Type.String()
	if s3 != "string" {
		panic("NeverSlice: " + s3)
	}
	println("r11 typefor generic ok")
}
