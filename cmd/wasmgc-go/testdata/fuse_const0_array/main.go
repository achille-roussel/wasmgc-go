package main

import "fmt"

type S struct{ arr [3]int32 }

func main() {
	// Regression for Round 5 peephole: i32.const 0 (compare or index) must
	// not fuse with i32.eq across struct.get/array.get into i32.eqz.
	sp := &S{}
	sp.arr[1] = 1
	sv := S{}
	sv.arr[1] = 1
	a := []int{0, 1, 2}

	fmt.Println(0 == sp.arr[0])
	fmt.Println(0 != sp.arr[0])
	fmt.Println(0 == sv.arr[0])
	fmt.Println(0 != sv.arr[0])
	fmt.Println(0 == len(a))
	fmt.Println(0 != len(a))
	fmt.Println(0 == cap(a))
	fmt.Println(0 != cap(a))
	if 0 == sp.arr[0] {
		fmt.Println("if-eq")
	}
	if 0 != sp.arr[1] {
		fmt.Println("if-ne")
	}
}
