package main

func main() {
	// Delete-heavy workload: fill, delete most, refill — must stay correct
	// without unbounded growth / O(N) degradation from tombstones.
	const N = 1000
	m := make(map[int]int)
	for i := 0; i < N; i++ {
		m[i] = i * 3
	}
	for i := 0; i < N; i += 2 {
		delete(m, i)
	}
	for i := 0; i < N; i += 2 {
		m[i+N] = i
	}
	sum := 0
	for k, v := range m {
		if k < N {
			if k%2 == 0 || v != k*3 {
				println("bad")
				return
			}
		} else {
			if v != k-N {
				println("bad")
				return
			}
		}
		sum += v
	}
	println(len(m))
	println(sum)
	clear(m)
	println(len(m))
}
