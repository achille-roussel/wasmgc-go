package main

import "reflect"

type T struct{}

// Keep is looked up by constant MethodByName — must stay live.
func (T) Keep() int { return 7 }

// Drop is never called directly or via a constant MethodByName name.
// With only MethodByName("Keep") reachable, the linker must prune Drop
// (and its reflect method-table entry) from the Wasm module.
func (T) Drop() int { return 99 }

func main() {
	v := reflect.ValueOf(T{})
	m := v.MethodByName("Keep")
	if !m.IsValid() {
		println("missing Keep")
		return
	}
	fn := m.Interface().(func() int)
	println(fn())
}
