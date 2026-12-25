package main

import (
	"encoding/json"
	"reflect"
	"time"
)

func main() {
	st := reflect.StructOf([]reflect.StructField{{Name: "T", Type: reflect.TypeFor[time.Time]()}})
	b, err := json.Marshal(reflect.New(st).Interface())
	if err != nil {
		panic(err)
	}
	if string(b) != `{"T":"0001-01-01T00:00:00Z"}` {
		panic("structof time json: " + string(b))
	}
	println(string(b))
}
