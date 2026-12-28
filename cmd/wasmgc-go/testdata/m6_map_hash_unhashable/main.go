package main

type T struct {
	s []int
}

type A [2]func()

func check(k any) {
	defer func() {
		r := recover()
		if r == nil {
			println("nopanic")
			return
		}
		println(r.(error).Error())
	}()
	m := make(map[any]int)
	m[k] = 1
}

func lookup(k any) {
	defer func() {
		r := recover()
		if r == nil {
			println("nopanic")
			return
		}
		println(r.(error).Error())
	}()
	var m map[any]int
	_, _ = m[k]
}

func main() {
	check(T{})
	check(A{})
	check([1][]int{})
	lookup(T{})
	lookup(A{})
}
