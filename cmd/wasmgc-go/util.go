package main

import (
	"errors"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/achille-roussel/wasmgc-go/internal/check"
	"github.com/achille-roussel/wasmgc-go/internal/jsglue"
	"github.com/achille-roussel/wasmgc-go/internal/pclntab"
	"github.com/achille-roussel/wasmgc-go/internal/stdlib"
	"github.com/achille-roussel/wasmgc-go/internal/wasm"
	"github.com/achille-roussel/wasmgc-go/internal/wasmopt"
	"github.com/achille-roussel/wasmgc-go/testdata/gotest"
)

func modulePaths() (stdlib.Paths, error) {
	wd, err := os.Getwd()
	if err != nil {
		return stdlib.Paths{}, err
	}
	root, err := stdlib.FindModuleRoot(wd)
	if err != nil {
		return stdlib.Paths{}, err
	}
	return stdlib.DefaultPaths(root)
}

func splitTags(s string) []string {
	if s == "" {
		return nil
	}
	var out []string
	for _, t := range strings.Split(s, ",") {
		t = strings.TrimSpace(t)
		if t != "" {
			out = append(out, t)
		}
	}
	return out
}

func printWarnings(warnings []check.Diagnostic) {
	for _, w := range warnings {
		fmt.Fprintln(os.Stderr, w.String())
	}
}

func packageArg(fs *flag.FlagSet) string {
	args := fs.Args()
	if len(args) == 0 {
		return "."
	}
	return args[0]
}

// newFlagSet builds a FlagSet that returns parse errors instead of exiting,
// so commands can print polished help and return exit code 2 consistently.
func newFlagSet(name string, usage func()) *flag.FlagSet {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	fs.Usage = func() {
		if usage != nil {
			usage()
			return
		}
		fmt.Fprintf(os.Stderr, "Usage of %s:\n", name)
		fs.PrintDefaults()
	}
	return fs
}

// parseFlags parses args. Returns 0 after -h/--help, 2 on flag errors, -1 on success.
func parseFlags(fs *flag.FlagSet, args []string) int {
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	return -1
}

func validateTarget(target string) error {
	switch target {
	case "node", "browser":
		return nil
	default:
		return fmt.Errorf("wasmgc-go: unknown -target %q (want node or browser)\nRun 'wasmgc-go help build' for usage.", target)
	}
}

// parseOptFlag validates -opt and returns the level, or an error for exit 2.
func parseOptFlag(s string) (wasmopt.Level, error) {
	level, err := wasmopt.ParseLevel(s)
	if err != nil {
		return "", fmt.Errorf("wasmgc-go: %v\nRun 'wasmgc-go help build' for usage.", err)
	}
	return level, nil
}

// applyWasmOpt runs the optional Binaryen post-pass. Returns the (possibly
// unchanged) bytes, or an error suitable for printing to stderr.
// When bin carries a wasmgc.pclntab custom section, it is converted to a
// source map, remapped through wasm-opt, and rewritten onto the optimized
// module (Binaryen may drop unknown custom sections).
func applyWasmOpt(bin []byte, level wasmopt.Level, binPath string, keepDebug bool) ([]byte, error) {
	var srcMap []byte
	if payload, err := wasm.CustomSectionPayload(bin, pclntab.SectionName); err == nil && len(payload) > 0 {
		if tab, err := pclntab.Decode(payload); err == nil && tab != nil {
			if sm, err := pclntab.SourceMap(tab); err == nil {
				srcMap = sm
			}
		}
	}
	out, outMap, err := wasmopt.Optimize(bin, wasmopt.Options{
		Level:     level,
		BinPath:   binPath,
		KeepDebug: keepDebug,
		SourceMap: srcMap,
	})
	if err != nil {
		return nil, fmt.Errorf("wasmgc-go: %v", err)
	}
	if len(srcMap) == 0 {
		return out, nil
	}
	stripped, err := wasm.StripCustomSection(out, pclntab.SectionName)
	if err != nil {
		return nil, fmt.Errorf("wasmgc-go: strip pclntab: %v", err)
	}
	out = stripped
	tab, err := pclntab.TableFromSourceMap(outMap)
	if err != nil {
		return nil, fmt.Errorf("wasmgc-go: rebuild pclntab from source map: %v", err)
	}
	if tab != nil && (len(tab.Funcs) > 0 || len(tab.PCs) > 0) {
		out = pclntab.AppendCustomSection(out, pclntab.SectionName, pclntab.Encode(tab))
	}
	return out, nil
}

func formatCompileError(cmd string, err error) string {
	if err == nil {
		return ""
	}
	msg := err.Error()
	// Common load failures → actionable hints.
	switch {
	case strings.Contains(msg, "no Go files"):
		return fmt.Sprintf("wasmgc-go %s: %s\nHint: pass a package directory that contains .go files (for a nested module, cd into it and pass '.').", cmd, msg)
	case strings.Contains(msg, "directory not found") || strings.Contains(msg, "no such file or directory"):
		return fmt.Sprintf("wasmgc-go %s: package or path not found: %s\nHint: check the path exists and is a Go package (try 'ls' / 'go list').", cmd, msg)
	case strings.Contains(msg, "not a main package") || strings.Contains(msg, "no main package"):
		return fmt.Sprintf("wasmgc-go %s: %s\nHint: build/run expect a main package; use 'wasmgc-go test' for library packages.", cmd, msg)
	default:
		return fmt.Sprintf("wasmgc-go %s: %s", cmd, msg)
	}
}

// ensureNodeJSPI verifies Node is on PATH and exposes WebAssembly.Suspending.
func ensureNodeJSPI() error {
	if _, err := exec.LookPath("node"); err != nil {
		return fmt.Errorf("wasmgc-go: node not found on PATH\nJSPI-capable Node.js is required (CI uses 26.13.1+; Node 22 is not supported).\nInstall Node and ensure `node` is available.")
	}
	if err := gotest.EnsureJSPI("node"); err != nil {
		return fmt.Errorf("wasmgc-go: Node.js with Wasm GC and JSPI is required\nNeed WebAssembly.Suspending and WebAssembly.promising (CI: Node.js 26.13.1+).\nNode 22 is not supported even with --experimental-wasm-jspi.\n%v", err)
	}
	return nil
}

// findWasmgcJS locates lib/wasmgc.js (Node/CLI glue) for the Node runner.
// The sibling lib/wasmgc-browser.js must sit next to it. Order: WASMGC_JS
// override, walk from cwd / executable for a source-tree checkout, then the
// bytes embedded in the binary (go:embed via jsglue.Path).
func findWasmgcJS() (string, error) {
	if p := os.Getenv("WASMGC_JS"); p != "" {
		return p, nil
	}
	var candidates []string
	if wd, err := os.Getwd(); err == nil {
		candidates = append(candidates, wd)
	}
	if exe, err := os.Executable(); err == nil {
		candidates = append(candidates, filepath.Dir(exe))
	}
	for _, start := range candidates {
		dir := start
		for {
			candidate := filepath.Join(dir, "lib", "wasmgc.js")
			if _, err := os.Stat(candidate); err == nil {
				return candidate, nil
			}
			candidate = filepath.Join(dir, "..", "lib", "wasmgc.js")
			if abs, err := filepath.Abs(candidate); err == nil {
				if _, err := os.Stat(abs); err == nil {
					return abs, nil
				}
			}
			parent := filepath.Dir(dir)
			if parent == dir {
				break
			}
			dir = parent
		}
	}
	return jsglue.Path()
}
