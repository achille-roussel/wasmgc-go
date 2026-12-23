package main

import (
	"fmt"
	"reflect"
)

func main() {
	fmt.Println(struct{ C complex128 }{1 + 2i})
	fmt.Println([2]complex128{1 + 2i, 3})
	fmt.Println([]complex64{4i})
	fmt.Printf("%v\n", struct{ C complex128 }{1 + 2i})
	v := reflect.ValueOf(struct{ C complex128 }{1 + 2i}).Field(0).Interface()
	fmt.Printf("%v\n", v)
}
