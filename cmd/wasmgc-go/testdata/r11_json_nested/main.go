package main

import (
	"encoding/json"
	"time"
)

type Inner struct {
	Label string            `json:"label"`
	Pairs map[string]string `json:"pairs"`
}

type Stamp struct {
	When time.Time `json:"when"`
}

type CustomJSON struct{ N int }

func (c CustomJSON) MarshalJSON() ([]byte, error) { return []byte(`"cj"`), nil }

type Nested struct {
	Name   string  `json:"name"`
	Inner  Inner   `json:"inner"`
	Ptr    *Inner  `json:"ptr"`
	Items  []Inner `json:"items"`
	Stamp  Stamp   `json:"stamp"`
	hidden string
	Secret string `json:"-"`
}

func main() {
	in := Nested{
		Name:   "root",
		Inner:  Inner{Label: "a", Pairs: map[string]string{"k": "v"}},
		Ptr:    &Inner{Label: "p", Pairs: map[string]string{"x": "y"}},
		Items:  []Inner{{Label: "i", Pairs: map[string]string{"i": "1"}}},
		Stamp:  Stamp{When: time.Date(2024, 6, 15, 12, 0, 0, 0, time.UTC)},
		hidden: "nope",
		Secret: "omit",
	}
	b, err := json.Marshal(in)
	if err != nil {
		panic(err)
	}
	var out Nested
	if err := json.Unmarshal(b, &out); err != nil {
		panic(err)
	}
	if out.Name != in.Name || out.Inner.Label != in.Inner.Label || out.Inner.Pairs["k"] != "v" {
		panic("inner mismatch")
	}
	if out.Ptr == nil || out.Ptr.Label != "p" || out.Ptr.Pairs["x"] != "y" {
		panic("ptr mismatch")
	}
	if len(out.Items) != 1 || out.Items[0].Label != "i" {
		panic("items mismatch")
	}
	if !out.Stamp.When.Equal(in.Stamp.When) {
		panic("time mismatch")
	}
	if out.hidden != "" || out.Secret != "" {
		panic("unexported/omitted leaked")
	}

	// Value + pointer-receiver custom marshalers (same pattern as r9_marshaler_*).
	cj, err := json.Marshal(CustomJSON{N: 1})
	if err != nil {
		panic(err)
	}
	if string(cj) != `"cj"` {
		panic("custom json: " + string(cj))
	}
	ct, err := json.Marshal(&CustomText{S: "hi"})
	if err != nil {
		panic(err)
	}
	if string(ct) != `"T:hi"` {
		panic("custom text: " + string(ct))
	}
	println("r11 json nested ok")
}

type CustomText struct{ S string }

func (c *CustomText) MarshalText() ([]byte, error) { return []byte("T:" + c.S), nil }
