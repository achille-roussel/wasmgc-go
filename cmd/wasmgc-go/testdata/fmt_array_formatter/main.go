package main

import "fmt"

type byteFormatter byte

func (byteFormatter) Format(f fmt.State, _ rune) { f.Write([]byte{'X'}) }

func main() {
	a := [5]byteFormatter{'h', 'e', 'l', 'l', 'o'}
	fmt.Printf("%v\n", a)
	fmt.Printf("%s\n", a)
}
