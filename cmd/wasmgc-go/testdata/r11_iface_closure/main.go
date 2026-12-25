package main

import "encoding/json"

type Box interface{ Tag() string }

type Val struct {
	V int            `json:"V"`
	M map[string]int `json:"M"`
}

func (Val) Tag() string { return "val" }

func main() {
	var captured Box = Val{V: 8, M: map[string]int{"b": 3}}
	fn := func() any { return captured }
	b, err := json.Marshal(fn())
	if err != nil {
		panic(err)
	}
	if string(b) != `{"V":8,"M":{"b":3}}` {
		panic(string(b))
	}
	println("r11 iface closure ok")
}
