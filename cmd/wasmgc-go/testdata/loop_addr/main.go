package main

// Address-taken loop locals are per-iteration (Go 1.22). Wasm locals are
// function-scoped, so each trip needs a fresh capture cell. go/types
// newUnifier stores &t from `for _, x := range tparams { var t Type; h[x] = &t }`.

func main() {
	body := map[int]*int{}
	for i := 0; i < 3; i++ {
		var t int
		t = i + 1
		body[i] = &t
	}
	println(*body[0], *body[1], *body[2])

	short := map[int]*int{}
	for i := 0; i < 3; i++ {
		t := i + 1
		short[i] = &t
	}
	println(*short[0], *short[1], *short[2])

	rng := map[int]*int{}
	for i := range 3 {
		rng[i] = &i
	}
	println(*rng[0], *rng[1], *rng[2])

	handles := map[int]*any{}
	for _, x := range []int{10, 20} {
		var t any
		handles[x] = &t
	}
	*handles[10] = 1
	*handles[20] = 2
	println((*handles[10]).(int), (*handles[20]).(int), handles[10] == handles[20])
}
