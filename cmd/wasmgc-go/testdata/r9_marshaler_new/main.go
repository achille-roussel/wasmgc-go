package main

import (
	"encoding/json"
	"reflect"
)

type Stamp struct {
	S string
}

func (s Stamp) MarshalJSON() ([]byte, error) {
	return []byte(`"` + s.S + `"`), nil
}

func (s *Stamp) UnmarshalJSON(b []byte) error {
	if len(b) < 2 || b[0] != '"' || b[len(b)-1] != '"' {
		return errBad
	}
	s.S = string(b[1 : len(b)-1])
	return nil
}

type badError string

func (e badError) Error() string { return string(e) }

const errBad = badError("bad stamp")

func main() {
	p := reflect.New(reflect.TypeFor[Stamp]()).Interface().(*Stamp)
	p.S = "ok"
	b, err := json.Marshal(p)
	if err != nil {
		panic(err)
	}
	if string(b) != `"ok"` {
		panic("marshaler json: " + string(b))
	}
	q := reflect.New(reflect.TypeFor[Stamp]()).Interface().(*Stamp)
	if err := json.Unmarshal(b, q); err != nil {
		panic(err)
	}
	if q.S != "ok" {
		panic("unmarshal stamp")
	}
	println("r9 marshaler new ok")
}
