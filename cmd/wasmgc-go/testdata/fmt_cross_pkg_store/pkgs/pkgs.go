package pkgs

import (
	"context"
	"sync"
)

type MyStruct struct{ N int }

var M sync.Map

func Fill() {
	M.Store("f", 3.14)
	M.Store("s", MyStruct{5})
	M.Store("c", complex(1, 2))
}

func WithInt(ctx context.Context) context.Context {
	return context.WithValue(ctx, "k", 11)
}
