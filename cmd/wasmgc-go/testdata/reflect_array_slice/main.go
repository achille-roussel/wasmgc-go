package main

import "reflect"

type T [2]int

func check(name string, got, want int64) {
	if got != want {
		println("BUG", name, "got", got, "want", want)
	} else {
		println("ok", name, got)
	}
}

func main() {
	var a [3][2]int
	a[0] = [2]int{1, 2}
	a[1] = [2]int{3, 4}
	a[2] = [2]int{5, 6}
	s := reflect.ValueOf(&a).Elem().Slice(1, 3)
	check("aoa len", int64(s.Len()), 2)
	check("aoa[0] len", int64(s.Index(0).Len()), 2)
	check("aoa[0][0]", s.Index(0).Index(0).Int(), 3)
	s.Index(0).Index(0).SetInt(99)
	check("aoa writeback", int64(a[1][0]), 99)

	var b [3]T
	b[0] = T{10, 11}
	b[1] = T{12, 13}
	b[2] = T{14, 15}
	s2 := reflect.ValueOf(&b).Elem().Slice(0, 2)
	check("named len", int64(s2.Len()), 2)
	check("named[1] len", int64(s2.Index(1).Len()), 2)
	check("named[1][1]", s2.Index(1).Index(1).Int(), 13)

	var c [2][2][1]int
	c[0][0][0] = 7
	c[1][1][0] = 8
	s3 := reflect.ValueOf(&c).Elem().Slice(1, 2)
	check("deep len", int64(s3.Len()), 1)
	check("deep[0][1][0]", s3.Index(0).Index(1).Index(0).Int(), 8)

	var d [2]struct{ A [2]int }
	d[0].A = [2]int{20, 21}
	d[1].A = [2]int{22, 23}
	s4 := reflect.ValueOf(&d).Elem().Slice(0, 2)
	check("structarr len", int64(s4.Len()), 2)
	check("structarr[1].A len", int64(s4.Index(1).Field(0).Len()), 2)
	check("structarr[1].A[0]", s4.Index(1).Field(0).Index(0).Int(), 22)

	s5 := reflect.ValueOf(&a).Elem().Slice3(0, 1, 2)
	check("slice3 len", int64(s5.Len()), 1)
	check("slice3 cap", int64(s5.Cap()), 2)
	check("slice3[0][1]", s5.Index(0).Index(1).Int(), 2)
}
