package main

import (
	"fmt"
	"reflect"
)

type T [2]int

type S struct{ A [2]int }

// Regression: Slice/Slice3 on arrays of arrays, named arrays, and structs with
// array fields must share the backing store and return real elements (not
// empty dyn containers when []Elem was missing from the closed universe).
func main() {
	a := [3][2]int{{1, 2}, {3, 4}, {5, 6}}
	sa := reflect.ValueOf(&a).Elem().Slice(1, 3)
	if sa.Len() != 2 || sa.Index(0).Len() != 2 || sa.Index(0).Index(0).Int() != 3 {
		fmt.Println("aa fail", sa.Len(), sa.Index(0).Interface())
		return
	}
	sa.Index(0).Index(0).SetInt(9)
	if a[1][0] != 9 {
		fmt.Println("aa write fail", a)
		return
	}

	b := [3]T{{1, 2}, {3, 4}, {5, 6}}
	sb := reflect.ValueOf(&b).Elem().Slice3(1, 3, 3)
	if sb.Len() != 2 || sb.Cap() != 2 || sb.Index(0).Index(1).Int() != 4 {
		fmt.Println("named fail", sb.Len(), sb.Cap(), sb.Index(0).Interface())
		return
	}
	sb.Index(0).Index(0).SetInt(8)
	if b[1][0] != 8 {
		fmt.Println("named write fail", b)
		return
	}

	c := [2][2][1]int{{{1}, {2}}, {{3}, {4}}}
	sc := reflect.ValueOf(&c).Elem().Slice(0, 1)
	if sc.Len() != 1 || sc.Index(0).Index(1).Index(0).Int() != 2 {
		fmt.Println("aaa fail", sc.Index(0).Interface())
		return
	}

	d := [2]S{{A: [2]int{1, 2}}, {A: [2]int{3, 4}}}
	sd := reflect.ValueOf(&d).Elem().Slice(1, 2)
	if sd.Len() != 1 || sd.Index(0).Field(0).Index(0).Int() != 3 {
		fmt.Println("structarr fail", sd.Index(0).Interface())
		return
	}
	sd.Index(0).Field(0).Index(0).SetInt(7)
	if d[1].A[0] != 7 {
		fmt.Println("structarr write fail", d)
		return
	}

	fmt.Println("ok")
}
