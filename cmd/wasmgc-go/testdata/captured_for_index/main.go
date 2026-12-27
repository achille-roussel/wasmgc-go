package main

// Captured 3-clause loop indexes must keep advancing. The body closure
// captures i, loopCtrlPlain makes i++ write the plain counter, and a
// stale capture cell must not be copied back over that increment.

func main() {
	var fs []func() int
	n := 0
	for i := 0; i < 5; i++ {
		fs = append(fs, func() int { return i })
		n++
		if n > 8 {
			println("loop")
			return
		}
	}
	println(n, fs[0](), fs[1](), fs[2](), fs[3](), fs[4]())
}
