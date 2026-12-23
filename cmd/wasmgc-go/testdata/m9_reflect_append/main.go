package main

import "reflect"

func main() {
	st := reflect.TypeOf([]int(nil))
	s := reflect.MakeSlice(st, 0, 4)
	s = reflect.Append(s, reflect.ValueOf(1), reflect.ValueOf(2))
	if s.Len() != 2 || s.Cap() != 4 {
		println("FAIL cap", s.Len(), s.Cap())
		return
	}
	s = reflect.Append(s, reflect.ValueOf(3))
	if s.Len() != 3 || s.Cap() != 4 || s.Index(2).Int() != 3 {
		println("FAIL reuse", s.Len(), s.Cap(), s.Index(2).Int())
		return
	}
	extra := reflect.ValueOf([]int{4, 5})
	s = reflect.AppendSlice(s, extra)
	if s.Len() != 5 || s.Index(3).Int() != 4 || s.Index(4).Int() != 5 {
		println("FAIL slice", s.Len(), s.Index(3).Int(), s.Index(4).Int())
		return
	}
	println("ok", s.Len(), s.Cap())
}
