package pkgc

type T struct{ N int }

func MakeChan() <-chan any {
	ch := make(chan any, 3)
	ch <- 3.14
	ch <- T{7}
	ch <- complex(1, 2)
	close(ch)
	return ch
}

func MakeSlice() []any {
	return []any{1.5, T{9}, []int{1, 2}}
}
