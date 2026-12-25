package main

import (
	"encoding/json"
	"reflect"
	"time"
)

func main() {
	ts := []reflect.Type{reflect.TypeFor[time.Time]()}
	b, err := json.Marshal(reflect.New(ts[0]).Interface())
	if err != nil {
		panic(err)
	}
	if string(b) != `"0001-01-01T00:00:00Z"` {
		panic("slice TypeFor time json: " + string(b))
	}
	println(string(b))
}
