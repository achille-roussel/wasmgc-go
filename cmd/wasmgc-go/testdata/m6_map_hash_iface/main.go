package main

type Stringer interface {
	String() string
}

type named int

func (n named) String() string { return "n" }

func main() {
	m := make(map[any]int)
	m[1] = 10
	m["x"] = 20
	m[true] = 30
	println(m[1])
	println(m["x"])
	println(m[true])
	println(len(m))

	// Different dynamic types with the same zero payload must not collide.
	m[uint(1)] = 40
	println(m[1])
	println(m[uint(1)])

	// Non-empty interface keys.
	var s Stringer = named(7)
	im := make(map[Stringer]int)
	im[s] = 70
	println(im[named(7)])

	// Unhashable dynamic type must panic.
	func() {
		defer func() {
			if recover() != nil {
				println("panic")
			}
		}()
		bad := make(map[any]int)
		var k any = []int{1}
		bad[k] = 1
		println("nopanic")
	}()
}
