package main

import (
	"encoding/json"
	"time"
)

// Other is marshaled via json; time.Time from Now().UTC() never enters any/reflect/json.
type Other struct {
	Name string `json:"name"`
	N    int    `json:"n"`
}

func main() {
	now := time.Now().UTC()
	if now.IsZero() {
		panic("Now zero")
	}
	// Keep the wall time in a concrete local — no boxing into any.
	year := now.Year()
	if year < 2020 {
		panic("year")
	}

	in := Other{Name: "x", N: year}
	b, err := json.Marshal(in)
	if err != nil {
		panic(err)
	}
	var out Other
	if err := json.Unmarshal(b, &out); err != nil {
		panic(err)
	}
	if out.Name != in.Name || out.N != in.N {
		panic("mismatch")
	}
	println("r11 time now json ok")
}
