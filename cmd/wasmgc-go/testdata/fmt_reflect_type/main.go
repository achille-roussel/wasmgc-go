package main

import (
	"fmt"
	"reflect"
)

func main() {
	fmt.Printf("%v\n", reflect.TypeOf(0))
	var t reflect.Type = reflect.TypeOf("x")
	fmt.Println(t)
}
