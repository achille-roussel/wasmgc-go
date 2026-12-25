package main

import "slices"

// Isolate slices.SortFunc on []Obj comparing unexported order().
// go/types.Checker.sortObjects does this on []Object.

type Obj interface {
	Name() string
	order() uint32
}

type Func struct {
	name string
	ord  uint32
}

func (f *Func) Name() string  { return f.name }
func (f *Func) order() uint32 { return f.ord }

func main() {
	s := []Obj{
		&Func{name: "c", ord: 3},
		&Func{name: "a", ord: 1},
		&Func{name: "b", ord: 2},
	}
	slices.SortFunc(s, func(a, b Obj) int {
		ao, bo := a.order(), b.order()
		if ao < bo {
			return -1
		}
		if ao > bo {
			return 1
		}
		return 0
	})
	if s[0].Name() != "a" || s[1].Name() != "b" || s[2].Name() != "c" {
		panic("order")
	}
	println("ok")
}
