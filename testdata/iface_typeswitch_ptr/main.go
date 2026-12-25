package main

// Isolate type switch / assert of interface → *Func.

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
	var o Obj = &Func{name: "f", ord: 1}
	switch x := o.(type) {
	case *Func:
		if x.Name() != "f" || x.order() != 1 {
			panic("switch fields")
		}
	default:
		panic("switch miss")
	}
	p, ok := o.(*Func)
	if !ok || p.Name() != "f" {
		panic("assert")
	}
	println("ok")
}
