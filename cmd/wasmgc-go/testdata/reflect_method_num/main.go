package main

import "reflect"

type T struct{}

func (T) Keep() int { return 7 }
func (T) Drop() int { return 99 }

func main() {
	v := reflect.ValueOf(T{})
	n := v.NumMethod()
	println(n)
	// Method(i) enumeration requires retaining exported methods.
	sum := 0
	for i := 0; i < n; i++ {
		m := v.Method(i)
		sum += m.Interface().(func() int)()
	}
	println(sum)
}
