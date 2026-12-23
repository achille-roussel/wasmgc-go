package main

import "fmt"

func main() {
	fmt.Printf("%d\n", 1)
	fn := fmt.Sprintf
	fmt.Println(fn("%q %#v %x %e %c", "a\nb", [2]int{1, 2}, 255, 2.5, 'x'))
	m := map[string]func(string, ...any) string{"s": fmt.Sprintf}
	fmt.Println(m["s"]("%q %#v %x %e %c", "a\nb", [2]int{1, 2}, 255, 2.5, 'x'))
}
