package main

type S struct {
	X int
}

func main() {
	// Distinct object pointers hash differently and look up correctly.
	a := &S{1}
	b := &S{2}
	m := make(map[*S]int)
	m[a] = 10
	m[b] = 20
	m[nil] = 30
	println(m[a])
	println(m[b])
	println(m[nil])
	println(len(m))

	// Fat pointers: &arr[i] must hash by (base, index) like fatPtrEq.
	arr := [3]int{7, 8, 9}
	pm := make(map[*int]int)
	pm[&arr[0]] = 100
	pm[&arr[1]] = 200
	pm[&arr[2]] = 300
	println(pm[&arr[0]])
	println(pm[&arr[1]])
	println(pm[&arr[2]])
	// Same address via different expression must hit.
	p0 := &arr[0]
	println(pm[p0])

	// Struct field pointer.
	s := S{X: 42}
	fm := make(map[*int]int)
	fm[&s.X] = 42
	println(fm[&s.X])
}
