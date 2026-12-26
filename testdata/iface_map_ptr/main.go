package main

// Isolate map[iface]* with interface key holding *T (pointer to struct).
// go/types.Checker.objDecl uses map[Object]int / map[Object]*declInfo.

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
	m := make(map[Obj]int)
	f := &Func{name: "f", ord: 1}
	m[f] = 42
	v, ok := m[f]
	if !ok || v != 42 {
		panic("lookup")
	}
	if _, ok := m[&Func{name: "g", ord: 2}]; ok {
		panic("false hit")
	}
	println("ok")
}
