package main

import "encoding/json"

type I interface{ Tag() string }
type J interface{ Tag() string }

type MyMap map[string]int

func (m MyMap) Tag() string { return "map" }

type MapBox struct {
	M MyMap `json:"M"`
}

func (b MapBox) Tag() string { return "box" }

//go:noinline
func makeI() I { return MyMap{"z": 3} }

//go:noinline
func widenIJ(x I) J { return x }

//go:noinline
func widenJAny(x J) any { return x }

type Boxed interface{ Tag() string }

var g Boxed = MapBox{M: MyMap{"z": 3}}

//go:noinline
func toAny(x Boxed) any { return x }

func main() {
	a := widenJAny(widenIJ(makeI()))
	b, err := json.Marshal(a)
	if err != nil {
		panic(err)
	}
	if string(b) != `{"z":3}` {
		panic("widen: " + string(b))
	}

	b, err = json.Marshal(toAny(g))
	if err != nil {
		panic(err)
	}
	if string(b) != `{"M":{"z":3}}` {
		panic("global: " + string(b))
	}
	println("r11 iface widen call ok")
}
