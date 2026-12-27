package main

type Sig struct {
	a, b int
}

func main() {
	a := Sig{1, 10}
	b := Sig{2, 20}
	p1 := cloneSig(&a, 99)
	p2 := cloneSig(&b, 88)
	println("multi", p1.a, p1.b, p2.a, p2.b, "same", p1 == p2)

	in := []Sig{{1, 10}, {2, 20}, {3, 30}}
	var out []*Sig
	for _, s := range in {
		copy := s
		out = append(out, &copy)
	}
	println("loop0", out[0].a, out[0].b, "same01", out[0] == out[1])
	println("loop1", out[1].a, out[1].b)
	println("loop2", out[2].a, out[2].b)
}

func cloneSig(v *Sig, b int) *Sig {
	copy := *v
	copy.b = b
	return &copy
}
