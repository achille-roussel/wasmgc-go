package main

import (
	"fmt"
	"os"
	"runtime"
	"runtime/debug"

	"github.com/achille-roussel/wasmgc-go/internal/stdlib"
)

func cmdVersion(args []string) int {
	fs := newFlagSet("version", func() { printVersionHelp(os.Stderr) })
	if code := parseFlags(fs, args); code >= 0 {
		return code
	}

	fmt.Printf("wasmgc-go devel\n")
	fmt.Printf("go version %s %s/%s\n", runtime.Version(), runtime.GOOS, runtime.GOARCH)
	if p, err := modulePaths(); err == nil {
		if pin, err := stdlib.LoadPIN(p.PIN); err == nil {
			fmt.Printf("stdlib pin %s\n", pin.Version)
		} else {
			fmt.Fprintf(os.Stderr, "wasmgc-go version: stdlib pin unavailable: %v\n", err)
		}
	}
	if bi, ok := debug.ReadBuildInfo(); ok {
		fmt.Printf("module %s\n", bi.Main.Path)
		if bi.Main.Version != "" && bi.Main.Version != "(devel)" {
			fmt.Printf("module version %s\n", bi.Main.Version)
		}
	}
	return 0
}
