package main

type ValType struct {
	kind byte
	ht   int
}

type GlobalType struct {
	Type    ValType
	Mutable bool
}

type Global struct {
	Type GlobalType
	Init int
}

func add(gs []Global, gt GlobalType) []Global {
	return append(gs, Global{Type: gt, Init: 1})
}

func main() {
	var gs []Global
	var vt ValType
	for i := 0; i < 3; i++ {
		vt = ValType{kind: byte(i + 1), ht: i}
		gs = add(gs, GlobalType{Type: vt, Mutable: i%2 == 0})
	}
	for i := 0; i < len(gs); i++ {
		g := gs[i]
		println(i, g.Type.Type.kind, g.Type.Type.ht, g.Type.Mutable)
	}
}
