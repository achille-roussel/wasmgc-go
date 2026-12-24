package main

var Ran2 int

func bump2() int {
	Ran2 = 99
	return 1
}

func init() {
	// Blank assignment still has side effects; empty-init pruning must
	// not delete this init (it lowers to drop(call bump2)).
	_ = bump2()
}

func main() {
	println(Ran2)
}
