package main

// Captured slice writes before a range-over-func must land in the cell.
// issue69507 does `all = all[:k]; continue` and only later ranges Keys,
// which captures all. A stale cell restored at loop end never shrinks.

type Seq[V any] func(yield func(V) bool)

func Keys[K comparable, V any](m map[K]V) Seq[K] {
	return func(yield func(K) bool) {
		for k := range m {
			if !yield(k) {
				return
			}
		}
	}
}

func main() {
	type node struct{ n int }
	all := []node{{2}, {1}}
	steps := 0
	for len(all) > 0 {
		cur := all[0]
		k := copy(all, all[1:])
		all = all[:k]
		if cur.n == 1 {
			steps++
			continue
		}
		m := map[int]int{1: 1}
		for c := range Keys(m) {
			all = append(all, node{c})
			_ = c
		}
		steps++
		if steps > 8 {
			println("loop")
			return
		}
	}
	println("ok", steps)
}
