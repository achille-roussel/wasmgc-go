package main

import "reflect"

func main() {
	// Zero-sized element slices may use len/cap beyond 1<<26 (host Go allocates
	// no backing store). Round 10 must not reject these in shared MakeSlice checks.
	st := reflect.TypeOf([]struct{}(nil))
	const n = 1 << 29
	v := reflect.MakeSlice(st, n, n)
	if v.Len() != n || v.Cap() != n {
		panic("zero-size MakeSlice len/cap")
	}
	// Non-zero elem types must still panic on oversized len.
	stInt := reflect.TypeOf([]int(nil))
	func() {
		defer func() {
			if recover() == nil {
				panic("want MakeSlice panic on oversized []int")
			}
		}()
		_ = reflect.MakeSlice(stInt, n, n)
	}()
	println("ok")
}
