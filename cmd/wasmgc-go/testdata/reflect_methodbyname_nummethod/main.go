package main

import "reflect"

type T struct{}

func (T) Keep() int { return 7 }
func (T) Drop() int { return 99 }

func main() {
	v := reflect.ValueOf(T{})
	m := v.MethodByName("Keep")
	if !m.IsValid() {
		println("missing Keep")
		return
	}
	println(m.Interface().(func() int)())
	// NumMethod enumerates the method set: keep-all, including Drop.
	println(v.NumMethod())
	println(reflect.TypeOf(T{}).NumMethod())
	m2 := v.MethodByName("Drop")
	if !m2.IsValid() {
		println("missing Drop")
		return
	}
	println(m2.Interface().(func() int)())
}
