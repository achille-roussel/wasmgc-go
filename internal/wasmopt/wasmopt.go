// Package wasmopt runs Binaryen's wasm-opt as an optional post-pass on
// compiled Wasm GC modules. It is a zero-mandatory dependency: callers
// choose when to invoke it, and -opt=auto skips cleanly when the binary
// is not on PATH.
package wasmopt

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// Level selects the wasm-opt optimization profile.
type Level string

const (
	None Level = "none"
	Auto Level = "auto"
	S    Level = "s" // -Os
	Z    Level = "z" // --gufa-optimizing -Oz
)

// ParseLevel validates an -opt flag value.
func ParseLevel(s string) (Level, error) {
	switch Level(strings.ToLower(strings.TrimSpace(s))) {
	case None, "":
		return None, nil
	case Auto:
		return Auto, nil
	case S:
		return S, nil
	case Z:
		return Z, nil
	default:
		return "", fmt.Errorf("unknown -opt %q (want none, auto, s, or z)", s)
	}
}

// Options controls a wasm-opt invocation.
type Options struct {
	Level     Level
	BinPath   string // explicit binary; empty → LookPath / WASM_OPT
	KeepDebug bool   // preserve names / debuginfo when -names was set
	// SourceMap, if non-nil, is passed as --input-source-map; Optimize
	// reads --output-source-map and returns the remapped JSON.
	SourceMap []byte
}

// featureFlags are required for wasmgc-go's Wasm GC + EH output.
// Verified with Binaryen v134.
var featureFlags = []string{
	"--enable-gc",
	"--enable-exception-handling",
	"--enable-reference-types",
	"--enable-multivalue",
	"--enable-bulk-memory",
	"--enable-sign-ext",
	"--enable-nontrapping-float-to-int",
}

// ResolveBin returns the wasm-opt binary path.
// Order: opts.BinPath, WASM_OPT env, LookPath("wasm-opt").
func ResolveBin(opts Options) (string, error) {
	if opts.BinPath != "" {
		return opts.BinPath, nil
	}
	if p := os.Getenv("WASM_OPT"); p != "" {
		return p, nil
	}
	return exec.LookPath("wasm-opt")
}

// InstallHint is the actionable message when wasm-opt is required but missing.
func InstallHint() string {
	return "Install Binaryen (wasm-opt), e.g. https://github.com/WebAssembly/binaryen/releases\n" +
		"or set -wasm-opt=/path/to/wasm-opt / WASM_OPT. Use -opt=none to skip."
}

// Optimize runs wasm-opt on in according to opts.
// Returns in unchanged when Level is None, or Auto and the binary is missing.
// Required levels (s/z) error with InstallHint when the binary is missing.
// When opts.SourceMap is nil, outMap is nil. When optimization is skipped,
// outMap is opts.SourceMap unchanged.
func Optimize(in []byte, opts Options) (out []byte, outMap []byte, err error) {
	passthroughMap := opts.SourceMap
	if opts.Level == None || opts.Level == "" {
		return in, passthroughMap, nil
	}
	bin, err := ResolveBin(opts)
	if err != nil {
		if opts.Level == Auto {
			return in, passthroughMap, nil
		}
		return nil, nil, fmt.Errorf("wasm-opt not found on PATH\n%s", InstallHint())
	}
	if _, err := os.Stat(bin); err != nil {
		if opts.Level == Auto {
			return in, passthroughMap, nil
		}
		return nil, nil, fmt.Errorf("wasm-opt %q: %v\n%s", bin, err, InstallHint())
	}

	dir, err := os.MkdirTemp("", "wasmgc-opt-*")
	if err != nil {
		return nil, nil, fmt.Errorf("wasm-opt temp dir: %w", err)
	}
	defer os.RemoveAll(dir)

	inPath := filepath.Join(dir, "in.wasm")
	outPath := filepath.Join(dir, "out.wasm")
	if err := os.WriteFile(inPath, in, 0o644); err != nil {
		return nil, nil, fmt.Errorf("wasm-opt write input: %w", err)
	}
	if opts.SourceMap != nil {
		inMap, _ := sourceMapPaths(inPath, outPath)
		if err := os.WriteFile(inMap, opts.SourceMap, 0o644); err != nil {
			return nil, nil, fmt.Errorf("wasm-opt write source map: %w", err)
		}
	}

	args := ArgsForTest(inPath, outPath, opts)

	cmd := exec.Command(bin, args...)
	var stderr strings.Builder
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = err.Error()
		}
		return nil, nil, fmt.Errorf("wasm-opt failed: %s", msg)
	}
	out, err = os.ReadFile(outPath)
	if err != nil {
		return nil, nil, fmt.Errorf("wasm-opt read output: %w", err)
	}
	if len(out) == 0 {
		return nil, nil, fmt.Errorf("wasm-opt produced empty output")
	}
	if opts.SourceMap != nil {
		_, outMapPath := sourceMapPaths(inPath, outPath)
		outMap, err = os.ReadFile(outMapPath)
		if err != nil {
			return nil, nil, fmt.Errorf("wasm-opt read source map: %w", err)
		}
	}
	return out, outMap, nil
}

func sourceMapPaths(inPath, outPath string) (inMap, outMap string) {
	inMap = strings.TrimSuffix(inPath, filepath.Ext(inPath)) + ".map"
	outMap = strings.TrimSuffix(outPath, filepath.Ext(outPath)) + ".map"
	return inMap, outMap
}

// ArgsForTest returns the argv wasm-opt would receive (without the binary),
// for unit tests that mock the driver.
//
// -opt=s stays fast (-Os only). -opt=z / auto run --gufa-optimizing before -Oz:
// on ./cmd/wasmgc-go that order beat -Oz --gufa-optimizing for both raw and
// gzip -9 size (do not enable --closed-world; it grew the binary).
func ArgsForTest(inPath, outPath string, opts Options) []string {
	args := append([]string{}, featureFlags...)
	switch opts.Level {
	case S:
		args = append(args, "-Os")
	case Z, Auto:
		args = append(args, "--gufa-optimizing", "-Oz")
	}
	if opts.KeepDebug {
		args = append(args, "--debuginfo")
	}
	if opts.SourceMap != nil {
		inMap, outMap := sourceMapPaths(inPath, outPath)
		args = append(args, "-ism", inMap, "-osm", outMap)
	}
	return append(args, inPath, "-o", outPath)
}
