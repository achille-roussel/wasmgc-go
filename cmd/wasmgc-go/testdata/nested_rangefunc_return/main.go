package main

// Nested range-over-func with return in the inner loop — same control
// pattern as go/build/constraint.parsePlusBuildExpr (FieldsSeq/SplitSeq).

func fields(s string) func(func(string) bool) {
	return func(yield func(string) bool) {
		start := 0
		for i := 0; i <= len(s); i++ {
			if i == len(s) || s[i] == ' ' {
				if i > start {
					if !yield(s[start:i]) {
						return
					}
				}
				start = i + 1
			}
		}
	}
}

func splitComma(s string) func(func(string) bool) {
	return func(yield func(string) bool) {
		start := 0
		for i := 0; i <= len(s); i++ {
			if i == len(s) || s[i] == ',' {
				if !yield(s[start:i]) {
					return
				}
				start = i + 1
			}
		}
	}
}

func parsePlusBuildLike(x string) bool {
	for f := range fields(x) {
		for t := range splitComma(f) {
			if t == "wasm" {
				return true
			}
		}
	}
	return false
}

func main() {
	if !parsePlusBuildLike("js,wasm ignore") {
		panic("want true")
	}
	if parsePlusBuildLike("js,unix") {
		panic("want false")
	}
	println("ok")
}
