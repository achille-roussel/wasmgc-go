package main

import (
	"fmt"
	"os"

	"github.com/achille-roussel/wasmgc-go/internal/pipeline"
)

func cmdDumpIR(args []string) int {
	fs := newFlagSet("dump-ir", func() { printDumpIRHelp(os.Stderr) })
	out := fs.String("o", "", "write IR text to this path (default stdout)")
	tags := fs.String("tags", "", "comma-separated build tags")
	vetFail := fs.Bool("vet-fail", false, "treat int64→int conversion warnings as errors")
	goroot := fs.String("goroot", "", "override materialized GOROOT")
	skipStd := fs.Bool("skip-stdlib", false, "do not materialize GOROOT")
	if code := parseFlags(fs, args); code >= 0 {
		return code
	}

	pkg := packageArg(fs)
	text, res, err := pipeline.DumpIR(pipeline.Options{
		Package:    pkg,
		Tags:       splitTags(*tags),
		VetFail:    *vetFail,
		GOROOT:     *goroot,
		SkipStdlib: *skipStd,
	})
	if text != "" {
		if *out == "" {
			fmt.Print(text)
		} else if werr := os.WriteFile(*out, []byte(text), 0o644); werr != nil {
			fmt.Fprintf(os.Stderr, "wasmgc-go dump-ir: write %s: %v\n", *out, werr)
			return 1
		}
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, formatCompileError("dump-ir", err))
		return 1
	}
	if res != nil {
		printWarnings(res.Warnings)
	}
	return 0
}
