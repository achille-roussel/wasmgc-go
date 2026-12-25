package main

// Continue across a switch inside a for — exercises $cont label scoping.
func sumOdds(n int) int {
	s := 0
	for i := 0; i < n; i++ {
		switch {
		case i%2 == 0:
			continue
		default:
			s += i
		}
	}
	return s
}

func labeledOuter() int {
	n := 0
outer:
	for i := 0; i < 5; i++ {
		for j := 0; j < 5; j++ {
			if j == 2 {
				continue outer
			}
			n++
		}
	}
	return n
}

// Map-range continue must wrap the body in $cont (not place an empty $cont
// after it). This is the pattern in internal/desc.(*gen).callsFunc that used
// to fail IR verify with "br target $cont.N not in scope".
func mapRangeContinue() int {
	m := map[int]int{1: 1, 2: 2, 99: 99, 3: 3}
	sum := 0
	for k, v := range m {
		if k == 99 {
			continue
		}
		sum += v
	}
	return sum
}

func main() {
	if sumOdds(6) != 9 { // 1+3+5
		panic("sumOdds")
	}
	if labeledOuter() != 10 { // 2 per outer iter × 5
		panic("labeledOuter")
	}
	if mapRangeContinue() != 6 { // 1+2+3
		panic("mapRangeContinue")
	}
	println("ok")
}
