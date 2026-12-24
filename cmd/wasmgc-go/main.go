// Command wasmgc-go is the driver for the wasmgc-go compiler.
package main

import (
	"fmt"
	"os"
)

func main() {
	if len(os.Args) < 2 {
		printRootHelp(os.Stderr)
		os.Exit(2)
	}
	switch os.Args[1] {
	case "build":
		os.Exit(cmdBuild(os.Args[2:]))
	case "run":
		os.Exit(cmdRun(os.Args[2:]))
	case "test":
		os.Exit(cmdTest(os.Args[2:]))
	case "dump-ir":
		os.Exit(cmdDumpIR(os.Args[2:]))
	case "version":
		os.Exit(cmdVersion(os.Args[2:]))
	case "std":
		os.Exit(cmdStd(os.Args[2:]))
	case "help", "-h", "--help":
		os.Exit(cmdHelp(os.Args[2:]))
	default:
		fmt.Fprintf(os.Stderr, "wasmgc-go: unknown command %q\n", os.Args[1])
		fmt.Fprintf(os.Stderr, "Run 'wasmgc-go help' for usage.\n")
		os.Exit(2)
	}
}
