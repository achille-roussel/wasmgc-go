package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"

	"github.com/achille-roussel/wasmgc-go/internal/pipeline"
)

func cmdRun(args []string) int {
	var progArgs []string
	dash := -1
	for i, a := range args {
		if a == "--" {
			dash = i
			break
		}
	}
	flagArgs := args
	if dash >= 0 {
		flagArgs = args[:dash]
		progArgs = args[dash+1:]
	}

	fs := newFlagSet("run", func() { printRunHelp(os.Stderr) })
	tags := fs.String("tags", "", "comma-separated build tags")
	vetFail := fs.Bool("vet-fail", false, "treat int64→int conversion warnings as errors")
	goroot := fs.String("goroot", "", "override materialized GOROOT")
	skipStd := fs.Bool("skip-stdlib", false, "do not materialize GOROOT")
	pure := fs.Bool("pure", false, "use pure-Go package loader (no go list)")
	moduleroot := fs.String("moduleroot", "", "wasmgc-go module root (std/src rewrites)")
	optFlag := fs.String("opt", "none", "wasm-opt post-pass: none|auto|s|z (default none)")
	wasmOptBin := fs.String("wasm-opt", "", "path to wasm-opt (default: WASM_OPT or PATH)")
	if code := parseFlags(fs, flagArgs); code >= 0 {
		return code
	}

	optLevel, err := parseOptFlag(*optFlag)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 2
	}
	if err := ensureNodeJSPI(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}

	pkg := packageArg(fs)
	res, err := pipeline.Compile(pipeline.Options{
		Package:           pkg,
		Tags:              splitTags(*tags),
		Names:             true, // run leaves names on
		VetFail:           *vetFail,
		GOROOT:            *goroot,
		SkipStdlib:        *skipStd,
		Pure:              *pure,
		ModuleRoot:        *moduleroot,
		SynthPrintRuntime: false, // std/src/runtime linked via rtlink
	})
	if err != nil {
		fmt.Fprintln(os.Stderr, formatCompileError("run", err))
		return 1
	}
	printWarnings(res.Warnings)

	wasmBytes, err := applyWasmOpt(res.Wasm, optLevel, *wasmOptBin, true)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}

	dir, err := os.MkdirTemp("", "wasmgc-run-*")
	if err != nil {
		fmt.Fprintf(os.Stderr, "wasmgc-go run: temp dir: %v\n", err)
		return 1
	}
	defer os.RemoveAll(dir)
	wasmPath := filepath.Join(dir, "prog.wasm")
	if err := os.WriteFile(wasmPath, wasmBytes, 0o644); err != nil {
		fmt.Fprintf(os.Stderr, "wasmgc-go run: write wasm: %v\n", err)
		return 1
	}

	glue, err := findWasmgcJS()
	if err != nil {
		fmt.Fprintf(os.Stderr, "wasmgc-go run: locate wasmgc.js: %v\n", err)
		return 1
	}
	// Match test.go: deep json cycle nests need growable Wasm + large JS stack.
	nodeArgs := []string{"--experimental-wasm-growable-stacks", "--stack-size=65536", glue, wasmPath}
	if len(progArgs) > 0 {
		nodeArgs = append(nodeArgs, "--")
		nodeArgs = append(nodeArgs, progArgs...)
	}
	cmd := exec.Command("node", nodeArgs...)
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	cmd.Stdin = os.Stdin
	if err := cmd.Run(); err != nil {
		if ee, ok := err.(*exec.ExitError); ok {
			return ee.ExitCode()
		}
		fmt.Fprintf(os.Stderr, "wasmgc-go run: node: %v\n", err)
		return 1
	}
	return 0
}
