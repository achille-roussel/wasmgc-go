package main

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/achille-roussel/wasmgc-go/internal/pipeline"
	"github.com/achille-roussel/wasmgc-go/internal/wasmopt"
)

const stackTraceWant = `self main.inner main.go 66
up main.outer main.go 75
up2 main.main main.go 170
far none
callers0 runtime.Callers main.frames@main.go:34 main.inner@main.go:70 main.outer@main.go:75 main.main@main.go:170 runtime.main runtime.goexit
callers2 main.inner@main.go:71 main.outer@main.go:75 main.main@main.go:170 runtime.main runtime.goexit
value main.T.value main.go 80
pointer main.(*T).pointer main.go 82
line main.lineDirective custom.go 500
line-frames main.lineDirective@custom.go:501 main.main@main.go:173 runtime.main runtime.goexit
nofile main.lineDirective ?? 700
closure main.closure.func1 main.go 88
closure-up main.closure main.go 91
body
defer main.deferred main.go 95
defer-up main.withDefer main.go 102
defer main.deferred main.go 95
defer-up main.withDeferReturn main.go 106
panic main.frames@main.go:34 main.withPanic.func1@main.go:116 runtime.gopanic main.boom@main.go:110 main.withPanic@main.go:118 main.main@main.go:177 runtime.main runtime.goexit
fault main.withFault main.go 127
deep 24
goroutine main.frames@main.go:34 main.worker@main.go:141 runtime.goexit
reflect main.outer main.go 74 true
stack main.main@main.go:190
debug runtime/debug.Stack main.main@main.go:192
panic-stack runtime/debug.Stack main.panicStack.func1@main.go:164 panic main.boom@main.go:110 main.panicStack@main.go:166 main.main@main.go:193
`

// TestStackTraceE2E checks the runtime stack-introspection APIs with and
// without wasm-opt.
func TestStackTraceE2E(t *testing.T) {
	if !pipeline.Default.Real() {
		t.Fatal("expected real lowerer")
	}
	if !jspiAvailable(t) {
		t.Fatal("JSPI (WebAssembly.Suspending) required; need Node.js 25+")
	}
	exe := buildDriver(t)
	goroot := materializeGOROOT(t, exe)
	cases := []struct{ name, want string }{
		{"stack_trace", stackTraceWant},
		{"framepos_lines", framePosLinesWant},
	}
	for _, opt := range []string{"none", "z"} {
		t.Run(opt, func(t *testing.T) {
			if opt != "none" {
				if _, err := wasmopt.ResolveBin(wasmopt.Options{}); err != nil {
					if os.Getenv("WASMGC_REQUIRE_WASM_OPT") == "1" {
						t.Fatal(err)
					}
					t.Skip("wasm-opt not installed")
				}
			}
			for _, c := range cases {
				if opt == "none" && c.name == "framepos_lines" {
					continue // covered by TestFramePosLinesE2E
				}
				t.Run(c.name, func(t *testing.T) {
					dir := t.TempDir()
					for _, n := range []string{"main.go", "go.mod"} {
						data, err := os.ReadFile(filepath.Join("testdata", c.name, n))
						if err != nil {
							t.Fatal(err)
						}
						if err := os.WriteFile(filepath.Join(dir, n), data, 0o644); err != nil {
							t.Fatal(err)
						}
					}
					cmd := exec.Command(exe, "run", "-goroot", goroot, "-opt="+opt, ".")
					cmd.Dir = dir
					var stdout, stderr bytes.Buffer
					cmd.Stdout = &stdout
					cmd.Stderr = &stderr
					if err := cmd.Run(); err != nil {
						t.Fatalf("run: %v\nstdout=%q stderr=%q", err, stdout.String(), stderr.String())
					}
					if stdout.String() != c.want {
						t.Fatalf("stdout:\n%s\nwant:\n%s\nstderr=%q", stdout.String(), c.want, stderr.String())
					}
				})
			}
		})
	}
}
