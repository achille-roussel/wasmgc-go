package main

import "reflect"

type T struct{}

func (T) Keep() int { return 7 }
func (T) Drop() int { return 99 }

func main() {
	v := reflect.ValueOf(T{})
	// Escaping MethodByName (method value) is a conservative keep-all case.
	fn := v.MethodByName
	m := fn("Keep")
	if !m.IsValid() {
		println("missing Keep")
		return
	}
	println(m.Interface().(func() int)())

	m2 := fn("Drop")
	if !m2.IsValid() {
		println("missing Drop")
		return
	}
	println(m2.Interface().(func() int)())
}
