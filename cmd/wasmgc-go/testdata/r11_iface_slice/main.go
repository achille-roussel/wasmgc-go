package main

import "encoding/json"

type I interface{ Name() string }

type Arr struct {
	A string `json:"A"`
	B string `json:"B"`
}

func (a Arr) Name() string { return a.A }

//go:noinline
func stash(xs []I) []I { return xs }

func main() {
	xs := stash([]I{Arr{"p", "q"}})
	var a any = xs[0]
	b, err := json.Marshal(a)
	if err != nil {
		panic(err)
	}
	if string(b) != `{"A":"p","B":"q"}` {
		panic(string(b))
	}
	println("r11 iface slice ok")
}
