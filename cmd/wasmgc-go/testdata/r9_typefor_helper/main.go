package main

import (
	"encoding/json"
	"reflect"
	"time"
)

//go:noinline
func getT() reflect.Type { return reflect.TypeFor[time.Time]() }

func main() {
	b, err := json.Marshal(reflect.New(getT()).Interface())
	if err != nil {
		panic(err)
	}
	if string(b) != `"0001-01-01T00:00:00Z"` {
		panic("helper TypeFor time json: " + string(b))
	}
	println(string(b))
}
