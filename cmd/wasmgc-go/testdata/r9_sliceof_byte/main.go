package main

import (
	"encoding/json"
	"reflect"
)

func main() {
	st := reflect.SliceOf(reflect.TypeFor[byte]())
	v := reflect.MakeSlice(st, 2, 2)
	v.Index(0).SetUint('h')
	v.Index(1).SetUint('i')
	b, err := json.Marshal(v.Interface())
	if err != nil {
		panic(err)
	}
	if string(b) != `"aGk="` {
		panic("sliceof []byte json: " + string(b))
	}
	at := reflect.ArrayOf(2, reflect.TypeFor[byte]())
	a := reflect.New(at).Elem()
	a.Index(0).SetUint('o')
	a.Index(1).SetUint('k')
	b, err = json.Marshal(a.Interface())
	if err != nil {
		panic(err)
	}
	if string(b) != `[111,107]` {
		panic("arrayof [2]byte json: " + string(b))
	}
	println("r9 sliceof byte ok")
}
