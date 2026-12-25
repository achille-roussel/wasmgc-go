package main

import (
	"encoding/json"
	"reflect"
	"time"
)

// Stamp embeds time.Time so Instantiated must close over embedded fields.
type Stamp struct {
	time.Time
}

type HasTime struct {
	When time.Time
	Dur  time.Duration
	Emb  Stamp
}

func main() {
	// TypeFor equality must stay true even after Instantiated folds.
	if reflect.TypeFor[time.Time]() != reflect.TypeFor[time.Time]() {
		panic("TypeFor[time.Time] identity broken")
	}
	if reflect.TypeFor[time.Duration]() != reflect.TypeFor[time.Duration]() {
		panic("TypeFor[time.Duration] identity broken")
	}

	// reflect.New of a TypeFor token must allocate a usable *time.Time.
	p := reflect.New(reflect.TypeFor[time.Time]()).Interface().(*time.Time)
	*p = time.Date(2024, 6, 15, 12, 0, 0, 0, time.UTC)

	in := HasTime{
		When: *p,
		Dur:  90 * time.Second,
		Emb:  Stamp{Time: time.Date(2020, 1, 2, 3, 4, 5, 0, time.UTC)},
	}
	b, err := json.Marshal(in)
	if err != nil {
		panic(err)
	}
	var out HasTime
	if err := json.Unmarshal(b, &out); err != nil {
		panic(err)
	}
	if !out.When.Equal(in.When) || out.Dur != in.Dur || !out.Emb.Time.Equal(in.Emb.Time) {
		panic("time roundtrip mismatch")
	}
	println("r9 time ok")
}
