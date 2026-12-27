package main

import (
	"fmt"
	"io"
	"os"
)

func cmdHelp(args []string) int {
	out := os.Stdout
	if len(args) == 0 {
		printRootHelp(out)
		return 0
	}
	name := args[0]
	switch name {
	case "build":
		printBuildHelp(out)
	case "run":
		printRunHelp(out)
	case "test":
		printTestHelp(out)
	case "dump-ir":
		printDumpIRHelp(out)
	case "version":
		printVersionHelp(out)
	case "std":
		if len(args) > 1 {
			return cmdHelpStd(args[1:], out)
		}
		printStdHelp(out)
	case "help":
		printRootHelp(out)
	default:
		fmt.Fprintf(os.Stderr, "wasmgc-go help: unknown command %q\n", name)
		fmt.Fprintf(os.Stderr, "Run 'wasmgc-go help' for a list of commands.\n")
		return 2
	}
	return 0
}

func cmdHelpStd(args []string, out io.Writer) int {
	switch args[0] {
	case "check":
		printStdCheckHelp(out)
	case "materialize":
		printStdMaterializeHelp(out)
	case "inventory":
		printStdInventoryHelp(out)
	case "gaps":
		printStdGapsHelp(out)
	default:
		fmt.Fprintf(os.Stderr, "wasmgc-go help: unknown std subcommand %q\n", args[0])
		printStdHelp(os.Stderr)
		return 2
	}
	return 0
}

func printRootHelp(w io.Writer) {
	fmt.Fprint(w, `wasmgc-go is a standalone Go → WebAssembly GC compiler.

Usage:
  wasmgc-go <command> [arguments]

Commands:
  build      compile a package to Wasm (+ JS runner)
  run        compile and run a package under Node.js (JSPI required)
  test       compile and run package tests under Node.js
  dump-ir    print the compiler IR for a package
  version    print wasmgc-go, Go, and stdlib pin versions
  std        standard-library tooling (check, gaps, materialize, inventory)
  help       show help for a command

Examples:
  wasmgc-go run .
  wasmgc-go build -o hello.wasm .
  wasmgc-go build -target=browser -o app.wasm .
  wasmgc-go test encoding/json
  wasmgc-go std gaps
  wasmgc-go dump-ir .

Nested modules (examples/, cmd/wasmgc-go/testdata/*) each have their own go.mod;
cd into the module directory and pass "." (see the README quick start).

Use "wasmgc-go help <command>" for details.
JSPI (WebAssembly.Suspending / promising) is always required; there is no opt-out.
`)
}

func printBuildHelp(w io.Writer) {
	fmt.Fprint(w, `Usage: wasmgc-go build [flags] [package]

Compile a Go package to a Wasm GC module and a JS runner.

The package argument is a path or import path (default: ".").
Writes <name>.wasm and <name>.wasm.js (or -o path and path.js).

Flags:
  -o path              output Wasm path (default: <package-base>.wasm)
  -target node|browser host target (default: node)
                         node:    executable Node runner next to the Wasm
                         browser: page-loadable module + minified browser wasmgc.js
  -tags list           comma-separated build tags
  -names               emit the Wasm name section (off by default for build)
  -size                print Wasm section sizes to stderr
  -opt none|auto|s|z   Binaryen wasm-opt post-pass (default: none)
                         none: skip (fast, no external deps, deterministic)
                         auto: run wasm-opt --gufa-optimizing -Oz if on PATH, else skip
                         s:    wasm-opt -Os (error if wasm-opt missing; fast)
                         z:    wasm-opt --gufa-optimizing -Oz (error if missing)
                       Typical -opt=z size cut is ~35%+ on large programs.
  -wasm-opt path       wasm-opt binary (default: $WASM_OPT or PATH)
  -vet-fail            treat int64→int conversion warnings as errors
  -goroot path         override the materialized GOROOT cache
  -skip-stdlib         do not materialize GOROOT (packages with no std imports)
  -pure                pure-Go package loader (no go list; auto on GOOS=js)
  -moduleroot path     wasmgc-go module root for std/src runtime rewrites

Examples:
  wasmgc-go build .
  wasmgc-go build -o out/hello.wasm .
  wasmgc-go build -target=browser -o app.wasm .
  wasmgc-go build -names -size -o hello.wasm .
  wasmgc-go build -opt=z -o hello.wasm .
  wasmgc-go build -pure -goroot "$GOROOT" -o out.wasm .

Exit codes: 0 ok, 1 compile/write/opt failure, 2 usage or bad -target/-opt.
`)
}

func printRunHelp(w io.Writer) {
	fmt.Fprint(w, `Usage: wasmgc-go run [flags] [package] [-- program-args]

Compile a package and run it under Node.js with JSPI.

Requires Node.js with Wasm GC and WebAssembly.Suspending (CI: 26.13.1+).
Node 22 is not supported. Arguments after "--" are passed to the program.

Flags:
  -tags list       comma-separated build tags
  -opt none|auto|s|z  wasm-opt post-pass (default: none; keep dev loops fast)
  -wasm-opt path   wasm-opt binary (default: $WASM_OPT or PATH)
  -vet-fail        treat int64→int conversion warnings as errors
  -goroot path     override the materialized GOROOT cache
  -skip-stdlib     do not materialize GOROOT

Examples:
  wasmgc-go run .
  wasmgc-go run . -- -in records.json
  wasmgc-go run -tags=demo .

Exit codes: 0 ok; 1 compile or host failure; program exit code on run failure; 2 usage.
`)
}

func printTestHelp(w io.Writer) {
	fmt.Fprint(w, `Usage: wasmgc-go test [flags] packages…

Compile and run tests for one or more standard-library (or module) packages
under Node.js with JSPI. At least one package import path is required.

Flags:
  -v               verbose test output (-test.v)
  -short           shorter suites (-test.short)
  -run regexp      run only tests matching regexp (-test.run)
  -tags list       comma-separated build tags
  -opt none|auto|s|z  wasm-opt post-pass (default: none)
  -wasm-opt path   wasm-opt binary (default: $WASM_OPT or PATH)
  -timeout dur     per-package run timeout (default 120s)
  -goroot path     override the materialized GOROOT cache
  -skipdir path    per-package skip.txt tree (default: testdata/gotest/stdlib)

Examples:
  wasmgc-go test encoding/json
  wasmgc-go test -v -short strings bytes
  wasmgc-go test -run TestMarshal encoding/json

Exit codes: 0 all packages ok, 1 one or more failed, 2 usage.
`)
}

func printDumpIRHelp(w io.Writer) {
	fmt.Fprint(w, `Usage: wasmgc-go dump-ir [flags] [package]

Lower a package and print the compiler IR text format (golden-test contract).

Flags:
  -o file          write IR to this path (default: stdout)
  -tags list       comma-separated build tags
  -vet-fail        treat int64→int conversion warnings as errors
  -goroot path     override the materialized GOROOT cache
  -skip-stdlib     do not materialize GOROOT

Examples:
  wasmgc-go dump-ir .
  wasmgc-go dump-ir -o /tmp/ir.txt .

Exit codes: 0 ok, 1 compile failure, 2 usage.
`)
}

func printVersionHelp(w io.Writer) {
	fmt.Fprint(w, `Usage: wasmgc-go version

Print wasmgc-go version, the host Go toolchain, OS/ARCH, the vendored
stdlib pin (when available), and the module path.

Example:
  wasmgc-go version
`)
}

func printStdHelp(w io.Writer) {
	fmt.Fprint(w, `Usage: wasmgc-go std <subcommand> [arguments]

Standard-library tooling for the pinned GOROOT.

Subcommands:
  check         type-check and unsafe-check manifest-supported packages
  materialize   build the cache GOROOT for the pin
  inventory     scan packages for unsafe/finalizer/dynamic-reflect sites
  gaps          list rewrite APIs missing versus upstream (default js/wasm)

Examples:
  wasmgc-go std gaps
  wasmgc-go std check
  wasmgc-go std materialize
  wasmgc-go help std gaps
`)
}

func printStdCheckHelp(w io.Writer) {
	fmt.Fprint(w, `Usage: wasmgc-go std check [flags]

Type-check and unsafe-check packages from the stdlib manifest.

Flags:
  -p list    comma-separated package list (default: manifest supported set)
  -json      emit JSON results

Examples:
  wasmgc-go std check
  wasmgc-go std check -p fmt,strings
`)
}

func printStdMaterializeHelp(w io.Writer) {
	fmt.Fprint(w, `Usage: wasmgc-go std materialize

Build the materialized GOROOT cache for the pinned Go stdlib version.
Prints the cache path and pin on success.
`)
}

func printStdInventoryHelp(w io.Writer) {
	fmt.Fprint(w, `Usage: wasmgc-go std inventory [flags]

Scan packages for unsupported unsafe, finalizer, and dynamic-reflect sites.

Flags:
  -o path    write report JSON (default: docs/stdlib/inventory.json)

Examples:
  wasmgc-go std inventory
  wasmgc-go std inventory -o /tmp/inventory.json
`)
}

func printStdGapsHelp(w io.Writer) {
	fmt.Fprint(w, `Usage: wasmgc-go std gaps [flags]

List rewrite APIs present upstream but missing from std/src rewrites.
See also docs/stdlib-gaps.md.

Flags:
  -goos name     upstream GOOS for the file set (default: js)
  -goarch name   upstream GOARCH for the file set (default: wasm)

Examples:
  wasmgc-go std gaps
  wasmgc-go std gaps -goos=js -goarch=wasm
`)
}
