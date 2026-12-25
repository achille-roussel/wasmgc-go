package main

import (
	"encoding/json"
	"reflect"
	"time"
)

//go:noinline
func pick(b bool) reflect.Type {
	t := reflect.TypeFor[int]()
	if b {
		t = reflect.TypeFor[time.Time]()
	}
	return t
}

var g reflect.Type

func main() {
	println(pick(false).String(), pick(true).String())

	g = reflect.TypeFor[int]()
	g = reflect.TypeFor[time.Time]()
	b, err := json.Marshal(reflect.New(g).Interface())
	if err != nil {
		panic(err)
	}
	if string(b) != `"0001-01-01T00:00:00Z"` {
		panic("global TypeFor pick json: " + string(b))
	}

	b2, err := json.Marshal(reflect.New(pick(true)).Interface())
	if err != nil {
		panic(err)
	}
	if string(b2) != `"0001-01-01T00:00:00Z"` {
		panic("local TypeFor pick json: " + string(b2))
	}
	println(string(b), string(b2))
}
