package main

import (
	"encoding/json"
	"time"
)

type Src interface {
	When() time.Time
	Raw() []byte
}

type impl struct{}

func (impl) When() time.Time {
	return time.Date(2024, 6, 15, 12, 0, 0, 0, time.UTC)
}

func (impl) Raw() []byte { return []byte("hi") }

func main() {
	var s Src = impl{}
	tb, err := json.Marshal(s.When())
	if err != nil {
		panic(err)
	}
	var when time.Time
	if err := json.Unmarshal(tb, &when); err != nil {
		panic(err)
	}
	if !when.Equal(s.When()) {
		panic("iface time mismatch")
	}
	bb, err := json.Marshal(s.Raw())
	if err != nil {
		panic(err)
	}
	if string(bb) != `"aGk="` {
		panic("iface []byte json: " + string(bb))
	}
	println("r9 iface return ok")
}
