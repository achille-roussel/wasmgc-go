package main

import (
	"fmt"
	"reflect"
	"strings"
)

// Four fields so emitFieldNameFunc would prefer the packed u8-len blob;
// one name exceeds 255 bytes and must not be truncated.
type S struct {
	A                                                                                                                                                                                                                                                                    int
	B                                                                                                                                                                                                                                                                    int
	C                                                                                                                                                                                                                                                                    int
	Looooooooooooooooooooooooooooooooooooooooooooooooooooooooooooooooooooooooooooooooooooooooooooooooooooooooooooooooooooooooooooooooooooooooooooooooooooooooooooooooooooooooooooooooooooooooooooooooooooooooooooooooooooooooooooooooooooooooooooooooooooooooooooooooooo int
}

func main() {
	want := "L" + strings.Repeat("o", 259)
	t := reflect.TypeOf(S{})
	got := t.Field(3).Name
	if got != want {
		fmt.Printf("Field.Name len=%d want=%d\n", len(got), len(want))
		panic("reflect.Type.Field name truncated")
	}
	fmt.Println("name", len(got), got == want)

	s := S{A: 1, B: 2, C: 3}
	reflect.ValueOf(&s).Elem().Field(3).SetInt(4)
	out := fmt.Sprintf("%+v", s)
	needle := want + ":4"
	if !strings.Contains(out, needle) {
		fmt.Printf("Sprintf missing full name; outlen=%d\n", len(out))
		panic("fmt %+v truncated field name")
	}
	fmt.Println("sprintf", strings.Contains(out, needle))
}
