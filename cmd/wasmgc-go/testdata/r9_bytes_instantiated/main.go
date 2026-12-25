package main

import (
	"encoding/json"
)

type MyByte byte

type Payload struct {
	Raw  []byte          `json:"raw"`
	Arr  [16]byte        `json:"arr"`
	Msg  json.RawMessage `json:"msg"`
	Mine []MyByte        `json:"mine"`
	Any  any             `json:"any"`
}

func main() {
	in := Payload{
		Raw:  []byte("hi"),
		Arr:  [16]byte{1, 2, 3, 4},
		Msg:  json.RawMessage(`{"x":1}`),
		Mine: []MyByte{'a', 'b'},
		Any:  []byte("hi"),
	}
	b, err := json.Marshal(in)
	if err != nil {
		panic(err)
	}
	var out Payload
	if err := json.Unmarshal(b, &out); err != nil {
		panic(err)
	}
	if string(out.Raw) != "hi" {
		panic("raw mismatch")
	}
	if out.Arr != in.Arr {
		panic("arr mismatch")
	}
	if string(out.Msg) != `{"x":1}` {
		panic("msg mismatch")
	}
	if len(out.Mine) != 2 || out.Mine[0] != 'a' || out.Mine[1] != 'b' {
		panic("mine mismatch")
	}
	// encoding/json stores []byte inside any as a base64 string.
	s, ok := out.Any.(string)
	if !ok || s != "aGk=" {
		panic("any mismatch")
	}
	println("r9 bytes ok")
}
