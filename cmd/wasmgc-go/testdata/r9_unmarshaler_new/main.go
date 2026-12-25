package main

import (
	"encoding/json"
	"reflect"
)

type U1 struct{ S string }

func (u *U1) UnmarshalJSON(b []byte) error {
	u.S = "u1:" + string(b)
	return nil
}

func main() {
	v := reflect.New(reflect.TypeFor[U1]()).Interface()
	if err := json.Unmarshal([]byte(`"hi"`), v); err != nil {
		panic(err)
	}
	got := v.(*U1).S
	if got != `u1:"hi"` {
		panic("unmarshal iface: " + got)
	}
	println(got)
}
