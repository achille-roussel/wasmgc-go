package main

import (
	"encoding"
	"encoding/json"
)

type nilText int

func (*nilText) MarshalText() ([]byte, error) { return []byte("0zenil0"), nil }

type nilJSON int

func (*nilJSON) MarshalJSON() ([]byte, error) { return []byte(`"0zenil0"`), nil }

func main() {
	b, err := json.Marshal(struct{ M encoding.TextMarshaler }{(*nilText)(nil)})
	if err != nil {
		panic(err)
	}
	if string(b) != `{"M":"0zenil0"}` {
		panic("text: " + string(b))
	}
	b, err = json.Marshal(struct{ M json.Marshaler }{(*nilJSON)(nil)})
	if err != nil {
		panic(err)
	}
	if string(b) != `{"M":"0zenil0"}` {
		panic("json: " + string(b))
	}
	b, err = json.Marshal(struct{ M encoding.TextMarshaler }{})
	if err != nil {
		panic(err)
	}
	if string(b) != `{"M":null}` {
		panic("nil iface: " + string(b))
	}
	println("r11 json nil marshaler ok")
}
