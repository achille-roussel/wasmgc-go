package main

// Defer arguments are evaluated immediately. Struct values must be copied
// so a later in-place assignment of the source cannot rewrite the snapshot.
// go/types.Checker.funcBody saves environment with this pattern.

type environment struct {
	sig int
	n   int
}

type Checker struct {
	environment
}

func main() {
	var check Checker
	check.sig = 1
	check.n = 10
	func() {
		defer func(env environment) {
			check.environment = env
		}(check.environment)
		check.environment = environment{sig: 2, n: 20}
		println(check.sig, check.n)
	}()
	println(check.sig, check.n)
}
