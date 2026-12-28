package main

type pair struct {
	A int
	_ int // blank field ignored by == / hash
	B int
}

type nested struct {
	P pair
	Q *int
}

func main() {
	sm := make(map[pair]int)
	sm[pair{1, 0, 2}] = 9
	sm[pair{1, 99, 2}] = 8 // blank differs; same key under Go ==
	println(len(sm))
	println(sm[pair{1, 0, 2}])
	println(sm[pair{1, 7, 2}])

	am := make(map[[2]int]int)
	am[[2]int{3, 4}] = 12
	println(am[[2]int{3, 4}])

	x := 5
	y := 5
	nm := make(map[nested]int)
	nm[nested{P: pair{1, 0, 2}, Q: &x}] = 1
	nm[nested{P: pair{1, 0, 2}, Q: &y}] = 2
	println(nm[nested{P: pair{1, 0, 2}, Q: &x}])
	println(nm[nested{P: pair{1, 0, 2}, Q: &y}])

	// float ±0 and NaN
	fm := make(map[float64]int)
	z := 0.0
	fm[z] = 1
	fm[-z] = 2
	println(len(fm))
	println(fm[z])
	nan := z / z
	fm[nan] = 3
	fm[nan] = 4
	_, ok := fm[nan]
	if ok {
		println("found")
	} else {
		println("notfound")
	}
	println(len(fm))

	cm := make(map[complex128]int)
	cm[complex(0, 0)] = 5
	cm[complex(-0.0, 0)] = 6
	println(len(cm))
	println(cm[0])
}
