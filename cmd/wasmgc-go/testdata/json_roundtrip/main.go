package main

import "encoding/json"

// Config is a representative JSON-shaped value: mixed scalars, a slice,
// an omitted field, and an unexported field.
type Config struct {
	Name     string   `json:"name"`
	Version  int      `json:"version"`
	Enabled  bool     `json:"enabled"`
	Ratio    float64  `json:"ratio"`
	Tags     []string `json:"tags"`
	Secret   string   `json:"-"`
	internal int
}

func main() {
	in := Config{
		Name:     "widget",
		Version:  3,
		Enabled:  true,
		Ratio:    1.5,
		Tags:     []string{"a", "b"},
		Secret:   "do-not-encode",
		internal: 42,
	}

	b, err := json.Marshal(in)
	if err != nil {
		panic(err)
	}

	var out Config
	if err := json.Unmarshal(b, &out); err != nil {
		panic(err)
	}

	if out.Name != in.Name || out.Version != in.Version || out.Enabled != in.Enabled || out.Ratio != in.Ratio {
		panic("scalar mismatch")
	}
	if len(out.Tags) != len(in.Tags) || out.Tags[0] != in.Tags[0] || out.Tags[1] != in.Tags[1] {
		panic("tags mismatch")
	}
	if out.Secret != "" || out.internal != 0 {
		panic("omitted/unexported leaked")
	}

	println("json roundtrip ok")
}
