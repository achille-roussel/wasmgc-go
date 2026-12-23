package main

import "reflect"

func main() {
	typ := reflect.TypeOf([3][2]int{})
	p := reflect.New(typ)
	elem := p.Elem()
	want := [3][2]int{{1, 2}, {3, 4}, {5, 6}}
	elem.Set(reflect.ValueOf(want))
	got := elem.Interface().([3][2]int)
	ok := true
	for i := 0; i < 3; i++ {
		for j := 0; j < 2; j++ {
			if got[i][j] != want[i][j] {
				ok = false
			}
		}
	}
	if !ok {
		println("FAIL", got[0][0], got[0][1], got[1][0], got[1][1], got[2][0], got[2][1])
		return
	}
	// Index/Set path after New must also retain nested zeros then writes.
	p2 := reflect.New(typ)
	e2 := p2.Elem()
	e2.Index(1).Index(0).SetInt(42)
	if e2.Index(1).Index(0).Int() != 42 || e2.Index(0).Index(0).Int() != 0 {
		println("FAIL index", e2.Index(1).Index(0).Int(), e2.Index(0).Index(0).Int())
		return
	}
	println("ok")
}
