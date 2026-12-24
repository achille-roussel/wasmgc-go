// run

package main

func main() {
	a := "hello"
	b := "hello"
	if a != b {
		panic("eq")
	}
	if len(a) != 5 {
		panic("len")
	}
	if a[0] != 'h' || a[4] != 'o' {
		panic("index")
	}
	if a[1:4] != "ell" {
		panic("slice")
	}
	if a+b != "hellohello" {
		panic("concat")
	}
	println(a)
	println(b)
}
