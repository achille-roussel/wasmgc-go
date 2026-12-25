package main

import "encoding/json"

var g any = []byte("hello")

func init() {
	if g == nil {
		panic("init lost []byte")
	}
}

func main() {
	b, err := json.Marshal(g)
	if err != nil {
		panic(err)
	}
	if string(b) != `"aGVsbG8="` {
		panic("package []byte json: " + string(b))
	}
	println("r9 pkg init bytes ok")
}
