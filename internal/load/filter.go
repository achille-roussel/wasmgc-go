// Package load resolves Go packages for wasmgc-go: go list inventory,
// wasmgc build-tag re-filtering, parsing, and type-checking with
// types.StdSizes{WordSize: 4, MaxAlign: 4}.
package load

import (
	"go/build"
	"go/build/constraint"
	"os"
	"path/filepath"
	"strings"
)

// FilterConfig is the wasmgc target used when re-evaluating build constraints.
type FilterConfig struct {
	GOOS      string   // typically "js"
	GOARCH    string   // typically "wasmgc"
	BuildTags []string // typically ["wasmgc"] plus user tags
}

// DefaultFilter is GOOS=js, GOARCH=wasmgc, tag wasmgc.
func DefaultFilter() FilterConfig {
	return FilterConfig{
		GOOS:      "js",
		GOARCH:    "wasmgc",
		BuildTags: []string{"wasmgc"},
	}
}

// wasmgcExperimentTags is the Go 1.27 baseline GOEXPERIMENT set for a
// target whose GOARCH is not register-ABI. build.Default.ToolTags come
// from the compiler's own GOARCH, so a native amd64 host enables
// goexperiment.regabiargs while the same compiler running as Wasm does
// not. That host leak changed which goexperiment files were parsed,
// which shifted token.Pos values and therefore local-type names.
var wasmgcExperimentTags = []string{
	"goexperiment.dwarf5",
	"goexperiment.greenteagc",
	"goexperiment.jsonv2",
	"goexperiment.randomizedheapbase64",
	"goexperiment.sizespecializedmalloc",
}

// wasmgcRelease is the newest go1.N release tag treated as satisfied.
const wasmgcRelease = 27

// Context returns a go/build.Context for MatchFile-based filtering.
// ToolTags are the wasmgc target experiments, not the host toolchain's.
func (c FilterConfig) Context() *build.Context {
	ctx := build.Default
	ctx.GOOS = c.GOOS
	ctx.GOARCH = c.GOARCH
	ctx.BuildTags = append([]string(nil), c.BuildTags...)
	ctx.ToolTags = append([]string(nil), wasmgcExperimentTags...)
	ctx.CgoEnabled = false
	ctx.Compiler = "gc"
	return &ctx
}

// MatchGoFile reports whether a .go file should be kept under the wasmgc filter.
// It evaluates //go:build lines with go/build/constraint and applies filename
// suffix rules: *_js.go and *_wasmgc.go stay, *_wasm.go and other GOARCH
// suffixes drop. A file tagged wasm drops; !wasm comes back.
func (c FilterConfig) MatchGoFile(dir, name string) (bool, error) {
	if !strings.HasSuffix(name, ".go") {
		return false, nil
	}
	// Use go/build.Context.MatchFile: it parses constraints via
	// go/build/constraint and applies goodOSArchFile for name suffixes.
	return c.Context().MatchFile(dir, name)
}

// EvalTags evaluates a //go:build line under the filter config.
// Exposed for tests that exercise go/build/constraint directly.
func (c FilterConfig) EvalTags(line string) (bool, error) {
	expr, err := constraint.Parse(line)
	if err != nil {
		return false, err
	}
	return expr.Eval(c.tagOK), nil
}

func (c FilterConfig) tagOK(tag string) bool {
	if tag == "gc" || tag == c.GOOS || tag == c.GOARCH {
		return true
	}
	if tag == "unix" && unixGOOS(c.GOOS) {
		return true
	}
	if releaseTag(tag) {
		return true
	}
	for _, t := range c.BuildTags {
		if t == tag {
			return true
		}
	}
	for _, t := range wasmgcExperimentTags {
		if t == tag {
			return true
		}
	}
	return false
}

func unixGOOS(goos string) bool {
	switch goos {
	case "aix", "android", "darwin", "dragonfly", "freebsd", "hurd", "illumos", "ios", "linux", "netbsd", "openbsd", "solaris":
		return true
	}
	return false
}

func releaseTag(tag string) bool {
	if !strings.HasPrefix(tag, "go1.") {
		return false
	}
	n := 0
	for _, r := range tag[len("go1."):] {
		if r < '0' || r > '9' {
			return false
		}
		n = n*10 + int(r-'0')
		if n > wasmgcRelease {
			return false
		}
	}
	return n >= 1
}

// ListGoFiles returns the .go file names in dir that pass the filter.
// Test files (*_test.go) are excluded.
func (c FilterConfig) ListGoFiles(dir string) ([]string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		name := e.Name()
		if !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		ok, err := c.MatchGoFile(dir, name)
		if err != nil {
			return nil, err
		}
		if ok {
			out = append(out, filepath.Join(dir, name))
		}
	}
	return out, nil
}
