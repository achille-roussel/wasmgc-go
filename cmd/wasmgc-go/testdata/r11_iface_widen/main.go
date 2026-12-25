package main

import (
	"encoding/json"
	"reflect"
)

type I interface {
	Code() string
}

type Widget struct {
	ID string `json:"id"`
}

func (w Widget) Code() string { return w.ID }

func main() {
	w := Widget{ID: "w1"}
	var i I = w
	var a any = i // widen I → any
	if reflect.TypeOf(a).Name() != "Widget" {
		panic("TypeOf name: " + reflect.TypeOf(a).Name())
	}
	v := reflect.ValueOf(a)
	if v.Kind() != reflect.Struct {
		panic("kind")
	}
	// Marshal via pointer so json can set fields if needed; value marshal is enough here.
	b, err := json.Marshal(a)
	if err != nil {
		panic(err)
	}
	if string(b) != `{"id":"w1"}` {
		panic("json: " + string(b))
	}
	println("r11 iface widen ok")
}
