package main

import (
	"context"
	"fmt"

	"example.com/fmt_cross_pkg_store/pkgs"
)

func main() {
	pkgs.Fill()
	f, _ := pkgs.M.Load("f")
	s, _ := pkgs.M.Load("s")
	c, _ := pkgs.M.Load("c")
	ctx := pkgs.WithInt(context.Background())
	fmt.Println(f, s, c, ctx.Value("k"))
}
