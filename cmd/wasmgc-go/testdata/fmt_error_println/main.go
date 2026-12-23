package main

import (
	"errors"
	"fmt"
)

func main() {
	fmt.Println(fmt.Errorf("bad %s", "x"))
	fmt.Println(errors.New("boom"))
	fmt.Printf("%v %#v\n", fmt.Errorf("wrap: %w", errors.New("x")), "hi")
}
