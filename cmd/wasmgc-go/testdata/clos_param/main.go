package main

func add(clos int) int { return clos + 1 }

func main() {
	n := 7
	f := func(clos int) int { return n + clos }
	println(f(3))
	g := add
	println(g(9))
	clos := 4
	h := func() { println(clos) }
	h()
}
