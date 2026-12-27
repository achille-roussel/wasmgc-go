package main

func maybe(p *[]int) {
	*p = append(*p, 99)
}

func main() {
	var s []int
	s = append(s, 1)
	if false {
		maybe(&s)
	}
	println(len(s), s[0])
}
