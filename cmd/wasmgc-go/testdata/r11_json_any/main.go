package main

import "encoding/json"

func main() {
	var v any
	if err := json.Unmarshal([]byte(`{"a":1,"b":[true,"hi"]}`), &v); err != nil {
		panic(err)
	}
	m, ok := v.(map[string]any)
	if !ok {
		panic("want map")
	}
	if m["a"] != float64(1) {
		panic("a")
	}
	arr, ok := m["b"].([]any)
	if !ok || len(arr) != 2 || arr[0] != true || arr[1] != "hi" {
		panic("b")
	}

	b, err := json.Marshal([]any{1, "two", true})
	if err != nil {
		panic(err)
	}
	if string(b) != `[1,"two",true]` {
		panic("[]any: " + string(b))
	}

	b, err = json.Marshal(map[string]any{"x": 42})
	if err != nil {
		panic(err)
	}
	if string(b) != `{"x":42}` {
		panic("map any: " + string(b))
	}
	println("r11 json any ok")
}
