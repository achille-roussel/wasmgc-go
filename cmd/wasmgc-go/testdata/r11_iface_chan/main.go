package main

import "encoding/json"

type Box interface{ Tag() string }

type Val struct {
	V int            `json:"V"`
	M map[string]int `json:"M"`
}

func (Val) Tag() string { return "val" }

func main() {
	ch := make(chan Box, 1)
	ch <- Val{V: 5, M: map[string]int{"a": 2}}
	var a any = <-ch
	b, err := json.Marshal(a)
	if err != nil {
		panic(err)
	}
	if string(b) != `{"V":5,"M":{"a":2}}` {
		panic(string(b))
	}
	println("r11 iface chan ok")
}
