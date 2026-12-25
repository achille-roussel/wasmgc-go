package main

import (
	"encoding/json"
	"reflect"
)

type OnlyReflect struct{ N int }

func (OnlyReflect) MarshalJSON() ([]byte, error) { return []byte(`"only-reflect"`), nil }

type OnlyReflectText struct{ N int }

func (*OnlyReflectText) MarshalText() ([]byte, error) { return []byte("only-reflect-text"), nil }

func main() {
	b1, err := json.Marshal(reflect.New(reflect.TypeFor[OnlyReflect]()).Interface())
	if err != nil {
		panic(err)
	}
	b2, err := json.Marshal(reflect.New(reflect.TypeFor[OnlyReflectText]()).Interface())
	if err != nil {
		panic(err)
	}
	if string(b1) != `"only-reflect"` {
		panic("marshal json iface: " + string(b1))
	}
	if string(b2) != `"only-reflect-text"` {
		panic("marshal text iface: " + string(b2))
	}
	println(string(b1), string(b2))
}
