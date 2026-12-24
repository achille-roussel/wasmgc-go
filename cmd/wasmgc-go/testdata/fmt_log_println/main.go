package main

import "log"

type T struct{ X float64 }

func main() {
	log.SetFlags(0)
	log.Println(3.14, 42, T{1.5}, complex(1, 2), []int{1})
}
