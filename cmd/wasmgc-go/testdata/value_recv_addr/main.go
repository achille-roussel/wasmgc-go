package main

type Enc struct{ pad int }

func (e Enc) WithPad(p int) *Enc {
	e.pad = p
	return &e
}

var Std = Enc{pad: 1}

func main() {
	p := Std.WithPad(-1)
	println(Std.pad, p.pad)
}
