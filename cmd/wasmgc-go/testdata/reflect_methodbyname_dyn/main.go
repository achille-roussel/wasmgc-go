package main

import "reflect"

type T struct{}

func (T) Keep() int { return 7 }
func (T) Drop() int { return 99 }

func main() {
	// Non-constant MethodByName must retain all exported methods (Drop too).
	name := dynName("Keep")
	v := reflect.ValueOf(T{})
	m := v.MethodByName(name)
	if !m.IsValid() {
		println("missing Keep")
		return
	}
	println(m.Interface().(func() int)())

	m2 := v.MethodByName(dynName("Drop"))
	if !m2.IsValid() {
		println("missing Drop")
		return
	}
	println(m2.Interface().(func() int)())
}

// dynName is opaque to constant folding.
var sink string

func dynName(s string) string {
	sink = s
	return sink
}
