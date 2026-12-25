package main

import (
	"encoding/json"
	"reflect"
)

func main() {
	t := reflect.StructOf([]reflect.StructField{
		{Name: "C", Type: reflect.TypeFor[[]any]()},
	})
	// Build []any via MakeSlice so []any is never boxed into any directly —
	// VRR must come from TypeFor[[]any] flowing into StructOf/MakeSlice.
	sl := reflect.MakeSlice(reflect.TypeFor[[]any](), 1, 1)
	sl.Index(0).Set(reflect.ValueOf("x"))
	v := reflect.New(t).Elem()
	v.Field(0).Set(sl)
	b, err := json.Marshal(v.Interface())
	if err != nil {
		panic("marshal: " + err.Error())
	}
	if string(b) != `{"C":["x"]}` {
		panic("marshal got " + string(b))
	}
	out := reflect.New(t).Interface()
	if err := json.Unmarshal([]byte(`{"C":[true]}`), out); err != nil {
		panic("unmarshal: " + err.Error())
	}
	got := reflect.ValueOf(out).Elem().Field(0).Index(0).Interface()
	if got != true {
		panic(got)
	}
	println("r11 structof any ok")
}
