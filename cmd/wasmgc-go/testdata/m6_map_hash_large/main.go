package main

type S struct {
	X int
}

func main() {
	const N = 50000
	ptrs := make([]*S, N)
	m := make(map[*S]int, N)
	for i := 0; i < N; i++ {
		p := &S{X: i}
		ptrs[i] = p
		m[p] = i
	}
	miss := 0
	for i := 0; i < N; i++ {
		if m[ptrs[i]] != i {
			miss++
		}
	}
	println(len(m))
	println(miss)
}
