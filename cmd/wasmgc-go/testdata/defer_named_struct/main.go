package main

type holder struct {
	N int
	S string
}

func f() (r holder) {
	defer func() {}()
	r.N = 1
	r.S = "ok"
	return
}

func main() {
	h := f()
	println(h.N, h.S)
}
