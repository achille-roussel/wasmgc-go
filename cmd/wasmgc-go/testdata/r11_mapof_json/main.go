package main

import (
	"encoding/json"
	"reflect"
)

func main() {
	mt := reflect.MapOf(reflect.TypeFor[string](), reflect.TypeFor[int]())
	mv := reflect.MakeMap(mt)
	k := reflect.New(mt.Key()).Elem()
	k.SetString("z")
	v := reflect.New(mt.Elem()).Elem()
	v.SetInt(3)
	mv.SetMapIndex(k, v)

	b, err := json.Marshal(mv.Interface())
	if err != nil {
		panic(err)
	}
	if string(b) != `{"z":3}` {
		panic("mapof json: " + string(b))
	}
	println("r11 mapof json ok")
}
