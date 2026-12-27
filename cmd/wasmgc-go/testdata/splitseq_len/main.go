package main

import "strings"

func main() {
	n := 0
	for range strings.SplitSeq("a,b,c", ",") {
		n++
	}
	println(n)
	m := 0
	for range strings.SplitSeq("xyz", "") {
		m++
	}
	println(m)
}
