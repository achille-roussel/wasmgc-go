package main

// Assign-form range (`for k, v = range`) reuses v, so &v aliases across trips
// (Go escape.go range_escapes2). DEFINE-form range (`for i, x := range`) is
// per-iteration, so &x must be distinct.

func main() {
	var a [2]int
	a[0] = 101
	a[1] = 102
	var p [2]*int
	var k, v int
	for k, v = range a {
		p[k] = &v
	}
	println("assign", *p[0], *p[1], "same", p[0] == p[1])

	var q [2]*int
	for i, x := range a {
		q[i] = &x
	}
	println("define", *q[0], *q[1], "same", q[0] == q[1])
}
