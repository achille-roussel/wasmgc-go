package main

import (
	"io"
	"os"
)

func main() {
	b, err := io.ReadAll(os.Stdin)
	if err != nil {
		println("FAIL " + err.Error())
		os.Exit(1)
	}
	os.Stdout.Write(b)
}
