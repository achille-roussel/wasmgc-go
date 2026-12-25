package main

type M struct {
	Key interface{}
}

func later(f func()) { _ = f }

func check(e0 interface{}) {
	switch e := e0.(type) {
	case *M:
		later(func() { _ = e.Key })
		if e == nil {
			panic("case var nil after capture")
		}
		println("ok")
	}
}

func main() { check(&M{Key: "x"}) }
