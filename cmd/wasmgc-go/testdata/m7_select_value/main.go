package main

type Point struct {
	X, Y int
}

func main() {
	// Ordinary recv of struct works; select DEFINE must match.
	ch := make(chan Point, 1)
	ch <- Point{X: 3, Y: 4}
	v := <-ch
	println("recv", v.X, v.Y)

	ch <- Point{X: 5, Y: 6}
	select {
	case s := <-ch:
		println("sel", s.X, s.Y)
	}

	// Array channel via select DEFINE.
	ach := make(chan [2]int, 1)
	ach <- [2]int{7, 8}
	select {
	case a := <-ach:
		println("arr", a[0], a[1])
	}

	// Select send of struct value.
	out := make(chan Point, 1)
	select {
	case out <- Point{X: 9, Y: 10}:
	}
	got := <-out
	println("send", got.X, got.Y)

	// Select send of array value.
	aout := make(chan [2]int, 1)
	select {
	case aout <- [2]int{11, 12}:
	}
	ag := <-aout
	println("asend", ag[0], ag[1])
}
