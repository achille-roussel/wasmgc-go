package main

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/achille-roussel/wasmgc-go/internal/pipeline"
)

// TestM1EmptyMainE2E is the M1 exit gate: wasmgc-go run of empty main exits 0,
// the module is under 2048 bytes with names off, and dump-ir matches the golden.
func TestM1EmptyMainE2E(t *testing.T) {
	if !pipeline.Default.Real() {
		t.Fatal("expected real lowerer wired in pipeline.Default")
	}
	runEmptyMainM1(t)
}

// TestM2PrintlnE2E is the M2 hello gate: println("hello, world") under node.
// Size is linked against std/src/runtime print (rtlink); budget stays 8192.
// Baseline with codegen SynthPrintRuntime alone was 378 bytes; with Go
// printint/printnl + intrinsic printstring expect under ~2 KiB.
func TestM2PrintlnE2E(t *testing.T) {
	if !pipeline.Default.Real() {
		t.Fatal("expected real lowerer wired in pipeline.Default")
	}
	runM2(t, "println", "hello, world\n", 8192)
}

// TestM2FibE2E prints fib(20) → 6765 with no extra NUL.
func TestM2FibE2E(t *testing.T) {
	if !pipeline.Default.Real() {
		t.Fatal("expected real lowerer wired in pipeline.Default")
	}
	runM2(t, "fib", "6765\n", 0)
}

// TestGenericMaxE2E: monomorphized Max/Identity and Pair[T].First.
func TestGenericMaxE2E(t *testing.T) {
	if !pipeline.Default.Real() {
		t.Fatal("expected real lowerer wired in pipeline.Default")
	}
	runM2(t, "generic_max", "7\n2\n9\n5\n", 16384)
}

// TestPrintlnFloatE2E: println of float32/64 and complex128.
func TestPrintlnFloatE2E(t *testing.T) {
	if !pipeline.Default.Real() {
		t.Fatal("expected real lowerer wired in pipeline.Default")
	}
	runM2(t, "println_float", "3.14\n1.5\n7\n1 2 3 4\n(5+6i)\n", 65536)
}

// TestAppendNilE2E: append(slice, nil) with pointer and interface elems.
func TestAppendNilE2E(t *testing.T) {
	if !pipeline.Default.Real() {
		t.Fatal("expected real lowerer wired in pipeline.Default")
	}
	runM2(t, "append_nil", "1\n7\n1\n", 16384)
}

// TestMethodExprNilE2E: T.M(recv, nil) method expression with untyped nil.
func TestMethodExprNilE2E(t *testing.T) {
	if !pipeline.Default.Real() {
		t.Fatal("expected real lowerer wired in pipeline.Default")
	}
	runM2(t, "method_expr_nil", "5\n3\n5\n0\n", 16384)
}

// TestIfaceMethodExprE2E: I.m MethodExpr + defer of iface method via OpIfaceCall.
func TestIfaceMethodExprE2E(t *testing.T) {
	if !pipeline.Default.Real() {
		t.Fatal("expected real lowerer wired in pipeline.Default")
	}
	runM2(t, "iface_method_expr", "7\n7\nclosed\n", 16384)
}

// TestStringRuneE2E: string(rune) links unicode.utf8.AppendRune without import.
func TestStringRuneE2E(t *testing.T) {
	if !pipeline.Default.Real() {
		t.Fatal("expected real lowerer wired in pipeline.Default")
	}
	runM2(t, "string_rune", "A\n世\n", 16384)
}

// TestM3AppendE2E: slice lit + append → 4\n4\n.
func TestM3AppendE2E(t *testing.T) {
	if !pipeline.Default.Real() {
		t.Fatal("expected real lowerer wired in pipeline.Default")
	}
	runM2(t, "append", "4\n4\n", 16384)
}

// TestM3StructValueE2E: callee field write does not change caller.
func TestM3StructValueE2E(t *testing.T) {
	if !pipeline.Default.Real() {
		t.Fatal("expected real lowerer wired in pipeline.Default")
	}
	runM2(t, "struct_value", "1\n", 16384)
}

// TestM3FieldPtrE2E: global *int = &s.X; write through; print s.X.
func TestM3FieldPtrE2E(t *testing.T) {
	if !pipeline.Default.Real() {
		t.Fatal("expected real lowerer wired in pipeline.Default")
	}
	runM2(t, "field_ptr", "7\n", 16384)
}

// TestM3NewIntE2E: new(int) written through.
func TestM3NewIntE2E(t *testing.T) {
	if !pipeline.Default.Real() {
		t.Fatal("expected real lowerer wired in pipeline.Default")
	}
	runM2(t, "new_int", "3\n", 16384)
}

// TestIfaceUnwrapAssertE2E: error → .(interface{Unwrap() error}) and the
// matching type-switch arm need assert-site itabs (desc.synthesizeAssertItabs).
func TestIfaceUnwrapAssertE2E(t *testing.T) {
	if !pipeline.Default.Real() {
		t.Fatal("expected real lowerer wired in pipeline.Default")
	}
	runM2(t, "iface_unwrap_assert", "inner\ninner\n", 32768)
}

// TestTypeAssertCalleeE2E: f.(func(T))(x) — TypeAssertExpr as call Fun.
func TestTypeAssertCalleeE2E(t *testing.T) {
	if !pipeline.Default.Real() {
		t.Fatal("expected real lowerer wired in pipeline.Default")
	}
	runM2(t, "typeassert_callee", "42\n", 32768)
}

func runM2(t *testing.T, name, wantStdout string, maxSize int) {
	t.Helper()
	dir := t.TempDir()
	srcDir := filepath.Join("testdata", name)
	for _, n := range []string{"main.go", "go.mod"} {
		data, err := os.ReadFile(filepath.Join(srcDir, n))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, n), data, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	exe := buildDriver(t)
	if maxSize > 0 {
		wasmPath := filepath.Join(dir, name+".wasm")
		cmd := exec.Command(exe, "build", "-skip-stdlib", "-o", wasmPath, ".")
		cmd.Dir = dir
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("build: %v\n%s", err, out)
		}
		wasm, err := os.ReadFile(wasmPath)
		if err != nil {
			t.Fatal(err)
		}
		if len(wasm) > maxSize {
			t.Fatalf("wasm size %d > %d", len(wasm), maxSize)
		}
		t.Logf("%s.wasm size = %d", name, len(wasm))
	}
	cmd := exec.Command(exe, "run", "-skip-stdlib", ".")
	cmd.Dir = dir
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		t.Fatalf("run: %v\nstdout=%q stderr=%q", err, stdout.String(), stderr.String())
	}
	if stdout.String() != wantStdout {
		t.Fatalf("stdout %q, want %q", stdout.String(), wantStdout)
	}
}

func runEmptyMainM1(t *testing.T) {
	t.Helper()
	dir := t.TempDir()
	srcDir := filepath.Join("testdata", "empty_main")
	for _, name := range []string{"main.go", "go.mod"} {
		data, err := os.ReadFile(filepath.Join(srcDir, name))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, name), data, 0o644); err != nil {
			t.Fatal(err)
		}
	}

	exe := buildDriver(t)

	cmd := exec.Command(exe, "dump-ir", "-skip-stdlib", ".")
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("dump-ir: %v\n%s", err, out)
	}
	got := string(out)
	wantBytes, err := os.ReadFile(filepath.Join(srcDir, "empty_main.ir"))
	if err != nil {
		t.Fatal(err)
	}
	want := string(wantBytes)
	if !strings.HasSuffix(want, "\n") {
		want += "\n"
	}
	if !strings.HasSuffix(got, "\n") {
		got += "\n"
	}
	if got != want {
		t.Fatalf("dump-ir mismatch\n--- got\n%s--- want\n%s", got, want)
	}

	wasmPath := filepath.Join(dir, "empty.wasm")
	cmd = exec.Command(exe, "build", "-skip-stdlib", "-o", wasmPath, ".")
	cmd.Dir = dir
	out, err = cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("build: %v\n%s", err, out)
	}
	wasm, err := os.ReadFile(wasmPath)
	if err != nil {
		t.Fatal(err)
	}
	if len(wasm) > 2048 {
		t.Fatalf("wasm size %d > 2048", len(wasm))
	}
	t.Logf("empty main wasm size = %d", len(wasm))

	cmd = exec.Command(exe, "run", "-skip-stdlib", ".")
	cmd.Dir = dir
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		t.Fatalf("run: %v\nstdout=%q stderr=%q", err, stdout.String(), stderr.String())
	}
	if stdout.Len() != 0 {
		t.Fatalf("run stdout not empty: %q", stdout.String())
	}
}

var (
	driverOnce sync.Once
	driverExe  string
	driverGlue string
	driverErr  error
)

func buildDriver(t *testing.T) string {
	t.Helper()
	driverOnce.Do(func() {
		dir, err := os.MkdirTemp("", "wasmgc-go-driver-*")
		if err != nil {
			driverErr = err
			return
		}
		exe := filepath.Join(dir, "wasmgc-go")
		cmd := exec.Command("go", "build", "-o", exe, ".")
		cmd.Dir = "."
		out, err := cmd.CombinedOutput()
		if err != nil {
			driverErr = fmt.Errorf("go build driver: %v\n%s", err, out)
			return
		}
		// Point the driver at the repo glue; the test package lives in a temp module.
		glue, err := filepath.Abs(filepath.Join("..", "..", "lib", "wasmgc.js"))
		if err != nil {
			driverErr = err
			return
		}
		if _, err := os.Stat(glue); err != nil {
			driverErr = fmt.Errorf("lib/wasmgc.js: %v", err)
			return
		}
		driverExe = exe
		driverGlue = glue
	})
	if driverErr != nil {
		t.Fatal(driverErr)
	}
	t.Setenv("WASMGC_JS", driverGlue)
	return driverExe
}

func TestVersion(t *testing.T) {
	exe := buildDriver(t)
	out, err := exec.Command(exe, "version").CombinedOutput()
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(out), "wasmgc-go") {
		t.Fatalf("version: %s", out)
	}
}

// --- M5: closures, defer, panic, recover (docs/design/08, 09) ---

func TestM5DeferPrintE2E(t *testing.T) {
	if !pipeline.Default.Real() {
		t.Fatal("expected real lowerer")
	}
	runM2(t, "defer_print", "hi\nbye\n", 8192)
}

func TestM5RecoverPanicE2E(t *testing.T) {
	if !pipeline.Default.Real() {
		t.Fatal("expected real lowerer")
	}
	// panicBounds / deferStartDepth grow EH + deferRun (~10KiB names-off).
	runM2(t, "recover_panic", "boom\n", 12288)
}

func TestM5RePanicE2E(t *testing.T) {
	if !pipeline.Default.Real() {
		t.Fatal("expected real lowerer")
	}
	runM2(t, "re_panic", "again\n", 12288)
}

func TestM5IndexRecoverE2E(t *testing.T) {
	if !pipeline.Default.Real() {
		t.Fatal("expected real lowerer")
	}
	runM2(t, "index_recover", "runtime error: index out of range [5] with length 3\n", 8192)
}

func TestM5UnrecoveredPanicE2E(t *testing.T) {
	if !pipeline.Default.Real() {
		t.Fatal("expected real lowerer")
	}
	runM5Exit(t, "unrecovered_panic", 2, "", "panic: x\n\n", 8192)
}

func TestM5ClosureMutE2E(t *testing.T) {
	if !pipeline.Default.Real() {
		t.Fatal("expected real lowerer")
	}
	runM2(t, "closure_mut", "2\n", 8192)
}

// Type-switch case vars must sync into capture cells (assignLocalSync).
// Bare assignVar left the cell at the preamble zero so post-capture reads
// saw nil (go/types MapType later().describef(e.Key)).

// TestDeferStructArgE2E: deferred calls snapshot struct arguments by value
// so later in-place assignment of the source cannot rewrite the snapshot
// (go/types Checker.funcBody saves environment this way).
func TestDeferStructArgE2E(t *testing.T) {
	if !pipeline.Default.Real() {
		t.Fatal("expected real lowerer")
	}
	runM2(t, "defer_struct_arg", "2 20\n1 10\n", 16384)
}

// TestNestedStructLitE2E: nested struct fields in a composite literal must
// clone so later in-place assignment of the source does not rewrite stored values.
func TestNestedStructLitE2E(t *testing.T) {
	if !pipeline.Default.Real() {
		t.Fatal("expected real lowerer")
	}
	runM2(t, "nested_struct_lit", "0 1 0 true\n1 2 1 false\n2 3 2 true\n", 16384)
}

func TestM5TypeSwitchCaptureE2E(t *testing.T) {
	if !pipeline.Default.Real() {
		t.Fatal("expected real lowerer")
	}
	runM2(t, "typeswitch_capture", "ok\n", 8192)
}

const framePosLinesWant = "same-line ok\nmulti ok\nloop ok\nbounds ok\nnil ok\niface-eq ok\nrange-expr ok\ncontinue-post ok\npromo ok\nrangefunc ok\niface-switch ok\n"

// TestFramePosLinesE2E checks exact Caller / panic line numbers resolved
// through the pclntab.
func TestFramePosLinesE2E(t *testing.T) {
	if !pipeline.Default.Real() {
		t.Fatal("expected real lowerer")
	}
	if !jspiAvailable(t) {
		t.Fatal("JSPI (WebAssembly.Suspending) required; need Node.js 25+")
	}
	dir := t.TempDir()
	srcDir := filepath.Join("testdata", "framepos_lines")
	for _, n := range []string{"main.go", "go.mod"} {
		data, err := os.ReadFile(filepath.Join(srcDir, n))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, n), data, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	exe := buildDriver(t)
	goroot := materializeGOROOT(t, exe)
	cmd := exec.Command(exe, "run", "-goroot", goroot, ".")
	cmd.Dir = dir
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		t.Fatalf("run: %v\nstdout=%q stderr=%q", err, stdout.String(), stderr.String())
	}
	want := framePosLinesWant
	if stdout.String() != want {
		t.Fatalf("stdout %q, want %q\nstderr=%q", stdout.String(), want, stderr.String())
	}
}

// TestGOROOTBug348E2E runs $GOROOT/test/fixedbugs/bug348.go: a nil deref while
// evaluating a range expression must report the range line (17), not the
// function's closing brace.
func TestGOROOTBug348E2E(t *testing.T) {
	if !pipeline.Default.Real() {
		t.Fatal("expected real lowerer")
	}
	if !jspiAvailable(t) {
		t.Fatal("JSPI (WebAssembly.Suspending) required; need Node.js 25+")
	}
	src := findBug348(t)
	dir := t.TempDir()
	data, err := os.ReadFile(src)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "bug348.go"), data, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module bug348\n\ngo 1.22\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	exe := buildDriver(t)
	goroot := materializeGOROOT(t, exe)
	cmd := exec.Command(exe, "run", "-goroot", goroot, ".")
	cmd.Dir = dir
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		t.Fatalf("run: %v\nstdout=%q stderr=%q", err, stdout.String(), stderr.String())
	}
	if strings.Contains(stdout.String(), "BUG:") {
		t.Fatalf("bug348 failed: stdout=%q stderr=%q", stdout.String(), stderr.String())
	}
}

func findBug348(t *testing.T) string {
	t.Helper()
	cands := []string{
		os.Getenv("WASMGC_GOROOT"),
		filepath.Join(os.Getenv("HOME"), ".cache/wasmgc-go/src-go1.27.4"),
		filepath.Join(os.Getenv("HOME"), "gosrc/go"),
		filepath.Join(os.Getenv("HOME"), "gosrc"),
	}
	for _, root := range cands {
		if root == "" {
			continue
		}
		p := filepath.Join(root, "test", "fixedbugs", "bug348.go")
		if _, err := os.Stat(p); err == nil {
			return p
		}
		p = filepath.Join(root, "go", "test", "fixedbugs", "bug348.go")
		if _, err := os.Stat(p); err == nil {
			return p
		}
	}
	t.Skip("GOROOT test/fixedbugs/bug348.go not found")
	return ""
}

// TestCallerFrameRingE2E: many calls and deferred closures must leave the
// reported call stack intact.
func TestCallerFrameRingE2E(t *testing.T) {
	if !pipeline.Default.Real() {
		t.Fatal("expected real lowerer")
	}
	if !jspiAvailable(t) {
		t.Fatal("JSPI (WebAssembly.Suspending) required; need Node.js 25+")
	}
	dir := t.TempDir()
	srcDir := filepath.Join("testdata", "caller_frame_ring")
	for _, n := range []string{"main.go", "go.mod"} {
		data, err := os.ReadFile(filepath.Join(srcDir, n))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, n), data, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	exe := buildDriver(t)
	goroot := materializeGOROOT(t, exe)
	cmd := exec.Command(exe, "run", "-goroot", goroot, ".")
	cmd.Dir = dir
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		t.Fatalf("run: %v\nstdout=%q stderr=%q", err, stdout.String(), stderr.String())
	}
	if stdout.String() != "ok\n" {
		t.Fatalf("stdout %q, want %q", stdout.String(), "ok\n")
	}
}

// TestLoopAddrE2E: &x of a loop-body or range local is distinct each trip.
func TestLoopAddrE2E(t *testing.T) {
	if !pipeline.Default.Real() {
		t.Fatal("expected real lowerer wired in pipeline.Default")
	}
	runM2(t, "loop_addr", "1 2 3\n1 2 3\n0 1 2\n1 2 false\n", 32768)
}

// TestRangeFuncSliceShrinkE2E: slice writes before a range-over-func capture
// must survive continue (issue69507 all = all[:k]).
func TestRangeFuncSliceShrinkE2E(t *testing.T) {
	if !pipeline.Default.Real() {
		t.Fatal("expected real lowerer wired in pipeline.Default")
	}
	runM2(t, "rangefunc_slice_shrink", "ok 3\n", 32768)
}

// TestCapturedForIndexE2E: captured 3-clause i must advance; a stale cell
// restored after i++ livelocks gcgort's `go func() { a <- i }()`.
func TestCapturedForIndexE2E(t *testing.T) {
	if !pipeline.Default.Real() {
		t.Fatal("expected real lowerer wired in pipeline.Default")
	}
	runM2(t, "captured_for_index", "5 0 1 2 3 4\n", 32768)
}

// TestRangeAssignAddrE2E: assign-form range reuses v so &v aliases; DEFINE-form
// range vars stay per-iteration (escape.go range_escapes2 vs Go 1.22).
func TestRangeAssignAddrE2E(t *testing.T) {
	if !pipeline.Default.Real() {
		t.Fatal("expected real lowerer wired in pipeline.Default")
	}
	runM2(t, "range_assign_addr", "assign 102 102 same true\ndefine 101 102 same false\n", 32768)
}

// TestLoopStructAddrE2E: address-taken struct copies in a loop must be distinct
// (go/types.replaceRecvType newsig := *sig; &newsig).
func TestLoopStructAddrE2E(t *testing.T) {
	if !pipeline.Default.Real() {
		t.Fatal("expected real lowerer wired in pipeline.Default")
	}
	runM2(t, "loop_struct_addr", "multi 1 99 2 88 same false\nloop0 1 10 same01 false\nloop1 2 20\nloop2 3 30\n", 32768)
}

// TestSplitSeqLenE2E: range-over-func `for len(s) > 0` must unwrap capture cells.
func TestSplitSeqLenE2E(t *testing.T) {
	if !pipeline.Default.Real() {
		t.Fatal("expected real lowerer wired in pipeline.Default")
	}
	runM8(t, "splitseq_len", "3\n3\n", 256*1024)
}

// TestClosAppendE2E: `for len(q) > 0` must see appends performed by a closure.
func TestClosAppendE2E(t *testing.T) {
	if !pipeline.Default.Real() {
		t.Fatal("expected real lowerer wired in pipeline.Default")
	}
	runM2(t, "clos_append", "2 true\n", 16384)
}

// TestClosParamE2E: a Go param or capture named "clos" must not collide with
// the implicit closure receiver (stage1 defer lowering trapped on this).
func TestClosParamE2E(t *testing.T) {
	if !pipeline.Default.Real() {
		t.Fatal("expected real lowerer wired in pipeline.Default")
	}
	runM2(t, "clos_param", "10\n10\n4\n", 16384)
}

// TestAddrSliceE2E: append to a slice whose address is taken later in the
// function must still be visible. Lazy cells missed the store when &s was
// lowered after the append (stage1 deferClosure dropped builtin defer args).
func TestAddrSliceE2E(t *testing.T) {
	if !pipeline.Default.Real() {
		t.Fatal("expected real lowerer wired in pipeline.Default")
	}
	runM2(t, "addr_slice", "1 1\n", 16384)
}

// TestValueRecvAddrE2E: a value receiver that is cloned and then addressed
// must not mutate the caller's object (base64 StdEncoding vs RawStdEncoding).
func TestValueRecvAddrE2E(t *testing.T) {
	if !pipeline.Default.Real() {
		t.Fatal("expected real lowerer wired in pipeline.Default")
	}
	runM2(t, "value_recv_addr", "1 -1\n", 16384)
}

func TestM5StrConcatE2E(t *testing.T) {
	if !pipeline.Default.Real() {
		t.Fatal("expected real lowerer")
	}
	runM2(t, "strcat", "ab\n", 8192)
}

func TestM5MethodValE2E(t *testing.T) {
	if !pipeline.Default.Real() {
		t.Fatal("expected real lowerer")
	}
	runM2(t, "method_val", "7\n", 8192)
}

// --- M6: maps (docs/design/03, 04, 08, 09) ---
// Concurrent map write detection (go vet) is out of scope for M6.

func TestM6MapIntE2E(t *testing.T) {
	if !pipeline.Default.Real() {
		t.Fatal("expected real lowerer")
	}
	runM6(t, "m6_map_int", "2\n20\n30\n")
}

func TestM6MapStringE2E(t *testing.T) {
	if !pipeline.Default.Real() {
		t.Fatal("expected real lowerer")
	}
	runM6(t, "m6_map_string", "1\n2\n2\n")
}

func TestM6MapLiteralE2E(t *testing.T) {
	if !pipeline.Default.Real() {
		t.Fatal("expected real lowerer")
	}
	runM6(t, "m6_map_literal", "2\n10\n20\n")
}

func TestM6MapCommaOkE2E(t *testing.T) {
	if !pipeline.Default.Real() {
		t.Fatal("expected real lowerer")
	}
	runM6(t, "m6_map_commaok", "7\n1\n0\n0\n")
}

func TestM6MapClearE2E(t *testing.T) {
	if !pipeline.Default.Real() {
		t.Fatal("expected real lowerer")
	}
	runM6(t, "m6_map_clear", "0\n0\n")
}

func TestM6MapNilE2E(t *testing.T) {
	if !pipeline.Default.Real() {
		t.Fatal("expected real lowerer")
	}
	runM6Exit(t, "m6_map_nil", 2, "0\n0\n", "assignment to entry in nil map")
}

func TestM6MapNaNE2E(t *testing.T) {
	if !pipeline.Default.Real() {
		t.Fatal("expected real lowerer")
	}
	runM6(t, "m6_map_nan", "notfound\n2\n")
}

func TestM6MapRangeSeedE2E(t *testing.T) {
	if !pipeline.Default.Real() {
		t.Fatal("expected real lowerer")
	}
	runM6(t, "m6_map_range", "ok\n")
}

func TestM6MapDeleteRangeE2E(t *testing.T) {
	if !pipeline.Default.Real() {
		t.Fatal("expected real lowerer")
	}
	// 5 entries visited, sum 0+10+20+30+40, map empty after deleting each current key.
	runM6(t, "m6_map_delete_range", "5\n100\n0\n")
}

func TestM6MapOpAssignE2E(t *testing.T) {
	if !pipeline.Default.Real() {
		t.Fatal("expected real lowerer")
	}
	runM6(t, "m6_map_opassign", "16\n3\n")
}

func TestM6MapKeysE2E(t *testing.T) {
	if !pipeline.Default.Real() {
		t.Fatal("expected real lowerer")
	}
	runM6(t, "m6_map_keys", "1\n2\n1\n8\n1\n9\n3\n4\n1\n11\n12\n")
}

func TestM6MapHashPtrE2E(t *testing.T) {
	if !pipeline.Default.Real() {
		t.Fatal("expected real lowerer")
	}
	runM6(t, "m6_map_hash_ptr", "10\n20\n30\n3\n100\n200\n300\n100\n42\n")
}

func TestM6MapHashIfaceE2E(t *testing.T) {
	if !pipeline.Default.Real() {
		t.Fatal("expected real lowerer")
	}
	runM6(t, "m6_map_hash_iface", "10\n20\n30\n3\n10\n40\n70\npanic\n")
}

func TestM6MapHashUnhashableE2E(t *testing.T) {
	if !pipeline.Default.Real() {
		t.Fatal("expected real lowerer")
	}
	const pre = "runtime error: hash of unhashable type "
	runM6(t, "m6_map_hash_unhashable", pre+"main.T\n"+pre+"main.A\n"+pre+"[1][]int\n"+pre+"main.T\n"+pre+"main.A\n")
}

func TestM6MapHashStructE2E(t *testing.T) {
	if !pipeline.Default.Real() {
		t.Fatal("expected real lowerer")
	}
	runM6(t, "m6_map_hash_struct", "1\n8\n8\n12\n1\n2\n1\n2\nnotfound\n3\n1\n6\n")
}

func TestM6MapHashTombE2E(t *testing.T) {
	if !pipeline.Default.Real() {
		t.Fatal("expected real lowerer")
	}
	runM6(t, "m6_map_hash_tomb", "1000\n999500\n0\n")
}

func TestM6MapHashLargeE2E(t *testing.T) {
	if !pipeline.Default.Real() {
		t.Fatal("expected real lowerer")
	}
	runM6(t, "m6_map_hash_large", "50000\n0\n")
}

func runM6(t *testing.T, name, wantStdout string) {
	t.Helper()
	runM6Exit(t, name, 0, wantStdout, "")
}

func runM6Exit(t *testing.T, name string, wantExit int, wantStdout, wantStderrSubstr string) {
	t.Helper()
	dir := t.TempDir()
	srcDir := filepath.Join("testdata", name)
	for _, n := range []string{"main.go", "go.mod"} {
		data, err := os.ReadFile(filepath.Join(srcDir, n))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, n), data, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	exe := buildDriver(t)
	wasmPath := filepath.Join(dir, name+".wasm")
	cmd := exec.Command(exe, "build", "-skip-stdlib", "-o", wasmPath, ".")
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("build: %v\n%s", err, out)
	}
	wasm, err := os.ReadFile(wasmPath)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("%s.wasm size = %d (names off)", name, len(wasm))

	cmd = exec.Command(exe, "run", "-skip-stdlib", ".")
	cmd.Dir = dir
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err = cmd.Run()
	ec := 0
	if err != nil {
		if ee, ok := err.(*exec.ExitError); ok {
			ec = ee.ExitCode()
		} else {
			t.Fatalf("run: %v\nstdout=%q stderr=%q", err, stdout.String(), stderr.String())
		}
	}
	if ec != wantExit {
		t.Fatalf("exit %d, want %d\nstdout=%q stderr=%q", ec, wantExit, stdout.String(), stderr.String())
	}
	if stdout.String() != wantStdout {
		t.Fatalf("stdout %q, want %q", stdout.String(), wantStdout)
	}
	if wantStderrSubstr != "" && !strings.Contains(stderr.String(), wantStderrSubstr) {
		t.Fatalf("stderr %q, want substring %q", stderr.String(), wantStderrSubstr)
	}
}

// --- M7: goroutines, channels, select (docs/design/04, 07, 08) ---

func jspiAvailable(t *testing.T) bool {
	t.Helper()
	for _, node := range jspiNodeCandidates() {
		out, err := exec.Command(node, "-e",
			`try{new WebAssembly.Suspending(()=>{});process.exit(0)}catch(e){process.exit(1)}`).CombinedOutput()
		if err == nil {
			t.Logf("JSPI available via %s", node)
			return true
		}
		t.Logf("JSPI unavailable via %s: %v %s", node, err, out)
	}
	return false
}

// jspiNodeCandidates lists node binaries that may expose WebAssembly.Suspending
// (Node 25+ / 26.13.1 in CI). Prefer PATH "node", then common install locations.
func jspiNodeCandidates() []string {
	cands := []string{"node"}
	if home, err := os.UserHomeDir(); err == nil {
		cands = append(cands,
			filepath.Join(home, ".nvm/versions/node/v26.13.1/bin/node"),
			filepath.Join(home, ".nvm/versions/node/v26.13.0/bin/node"),
		)
	}
	cands = append(cands, "/usr/local/bin/node")
	return cands
}

// jspiNodePATH prepends a JSPI-capable node directory to PATH when found.
func jspiNodePATH() string {
	p := os.Getenv("PATH")
	for _, node := range jspiNodeCandidates() {
		if node == "node" {
			continue
		}
		if _, err := os.Stat(node); err != nil {
			continue
		}
		out, err := exec.Command(node, "-e",
			`try{new WebAssembly.Suspending(()=>{});process.exit(0)}catch(e){process.exit(1)}`).CombinedOutput()
		if err == nil {
			dir := filepath.Dir(node)
			if p == "" {
				return dir
			}
			return dir + string(os.PathListSeparator) + p
		}
		_ = out
	}
	return p
}

func materializeGOROOT(t *testing.T, exe string) string {
	t.Helper()
	cmd := exec.Command(exe, "std", "materialize")
	cmd.Dir = "."
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("std materialize: %v\n%s", err, out)
	}
	// "materialized GOROOT <path> (pin ...)"
	line := strings.TrimSpace(string(out))
	const prefix = "materialized GOROOT "
	if !strings.HasPrefix(line, prefix) {
		t.Fatalf("unexpected materialize output: %q", line)
	}
	rest := strings.TrimPrefix(line, prefix)
	if i := strings.Index(rest, " "); i >= 0 {
		rest = rest[:i]
	}
	return rest
}

func runM7(t *testing.T, name, wantStdout, wantStderrSubstr string, wantExit int) {
	t.Helper()
	if !jspiAvailable(t) {
		t.Fatal("JSPI (WebAssembly.Suspending) required; need Node.js 25+")
	}
	dir := t.TempDir()
	srcDir := filepath.Join("testdata", name)
	for _, n := range []string{"main.go", "go.mod"} {
		data, err := os.ReadFile(filepath.Join(srcDir, n))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, n), data, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	exe := buildDriver(t)
	goroot := materializeGOROOT(t, exe)

	wasmPath := filepath.Join(dir, name+".wasm")
	cmd := exec.Command(exe, "build", "-goroot", goroot, "-o", wasmPath, ".")
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("build: %v\n%s", err, out)
	}
	wasm, err := os.ReadFile(wasmPath)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("%s.wasm size = %d", name, len(wasm))

	cmd = exec.Command(exe, "run", "-goroot", goroot, ".")
	cmd.Dir = dir
	env := os.Environ()
	env = append(env, "PATH="+jspiNodePATH())
	cmd.Env = env
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err = cmd.Run()
	ec := 0
	if err != nil {
		if ee, ok := err.(*exec.ExitError); ok {
			ec = ee.ExitCode()
		} else {
			t.Fatalf("run: %v\nstdout=%q stderr=%q", err, stdout.String(), stderr.String())
		}
	}
	if ec != wantExit {
		t.Fatalf("exit %d, want %d\nstdout=%q stderr=%q", ec, wantExit, stdout.String(), stderr.String())
	}
	if stdout.String() != wantStdout {
		t.Fatalf("stdout %q, want %q", stdout.String(), wantStdout)
	}
	if wantStderrSubstr != "" && !strings.Contains(stderr.String(), wantStderrSubstr) {
		t.Fatalf("stderr %q, want substring %q", stderr.String(), wantStderrSubstr)
	}
}

func TestM7ChanBufE2E(t *testing.T) {
	if !pipeline.Default.Real() {
		t.Fatal("expected real lowerer")
	}
	runM7(t, "m7_chan_buf", "7\n", "", 0)
}

func TestM7ChanUnbufE2E(t *testing.T) {
	if !pipeline.Default.Real() {
		t.Fatal("expected real lowerer")
	}
	runM7(t, "m7_chan_unbuf", "7\n", "", 0)
}

func TestM7TwoWaitersE2E(t *testing.T) {
	if !pipeline.Default.Real() {
		t.Fatal("expected real lowerer")
	}
	runM7(t, "m7_two_waiters", "30\n", "", 0)
}

func TestM7SelectDefaultE2E(t *testing.T) {
	if !pipeline.Default.Real() {
		t.Fatal("expected real lowerer")
	}
	runM7(t, "m7_select_default", "default\n", "", 0)
}

func TestM7SelectParkE2E(t *testing.T) {
	if !pipeline.Default.Real() {
		t.Fatal("expected real lowerer")
	}
	runM7(t, "m7_select_park", "99\n", "", 0)
}

func TestM7SelectCommaOkE2E(t *testing.T) {
	if !pipeline.Default.Real() {
		t.Fatal("expected real lowerer")
	}
	runM7(t, "m7_select_commaok", "7\n", "", 0)
}

func TestM7SelectValueE2E(t *testing.T) {
	if !pipeline.Default.Real() {
		t.Fatal("expected real lowerer")
	}
	runM7(t, "m7_select_value", "recv 3 4\nsel 5 6\narr 7 8\nsend 9 10\nasend 11 12\n", "", 0)
}

func TestM7ChanRangeE2E(t *testing.T) {
	if !pipeline.Default.Real() {
		t.Fatal("expected real lowerer")
	}
	runM7(t, "m7_chan_range", "6\n", "", 0)
}

func TestM7ChanCloseE2E(t *testing.T) {
	if !pipeline.Default.Real() {
		t.Fatal("expected real lowerer")
	}
	runM7(t, "m7_chan_close", "1\n", "", 0)
}

func TestM7ChanLenCapE2E(t *testing.T) {
	if !pipeline.Default.Real() {
		t.Fatal("expected real lowerer")
	}
	runM7(t, "m7_chan_lencap", "2\n4\n", "", 0)
}

func TestM7OnceE2E(t *testing.T) {
	if !pipeline.Default.Real() {
		t.Fatal("expected real lowerer")
	}
	runM7(t, "m7_once", "1\n", "", 0)
}

func TestM7PanicGoroutineE2E(t *testing.T) {
	if !pipeline.Default.Real() {
		t.Fatal("expected real lowerer")
	}
	runM7(t, "m7_panic_g", "", "panic: boom", 2)
}

func TestM7SelectTimeoutE2E(t *testing.T) {
	if !pipeline.Default.Real() {
		t.Fatal("expected real lowerer")
	}
	runM7(t, "m7_select_timeout", "timeout\n", "", 0)
}

func TestM7WaitGroupE2E(t *testing.T) {
	if !pipeline.Default.Real() {
		t.Fatal("expected real lowerer")
	}
	runM7(t, "m7_waitgroup", "3\n", "", 0)
}

func TestM7MutexE2E(t *testing.T) {
	if !pipeline.Default.Real() {
		t.Fatal("expected real lowerer")
	}
	runM7(t, "m7_mutex", "1\n", "", 0)
}

func TestSemaUncontendedE2E(t *testing.T) {
	if !pipeline.Default.Real() {
		t.Fatal("expected real lowerer")
	}
	runOsProgram(t, "sema_uncontended", "ok\n", nil, nil)
}

func TestSemaContendedE2E(t *testing.T) {
	if !pipeline.Default.Real() {
		t.Fatal("expected real lowerer")
	}
	runOsProgram(t, "sema_contended", "ok\n", nil, nil)
}

func TestSemaStolenWakeupE2E(t *testing.T) {
	if !pipeline.Default.Real() {
		t.Fatal("expected real lowerer")
	}
	runOsProgram(t, "sema_stolen", "ok\n", nil, nil)
}

func TestM7DeadlockE2E(t *testing.T) {
	if !pipeline.Default.Real() {
		t.Fatal("expected real lowerer")
	}
	runM7(t, "m7_deadlock", "fatal error: all goroutines are asleep - deadlock!\n", "", 2)
}

func TestM7MainReturnE2E(t *testing.T) {
	if !pipeline.Default.Real() {
		t.Fatal("expected real lowerer")
	}
	// Queued goroutine must NOT run (macrotask after main microtask exit).
	runM7(t, "m7_main_return", "main\n", "", 0)
}

func TestM7MainParkE2E(t *testing.T) {
	if !pipeline.Default.Real() {
		t.Fatal("expected real lowerer")
	}
	runM7(t, "m7_main_park", "9\n", "", 0)
}

// --- M8: fmt (docs/design/03, 08, 09) ---

func TestM8FmtHelloE2E(t *testing.T) {
	if !pipeline.Default.Real() {
		t.Fatal("expected real lowerer")
	}
	// ~230 KiB after unitLookup (no time.unitMap) + AssertItabs filter
	// (cuts dead time.Ticker / Stringer leaks from #66–#71). Same-env #65 is
	// ~175 KiB; remaining gap is fmt/reflect/map/panic-assert.
	runM8(t, "m8_fmt_hello", "hello\n", 250*1024)
}

func TestM8FmtIntE2E(t *testing.T) {
	if !pipeline.Default.Real() {
		t.Fatal("expected real lowerer")
	}
	runM8(t, "m8_fmt_int", "42\n", 0)
}

func TestM8FmtStructE2E(t *testing.T) {
	if !pipeline.Default.Real() {
		t.Fatal("expected real lowerer")
	}
	runM8(t, "m8_fmt_struct", "{3}\n", 0)
}

// TestFmtErrorPrintlnE2E: Println(fmt.Errorf(...)) must call Error, not print
// the wrapError struct. The error iface is boxed as-is into []any.
func TestFmtErrorPrintlnE2E(t *testing.T) {
	if !pipeline.Default.Real() {
		t.Fatal("expected real lowerer")
	}
	runM8Host(t, "fmt_error_println")
}

// TestFmtComplexNestedE2E: complex fields/elems must keep fmtComplex after
// Interface kind-arm prune (printValue Kind 15/16 + printArg type arms).
func TestFmtComplexNestedE2E(t *testing.T) {
	if !pipeline.Default.Real() {
		t.Fatal("expected real lowerer")
	}
	runM8Host(t, "fmt_complex_nested")
}

// TestFmtReflectTypeE2E: passing reflect.Type to fmt keeps the Type itab
// (not an any-itab). handleMethods must still call String.
func TestFmtReflectTypeE2E(t *testing.T) {
	if !pipeline.Default.Real() {
		t.Fatal("expected real lowerer")
	}
	runM8Host(t, "fmt_reflect_type")
}

// TestFmtArrayFormatterE2E: array elements reach Formatter through
// printValue/Interface without a static box of the element type.
func TestFmtArrayFormatterE2E(t *testing.T) {
	if !pipeline.Default.Real() {
		t.Fatal("expected real lowerer")
	}
	runM8Host(t, "fmt_array_formatter")
}

// TestFmtIndirectSprintfE2E: taking fmt.Sprintf as a value (variable or map)
// after a direct constant-format Printf must keep the indirect call's verbs.
func TestFmtIndirectSprintfE2E(t *testing.T) {
	if !pipeline.Default.Real() {
		t.Fatal("expected real lowerer")
	}
	runM8Host(t, "fmt_indirect_sprintf")
}

// TestReflectImplementsIfaceE2E: iface→iface and Implements(any) must stay
// true after slim ReflectImplements (liveAny × ifaces is not enough).
func TestReflectImplementsIfaceE2E(t *testing.T) {
	if !pipeline.Default.Real() {
		t.Fatal("expected real lowerer")
	}
	runM8(t, "reflect_implements_iface", "true\ntrue\ntrue\ntrue\nfalse\n", 0)
}

func TestM8FmtMapE2E(t *testing.T) {
	if !pipeline.Default.Real() {
		t.Fatal("expected real lowerer")
	}
	// Single-key map so %v text is deterministic without sorting in the test.
	runM8(t, "m8_fmt_map", "map[b:2]\n", 0)
}

func TestM8FmtFloatE2E(t *testing.T) {
	if !pipeline.Default.Real() {
		t.Fatal("expected real lowerer")
	}
	runM8Host(t, "m8_fmt_float")
}

func TestM8FmtQuoteE2E(t *testing.T) {
	if !pipeline.Default.Real() {
		t.Fatal("expected real lowerer")
	}
	runM8Host(t, "m8_fmt_quote")
}

// Cross-package any boxing: pkga never calls fmt; main prints returned any.
func TestM8FmtCrossPkgBoxE2E(t *testing.T) {
	if !pipeline.Default.Real() {
		t.Fatal("expected real lowerer")
	}
	runM8Host(t, "fmt_cross_pkg_box")
}

// Cross-package panic → recover → fmt.Println.
func TestM8FmtCrossPkgPanicE2E(t *testing.T) {
	if !pipeline.Default.Real() {
		t.Fatal("expected real lowerer")
	}
	runM8Host(t, "fmt_cross_pkg_panic")
}

// sync.Map / context.WithValue filled in another package, printed in main.
func TestM8FmtCrossPkgStoreE2E(t *testing.T) {
	if !pipeline.Default.Real() {
		t.Fatal("expected real lowerer")
	}
	runM8Host(t, "fmt_cross_pkg_store")
}

// log.Println without a direct fmt call in main (log calls fmt).
func TestM8FmtLogPrintlnE2E(t *testing.T) {
	if !pipeline.Default.Real() {
		t.Fatal("expected real lowerer")
	}
	runM8Host(t, "fmt_log_println")
}

// chan any / []any produced in another package, printed in main.
func TestM8FmtCrossPkgChanE2E(t *testing.T) {
	if !pipeline.Default.Real() {
		t.Fatal("expected real lowerer")
	}
	runM8Host(t, "fmt_cross_pkg_chan")
}

// Runtime nil-deref panic recovered and printed via fmt.Println(recover()).
func TestM8FmtRecoverRuntimeE2E(t *testing.T) {
	if !pipeline.Default.Real() {
		t.Fatal("expected real lowerer")
	}
	runM8Host(t, "fmt_recover_runtime")
}

// Packed fieldName blob uses u8 lengths; names >255 must fall back to if-chain.
func TestM8FmtLongFieldNameE2E(t *testing.T) {
	if !pipeline.Default.Real() {
		t.Fatal("expected real lowerer")
	}
	runM8Host(t, "fmt_long_field_name")
}

// TestFuseConst0ArrayE2E: 0 == s.arr[0] / 0 != … / len/cap must not fuse
// i32.const 0 with i32.eq across struct.get/array.get (Round 5 peephole bug).
func TestFuseConst0ArrayE2E(t *testing.T) {
	if !pipeline.Default.Real() {
		t.Fatal("expected real lowerer")
	}
	want := "true\nfalse\ntrue\nfalse\nfalse\ntrue\nfalse\ntrue\nif-eq\nif-ne\n"
	runM8(t, "fuse_const0_array", want, 0)
}

// --- Round 7: codegen / lowering compaction soundness ---

func TestRound7PrologueZeroE2E(t *testing.T) {
	if !pipeline.Default.Real() {
		t.Fatal("expected real lowerer")
	}
	want := "0\ncaught\n1\ncaught2\n"
	runM8(t, "round7_prologue_zero", want, 0)
}

func TestRound7BCEE2E(t *testing.T) {
	if !pipeline.Default.Real() {
		t.Fatal("expected real lowerer")
	}
	want := "6\ncaught-shrink\ncaught-idx\ncaught-cstyle\ncaught-outlined\n"
	runM8(t, "round7_bce", want, 0)
}

func TestRound7StrlitE2E(t *testing.T) {
	if !pipeline.Default.Real() {
		t.Fatal("expected real lowerer")
	}
	want := "hello\nhello\n"
	runM8(t, "round7_strlit", want, 0)
}

func TestRound7SoundnessE2E(t *testing.T) {
	if !pipeline.Default.Real() {
		t.Fatal("expected real lowerer")
	}
	want := "7\n0\n0\n0\n2\n" +
		"caught-if\ncaught-if-assign\ncaught-and\ncaught-addr\ncaught-closure\ncaught-global\n" +
		"caught-bce-closure\ncaught-bce-global\ncaught-bce-addr\ncaught-bce-len\ncaught-bce-inner\n" +
		"caught-slice3\ncaught-goto\ncaught-for-break\ncaught-range-break\n"
	runM8(t, "round7_soundness", want, 0)
}

// --- Round 6: MethodByName / REFLECTMETHOD soundness ---

// TestReflectMethodByNameConstE2E: MethodByName("Keep") works and Drop is
// pruned from the compiled IR (cmd/link-style constant-name tracking).
func TestReflectMethodByNameConstE2E(t *testing.T) {
	if !pipeline.Default.Real() {
		t.Fatal("expected real lowerer")
	}
	runM8(t, "reflect_methodbyname_const", "7\n", 0)

	exe := buildDriver(t)
	goroot := materializeGOROOT(t, exe)
	dir := t.TempDir()
	copyTestdataDir(t, "reflect_methodbyname_const", dir)
	cmd := exec.Command(exe, "dump-ir", "-goroot", goroot, ".")
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("dump-ir: %v\n%s", err, out)
	}
	irText := string(out)
	if !strings.Contains(irText, "func main.T.Keep(") {
		t.Fatal("Keep method missing from IR")
	}
	if strings.Contains(irText, "func main.T.Drop(") {
		t.Fatal("Drop should be pruned from IR when only MethodByName(\"Keep\") is used")
	}
}

// TestReflectMethodByNameDynE2E: non-constant MethodByName keeps Drop.
func TestReflectMethodByNameDynE2E(t *testing.T) {
	if !pipeline.Default.Real() {
		t.Fatal("expected real lowerer")
	}
	runM8(t, "reflect_methodbyname_dyn", "7\n99\n", 0)
}

// TestReflectMethodByNameEscapeE2E: escaping MethodByName method value keeps Drop.
func TestReflectMethodByNameEscapeE2E(t *testing.T) {
	if !pipeline.Default.Real() {
		t.Fatal("expected real lowerer")
	}
	runM8(t, "reflect_methodbyname_escape", "7\n99\n", 0)
}

// TestReflectMethodNumE2E: Method(i)/NumMethod enumeration keeps Drop.
func TestReflectMethodNumE2E(t *testing.T) {
	if !pipeline.Default.Real() {
		t.Fatal("expected real lowerer")
	}
	runM8(t, "reflect_method_num", "2\n106\n", 0)
}

// TestReflectMethodByNameNumMethodE2E: MethodByName("Keep") plus NumMethod
// must keep all exported methods so NumMethod returns 2, not 1.
func TestReflectMethodByNameNumMethodE2E(t *testing.T) {
	if !pipeline.Default.Real() {
		t.Fatal("expected real lowerer")
	}
	runM8(t, "reflect_methodbyname_nummethod", "7\n2\n2\n99\n", 0)
}

// TestInitDropSideEffectE2E: func init() { _ = bump2() } must run.
func TestInitDropSideEffectE2E(t *testing.T) {
	if !pipeline.Default.Real() {
		t.Fatal("expected real lowerer")
	}
	runM8(t, "init_drop_side_effect", "99\n", 0)
}

// copyTestdataDir copies testdata/<name> into dst, including subpackages.
func copyTestdataDir(t *testing.T, name, dst string) {
	t.Helper()
	src := filepath.Join("testdata", name)
	err := filepath.Walk(src, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, path)
		if err != nil {
			return err
		}
		target := filepath.Join(dst, rel)
		if info.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		return os.WriteFile(target, data, 0o644)
	})
	if err != nil {
		t.Fatal(err)
	}
}

// runM8Host builds/runs a fmt program and requires output byte-identical to host go run.
// Compares CombinedOutput so log.Println (stderr) programs match too.
func runM8Host(t *testing.T, name string) {
	t.Helper()
	if !jspiAvailable(t) {
		t.Fatal("JSPI (WebAssembly.Suspending) required; need Node.js 25+")
	}
	dir := t.TempDir()
	copyTestdataDir(t, name, dir)

	host := exec.Command("go", "run", ".")
	host.Dir = dir
	hostOut, err := host.CombinedOutput()
	if err != nil {
		t.Fatalf("host go run: %v\n%s", err, hostOut)
	}

	exe := buildDriver(t)
	goroot := materializeGOROOT(t, exe)
	cmd := exec.Command(exe, "run", "-goroot", goroot, ".")
	cmd.Dir = dir
	env := os.Environ()
	env = append(env, "PATH="+jspiNodePATH())
	cmd.Env = env
	wasmOut, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("wasm run: %v\n%s", err, wasmOut)
	}
	if string(wasmOut) != string(hostOut) {
		t.Fatalf("output not byte-identical to host go run\ngot:\n%s\nwant:\n%s", wasmOut, hostOut)
	}
}

// runM8 builds/runs a fmt program against a materialized GOROOT.
// maxSize > 0 enforces a names-off Wasm size budget (bytes).
// JSPI is always required (no opt-out).
func runM8(t *testing.T, name, wantStdout string, maxSize int) {
	t.Helper()
	runM8Args(t, name, wantStdout, maxSize, nil)
}

// runM8Args is runM8 with optional program args after "--".
func runM8Args(t *testing.T, name, wantStdout string, maxSize int, progArgs []string) {
	t.Helper()
	if !jspiAvailable(t) {
		t.Fatal("JSPI (WebAssembly.Suspending) required; need Node.js 25+")
	}
	dir := t.TempDir()
	srcDir := filepath.Join("testdata", name)
	for _, n := range []string{"main.go", "go.mod"} {
		data, err := os.ReadFile(filepath.Join(srcDir, n))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, n), data, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	exe := buildDriver(t)
	goroot := materializeGOROOT(t, exe)

	wasmPath := filepath.Join(dir, name+".wasm")
	cmd := exec.Command(exe, "build", "-goroot", goroot, "-o", wasmPath, ".")
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("build: %v\n%s", err, out)
	}
	wasm, err := os.ReadFile(wasmPath)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("%s.wasm size = %d (names off)", name, len(wasm))
	if maxSize > 0 && len(wasm) > maxSize {
		t.Fatalf("%s.wasm size %d exceeds budget %d", name, len(wasm), maxSize)
	}

	runArgs := []string{"run", "-goroot", goroot, "."}
	if len(progArgs) > 0 {
		runArgs = append(runArgs, "--")
		runArgs = append(runArgs, progArgs...)
	}
	cmd = exec.Command(exe, runArgs...)
	cmd.Dir = dir
	env := os.Environ()
	env = append(env, "PATH="+jspiNodePATH())
	cmd.Env = env
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err = cmd.Run()
	ec := 0
	if err != nil {
		if ee, ok := err.(*exec.ExitError); ok {
			ec = ee.ExitCode()
		} else {
			t.Fatalf("run: %v\nstdout=%q stderr=%q", err, stdout.String(), stderr.String())
		}
	}
	if ec != 0 {
		t.Fatalf("exit %d, want 0\nstdout=%q stderr=%q", ec, stdout.String(), stderr.String())
	}
	if stdout.String() != wantStdout {
		t.Fatalf("stdout %q, want %q", stdout.String(), wantStdout)
	}
}

// --- M9: time.Now, os.Args, os.Write (docs/design/07, 09) ---

func TestM9TimeNowE2E(t *testing.T) {
	if !pipeline.Default.Real() {
		t.Fatal("expected real lowerer")
	}
	runM8(t, "m9_time_now", "1\n", 0)
}

func TestM9OsArgsE2E(t *testing.T) {
	if !pipeline.Default.Real() {
		t.Fatal("expected real lowerer")
	}
	runM8Args(t, "m9_os_args", "hello\n", 0, []string{"hello", "world"})
}

func TestM9OsWriteE2E(t *testing.T) {
	if !pipeline.Default.Real() {
		t.Fatal("expected real lowerer")
	}
	runM8(t, "m9_os_write", "0\n", 0)
}

func TestOsEnvE2E(t *testing.T) {
	if !pipeline.Default.Real() {
		t.Fatal("expected real lowerer")
	}
	runOsProgram(t, "os_env", "ok\n", []string{"WASMGC_OS_ENV=from-host"}, nil)
}

func TestOsFsE2E(t *testing.T) {
	if !pipeline.Default.Real() {
		t.Fatal("expected real lowerer")
	}
	// Sparse file past signed 32-bit: exercises FileInfo.Size without | 0.
	bigPath := filepath.Join(t.TempDir(), "big.bin")
	bf, err := os.Create(bigPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := bf.Truncate(1<<31 + 101); err != nil {
		t.Fatal(err)
	}
	if err := bf.Close(); err != nil {
		t.Fatal(err)
	}
	runOsProgram(t, "os_fs", "ok\n", []string{"WASMGC_BIG=" + bigPath}, nil)
}

func TestOsStdinE2E(t *testing.T) {
	if !pipeline.Default.Real() {
		t.Fatal("expected real lowerer")
	}
	runOsProgram(t, "os_stdin", "piped-stdin-ok\n", nil, []byte("piped-stdin-ok\n"))
}

func TestUniqueMakeE2E(t *testing.T) {
	if !pipeline.Default.Real() {
		t.Fatal("expected real lowerer")
	}
	runOsProgram(t, "unique_make", "ok\n", nil, nil)
}

func TestContextCauseE2E(t *testing.T) {
	if !pipeline.Default.Real() {
		t.Fatal("expected real lowerer")
	}
	runOsProgram(t, "context_cause", "ok\n", nil, nil)
}

func TestRWMutexE2E(t *testing.T) {
	if !pipeline.Default.Real() {
		t.Fatal("expected real lowerer")
	}
	runOsProgram(t, "rwmutex", "ok\n", nil, nil)
}

// runOsProgram builds and runs a testdata program with optional extra env and stdin.
func runOsProgram(t *testing.T, name, wantStdout string, extraEnv []string, stdin []byte) {
	t.Helper()
	if !jspiAvailable(t) {
		t.Fatal("JSPI (WebAssembly.Suspending) required; need Node.js 25+")
	}
	dir := t.TempDir()
	srcDir := filepath.Join("testdata", name)
	for _, n := range []string{"main.go", "go.mod"} {
		data, err := os.ReadFile(filepath.Join(srcDir, n))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, n), data, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	exe := buildDriver(t)
	goroot := materializeGOROOT(t, exe)
	cmd := exec.Command(exe, "run", "-goroot", goroot, ".")
	cmd.Dir = dir
	env := os.Environ()
	env = append(env, "PATH="+jspiNodePATH())
	env = append(env, extraEnv...)
	cmd.Env = env
	if stdin != nil {
		cmd.Stdin = bytes.NewReader(stdin)
	}
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		t.Fatalf("run %s: %v\nstdout=%q stderr=%q", name, err, stdout.String(), stderr.String())
	}
	if stdout.String() != wantStdout {
		t.Fatalf("%s stdout %q, want %q\nstderr=%q", name, stdout.String(), wantStdout, stderr.String())
	}
}

func TestM9ReflectTagE2E(t *testing.T) {
	if !pipeline.Default.Real() {
		t.Fatal("expected real lowerer")
	}
	runM8(t, "m9_reflect_tag", "name\nok\n", 0)
}

func TestM9ReflectMakeE2E(t *testing.T) {
	if !pipeline.Default.Real() {
		t.Fatal("expected real lowerer")
	}
	runM8(t, "m9_reflect_make", "7\n3\n1\n", 0)
}

// TestR10MakeSliceZeroSizeE2E: reflect.MakeSlice on []struct{} may use
// len/cap > 1<<26 (no backing store); non-zero elem types still panic.
func TestR10MakeSliceZeroSizeE2E(t *testing.T) {
	if !pipeline.Default.Real() {
		t.Fatal("expected real lowerer")
	}
	runM8(t, "r10_makeslice_zerosize", "ok\n", 0)
}

// TestMakeSliceEngineLimitE2E: make([]T, n) with n above the Wasm engine
// array.new limit must panicmakeslice* (recoverable), not RuntimeError.
func TestMakeSliceEngineLimitE2E(t *testing.T) {
	if !pipeline.Default.Real() {
		t.Fatal("expected real lowerer")
	}
	runM8(t, "makeslice_engine_limit", "ok\n", 0)
}

func TestM9ReflectNestedArrayE2E(t *testing.T) {
	if !pipeline.Default.Real() {
		t.Fatal("expected real lowerer")
	}
	runM8(t, "m9_reflect_nested_array", "ok\n", 0)
}

func TestM9ReflectAppendE2E(t *testing.T) {
	if !pipeline.Default.Real() {
		t.Fatal("expected real lowerer")
	}
	runM8(t, "m9_reflect_append", "ok 5 8\n", 0)
}

func TestM9ReflectDynE2E(t *testing.T) {
	if !pipeline.Default.Real() {
		t.Fatal("expected real lowerer")
	}
	runM8(t, "m9_reflect_dyn", "9\nok\n", 0)
}

// TestReflectArraySliceE2E: reflect.Value.Slice/Slice3 on nested arrays,
// named array elems, deep arrays, and structs with array fields.
func TestReflectArraySliceE2E(t *testing.T) {
	if !pipeline.Default.Real() {
		t.Fatal("expected real lowerer")
	}
	want := "" +
		"ok aoa len 2\n" +
		"ok aoa[0] len 2\n" +
		"ok aoa[0][0] 3\n" +
		"ok aoa writeback 99\n" +
		"ok named len 2\n" +
		"ok named[1] len 2\n" +
		"ok named[1][1] 13\n" +
		"ok deep len 1\n" +
		"ok deep[0][1][0] 8\n" +
		"ok structarr len 2\n" +
		"ok structarr[1].A len 2\n" +
		"ok structarr[1].A[0] 22\n" +
		"ok slice3 len 1\n" +
		"ok slice3 cap 2\n" +
		"ok slice3[0][1] 2\n"
	runM8(t, "reflect_array_slice", want, 0)
}

// TestPtrCompositeLitE2E: pointer used only inside a struct/array/map composite
// literal must keep its address (escape analysis).
func TestPtrCompositeLitE2E(t *testing.T) {
	if !pipeline.Default.Real() {
		t.Fatal("expected real lowerer")
	}
	runM2(t, "ptr_composite_lit", "struct 42\narray 7\nmap 99\n", 16384)
}

// TestDeferNamedStructE2E: named-result struct zeros must peel outside try so
// catch paths never local.get an uninitialized non-defaultable ref.
func TestDeferNamedStructE2E(t *testing.T) {
	if !pipeline.Default.Real() {
		t.Fatal("expected real lowerer")
	}
	runM2(t, "defer_named_struct", "1 ok\n", 16384)
}

// --- Round 9: Instantiated-type soundness (time / []byte keep paths alive) ---

func TestR9TimeInstantiatedE2E(t *testing.T) {
	if !pipeline.Default.Real() {
		t.Fatal("expected real lowerer")
	}
	runM8Host(t, "r9_time_instantiated")
}

func TestR9BytesInstantiatedE2E(t *testing.T) {
	if !pipeline.Default.Real() {
		t.Fatal("expected real lowerer")
	}
	runM8Host(t, "r9_bytes_instantiated")
}

func TestR9SliceOfByteE2E(t *testing.T) {
	if !pipeline.Default.Real() {
		t.Fatal("expected real lowerer")
	}
	runM8Host(t, "r9_sliceof_byte")
}

func TestR9PkgInitBytesE2E(t *testing.T) {
	if !pipeline.Default.Real() {
		t.Fatal("expected real lowerer")
	}
	runM8Host(t, "r9_pkg_init_bytes")
}

func TestR9IfaceReturnE2E(t *testing.T) {
	if !pipeline.Default.Real() {
		t.Fatal("expected real lowerer")
	}
	runM8Host(t, "r9_iface_return")
}

func TestR9MarshalerNewE2E(t *testing.T) {
	if !pipeline.Default.Real() {
		t.Fatal("expected real lowerer")
	}
	runM8Host(t, "r9_marshaler_new")
}

func TestR9MarshalerIfaceE2E(t *testing.T) {
	if !pipeline.Default.Real() {
		t.Fatal("expected real lowerer")
	}
	runM8Host(t, "r9_marshaler_iface")
}

func TestR9UnmarshalerNewE2E(t *testing.T) {
	if !pipeline.Default.Real() {
		t.Fatal("expected real lowerer")
	}
	runM8Host(t, "r9_unmarshaler_new")
}

func TestR9TypeForStructOfE2E(t *testing.T) {
	if !pipeline.Default.Real() {
		t.Fatal("expected real lowerer")
	}
	runM8Host(t, "r9_typefor_structof")
}

func TestR9TypeForHelperE2E(t *testing.T) {
	if !pipeline.Default.Real() {
		t.Fatal("expected real lowerer")
	}
	runM8Host(t, "r9_typefor_helper")
}

func TestR9TypeForSliceE2E(t *testing.T) {
	if !pipeline.Default.Real() {
		t.Fatal("expected real lowerer")
	}
	runM8Host(t, "r9_typefor_slice")
}

func TestR9TypeForPickE2E(t *testing.T) {
	if !pipeline.Default.Real() {
		t.Fatal("expected real lowerer")
	}
	runM8Host(t, "r9_typefor_pick")
}

// --- Round 11: ReflectReachable / any-flow type pruning ---

func TestR11JsonNestedE2E(t *testing.T) {
	if !pipeline.Default.Real() {
		t.Fatal("expected real lowerer")
	}
	runM8Host(t, "r11_json_nested")
}

func TestR11TypeForInspectE2E(t *testing.T) {
	if !pipeline.Default.Real() {
		t.Fatal("expected real lowerer")
	}
	runM8Host(t, "r11_typefor_inspect")
}

func TestR11IfaceWidenE2E(t *testing.T) {
	if !pipeline.Default.Real() {
		t.Fatal("expected real lowerer")
	}
	runM8Host(t, "r11_iface_widen")
}

func TestR11TimeNowJsonE2E(t *testing.T) {
	if !pipeline.Default.Real() {
		t.Fatal("expected real lowerer")
	}
	runM8Host(t, "r11_time_now_json")
}

func TestR11ReflectCtorsE2E(t *testing.T) {
	if !pipeline.Default.Real() {
		t.Fatal("expected real lowerer")
	}
	runM8Host(t, "r11_reflect_ctors")
}

func TestR11JsonAnyE2E(t *testing.T) {
	if !pipeline.Default.Real() {
		t.Fatal("expected real lowerer")
	}
	runM8Host(t, "r11_json_any")
}

func TestR11IfaceWidenCallE2E(t *testing.T) {
	if !pipeline.Default.Real() {
		t.Fatal("expected real lowerer")
	}
	runM8Host(t, "r11_iface_widen_call")
}

func TestR11MapOfJsonE2E(t *testing.T) {
	if !pipeline.Default.Real() {
		t.Fatal("expected real lowerer")
	}
	runM8Host(t, "r11_mapof_json")
}

func TestR11JsonNilMarshalerE2E(t *testing.T) {
	if !pipeline.Default.Real() {
		t.Fatal("expected real lowerer")
	}
	runM8Host(t, "r11_json_nil_marshaler")
}

func TestR11IfaceChanE2E(t *testing.T) {
	if !pipeline.Default.Real() {
		t.Fatal("expected real lowerer")
	}
	runM8Host(t, "r11_iface_chan")
}

func TestR11IfaceClosureE2E(t *testing.T) {
	if !pipeline.Default.Real() {
		t.Fatal("expected real lowerer")
	}
	runM8Host(t, "r11_iface_closure")
}

func TestR11IfaceSliceE2E(t *testing.T) {
	if !pipeline.Default.Real() {
		t.Fatal("expected real lowerer")
	}
	runM8Host(t, "r11_iface_slice")
}

func TestR11TypeForGenericE2E(t *testing.T) {
	if !pipeline.Default.Real() {
		t.Fatal("expected real lowerer")
	}
	runM8Host(t, "r11_typefor_generic")
}

func TestR11StructOfAnyE2E(t *testing.T) {
	if !pipeline.Default.Real() {
		t.Fatal("expected real lowerer")
	}
	runM8Host(t, "r11_structof_any")
}

// --- M9: encoding/json marshal/unmarshal (docs/design/06, 09) ---

func TestM9JsonStructE2E(t *testing.T) {
	if !pipeline.Default.Real() {
		t.Fatal("expected real lowerer")
	}
	runM8(t, "m9_json_struct", "{\"name\":\"alice\",\"age\":30}\nalice\n30\n", 0)
}

func TestM9JsonMapStringE2E(t *testing.T) {
	if !pipeline.Default.Real() {
		t.Fatal("expected real lowerer")
	}
	runM8(t, "m9_json_map_string", "1\n2\n2\n", 0)
}

func TestM9JsonMapIntE2E(t *testing.T) {
	if !pipeline.Default.Real() {
		t.Fatal("expected real lowerer")
	}
	// Exercises SliceOf/MapOf in encoding/json/v2/arshal_default.go.
	runM8(t, "m9_json_map_int", "one\ntwo\n2\n", 0)
}

// --- M10: range-over-func + maps.Keys/Clone ---

func TestM10RangeFuncE2E(t *testing.T) {
	if !pipeline.Default.Real() {
		t.Fatal("expected real lowerer")
	}
	runM2(t, "m10_rangefunc", "1\n2\n", 0)
}

func TestM10MapsKeysE2E(t *testing.T) {
	if !pipeline.Default.Real() {
		t.Fatal("expected real lowerer")
	}
	runM8(t, "m10_maps_keys", "2\n2\n3\n", 0)
}

// Stage-1 self-host blockers: nested range-over-func return, locate-style
// **node field pointers, map-range $cont continue, hash/maphash overlay.

func TestNestedRangeFuncReturnE2E(t *testing.T) {
	if !pipeline.Default.Real() {
		t.Fatal("expected real lowerer")
	}
	runM2(t, "nested_rangefunc_return", "ok\n", 0)
}

func TestFieldPtrLocateE2E(t *testing.T) {
	if !pipeline.Default.Real() {
		t.Fatal("expected real lowerer")
	}
	runM2(t, "field_ptr_locate", "ok\n", 0)
}

func TestContLabelSwitchE2E(t *testing.T) {
	if !pipeline.Default.Real() {
		t.Fatal("expected real lowerer")
	}
	runM2(t, "cont_label_switch", "ok\n", 0)
}

func TestMaphashBasicE2E(t *testing.T) {
	if !pipeline.Default.Real() {
		t.Fatal("expected real lowerer")
	}
	runM8(t, "maphash_basic", "ok\n", 0)
}

func TestGoParserTypesE2E(t *testing.T) {
	if !pipeline.Default.Real() {
		t.Fatal("expected real lowerer")
	}
	// Compiles and runs go/parser under Node (Stage-1 stdlib path).
	runM8(t, "go_parser_types", "ok\n", 0)
}

func TestGoTypesBasicE2E(t *testing.T) {
	if !pipeline.Default.Real() {
		t.Fatal("expected real lowerer")
	}
	runM8(t, "go_types_basic", "ok\n", 0)
}

// TestGoTypesCheckE2E: Config.Check must survive Checker.objDecl (map[Object]
// range + unexported order(); keys previously kept any itabs and illegal-cast).
func TestGoTypesCheckE2E(t *testing.T) {
	if !pipeline.Default.Real() {
		t.Fatal("expected real lowerer")
	}
	runM8(t, "go_types_check", "ok\n", 0)
}

// TestSha256SumE2E: crypto/sha256.Sum256 must not trap on fips140.getIndicator
// (wasmgc overlays indicator.go; upstream go:linkname is not wired).
func TestSha256SumE2E(t *testing.T) {
	if !pipeline.Default.Real() {
		t.Fatal("expected real lowerer")
	}
	runM8(t, "sha256_sum", "ok\n", 0)
}

// TestPkgStringBytesE2E: package-level string([]byte{…}) must validate under
// V8 (synthetic init zero-inits non-defaultable $go.string temps).
func TestPkgStringBytesE2E(t *testing.T) {
	if !pipeline.Default.Real() {
		t.Fatal("expected real lowerer")
	}
	// bool prints via printbool → true.
	runM2(t, "pkg_string_bytes", "2\ntrue\n", 0)
}

func TestSwitchFallthroughReturnE2E(t *testing.T) {
	if !pipeline.Default.Real() {
		t.Fatal("expected real lowerer")
	}
	runM2(t, "switch_fallthrough_return", "z\no\nother\n", 0)
}

func TestCopyNilSliceE2E(t *testing.T) {
	if !pipeline.Default.Real() {
		t.Fatal("expected real lowerer")
	}
	runM2(t, "copy_nil_slice", "0\n2\n", 0)
}

func TestRangeUTF8E2E(t *testing.T) {
	if !pipeline.Default.Real() {
		t.Fatal("expected real lowerer")
	}
	runM2(t, "range_utf8", "97\n9786\n65533\n3\n", 0)
}

// TestJSCallbackArgsE2E: FuncOf forwards this/args, InstanceOf, CopyBytes,
// ValueOf(Func) via Invoke, Promise.then, async setTimeout + JSPI Sleep,
// and http.Get from a host callback.
func TestJSCallbackArgsE2E(t *testing.T) {
	if !pipeline.Default.Real() {
		t.Fatal("expected real lowerer")
	}
	if !jspiAvailable(t) {
		t.Fatal("JSPI (WebAssembly.Suspending) required; need Node.js 25+")
	}
	url := startJSCallbackHTTPServer(t)
	runM8Args(t, "js_callback_args", "sum 7\ncopy ok\ninvoke func ok\nthen 9\nasync 42\nhttp from-callback\nok\n", 0, []string{url})
}

// TestJSValueOfFuncE2E: ValueOf accepts js.Func / *Func so Invoke, Call, and
// Set can pass a callback through any (GOROOT issue38093).
func TestJSValueOfFuncE2E(t *testing.T) {
	if !pipeline.Default.Real() {
		t.Fatal("expected real lowerer")
	}
	runM8(t, "js_valueof_func", "invoke 1\ntimeout 0\nset 3 13\nptr 4 14\nvalueof ok\n", 0)
}

// TestJSFuncOfMinE2E compiles a program that only imports syscall/js and
// registers a FuncOf callback (ValueOf type descriptors must be emitted).
func TestJSFuncOfMinE2E(t *testing.T) {
	if !pipeline.Default.Real() {
		t.Fatal("expected real lowerer")
	}
	runM8(t, "js_funcof_min", "min\n", 0)
}

// TestJSCallbackReturnE2E: FuncOf callbacks may return js.Value, Func,
// primitives, nil, []any, and map[string]any.
func TestJSCallbackReturnE2E(t *testing.T) {
	if !pipeline.Default.Real() {
		t.Fatal("expected real lowerer")
	}
	runM8(t, "js_callback_return", "val v\nfunc fn\nprim 7\nnil ok\nslice 3 a v\nmap 3 z\n", 0)
}

// TestJSDeadlockAfterReleaseE2E: after every Func is Released, a channel
// park with no timer is a deadlock (exit 2), even if FuncOf is reachable.
func TestJSDeadlockAfterReleaseE2E(t *testing.T) {
	if !pipeline.Default.Real() {
		t.Fatal("expected real lowerer")
	}
	runM7(t, "js_deadlock_release", "fatal error: all goroutines are asleep - deadlock!\n", "", 2)
}

// TestJSReleaseIDNotOnJSObjectE2E: Func.Release uses the Go id field, not a
// mutable JS property on the function object.
func TestJSReleaseIDNotOnJSObjectE2E(t *testing.T) {
	if !pipeline.Default.Real() {
		t.Fatal("expected real lowerer")
	}
	runM8(t, "js_release_id", "release ok\n", 0)
}

func startJSCallbackHTTPServer(t *testing.T) string {
	t.Helper()
	node := "node"
	for _, c := range jspiNodeCandidates() {
		if c == "node" {
			continue
		}
		if _, err := os.Stat(c); err == nil {
			if err := exec.Command(c, "-e",
				`try{new WebAssembly.Suspending(()=>{});process.exit(0)}catch(e){process.exit(1)}`).Run(); err == nil {
				node = c
				break
			}
		}
	}
	srvScript := `
const http = require("http");
const srv = http.createServer((req, res) => {
  res.writeHead(200, {"Content-Type": "text/plain"});
  res.end("from-callback");
});
srv.listen(0, "127.0.0.1", () => {
  const { port } = srv.address();
  process.stdout.write("http://127.0.0.1:" + port + "\n");
});
`
	cmd := exec.Command(node, "-e", srvScript)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		_, _ = cmd.Process.Wait()
	})
	buf := make([]byte, 128)
	n, err := stdout.Read(buf)
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(string(buf[:n]))
}

// TestNodeCLIExampleE2E builds and runs examples/node-cli end-to-end.
func TestNodeCLIExampleE2E(t *testing.T) {
	if !pipeline.Default.Real() {
		t.Fatal("expected real lowerer")
	}
	if !jspiAvailable(t) {
		t.Fatal("JSPI (WebAssembly.Suspending) required; need Node.js 25+")
	}
	exe := buildDriver(t)
	goroot := materializeGOROOT(t, exe)
	root := repoRoot(t)
	src := filepath.Join(root, "examples", "node-cli")
	dir := t.TempDir()
	for _, n := range []string{"main.go", "go.mod"} {
		data, err := os.ReadFile(filepath.Join(src, n))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, n), data, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	inPath := filepath.Join(dir, "in.json")
	if err := os.WriteFile(inPath, []byte(`[{"name":"alice","score":10},{"name":"bob","score":30},{"name":"!!bad","score":99},{"name":"carol","score":20}]`), 0o644); err != nil {
		t.Fatal(err)
	}
	outPath := filepath.Join(dir, "out.json")
	wasmPath := filepath.Join(dir, "node-cli.wasm")
	cmd := exec.Command(exe, "build", "-goroot", goroot, "-o", wasmPath, ".")
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build node-cli: %v\n%s", err, out)
	}
	wasm, err := os.ReadFile(wasmPath)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("examples/node-cli.wasm size = %d (names off)", len(wasm))

	cmd = exec.Command(exe, "run", "-goroot", goroot, ".", "--", "-in", inPath, "-out", outPath)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "PATH="+jspiNodePATH())
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		t.Fatalf("run node-cli: %v\nstdout=%q stderr=%q", err, stdout.String(), stderr.String())
	}
	got := stdout.String()
	if !strings.Contains(got, "records 4 filtered 3") {
		t.Fatalf("missing filter summary: %q", got)
	}
	if !strings.Contains(got, "names alice,bob,carol") {
		t.Fatalf("missing names: %q", got)
	}
	if !strings.Contains(got, `fetch bob {"echo":"bob"`) {
		t.Fatalf("missing bob fetch: %q", got)
	}
	if !strings.HasSuffix(got, "ok\n") {
		t.Fatalf("missing ok: %q", got)
	}
	outBytes, err := os.ReadFile(outPath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(outBytes), `"name":"bob"`) {
		t.Fatalf("out.json: %s", outBytes)
	}
}

// TestM9HTTPGetE2E: http.Get of a local Node http server returns the body
// via fetch (docs/design/09). Passes the server URL as os.Args[0].
func TestM9HTTPGetE2E(t *testing.T) {
	if !pipeline.Default.Real() {
		t.Fatal("expected real lowerer")
	}
	if !jspiAvailable(t) {
		t.Fatal("JSPI (WebAssembly.Suspending) required; need Node.js 25+")
	}

	node := "node"
	for _, c := range jspiNodeCandidates() {
		if c == "node" {
			continue
		}
		if _, err := os.Stat(c); err == nil {
			out, err := exec.Command(c, "-e",
				`try{new WebAssembly.Suspending(()=>{});process.exit(0)}catch(e){process.exit(1)}`).CombinedOutput()
			if err == nil {
				node = c
				break
			}
			_ = out
		}
	}

	srvScript := `
const http = require("http");
const srv = http.createServer((req, res) => {
  res.writeHead(200, {"Content-Type": "text/plain"});
  res.end("hello-fetch");
});
srv.listen(0, "127.0.0.1", () => {
  const { port } = srv.address();
  process.stdout.write("http://127.0.0.1:" + port + "\n");
});
`
	srvCmd := exec.Command(node, "-e", srvScript)
	stdoutPipe, err := srvCmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	srvCmd.Stderr = os.Stderr
	if err := srvCmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		_ = srvCmd.Process.Kill()
		_, _ = srvCmd.Process.Wait()
	}()

	urlBuf := make([]byte, 256)
	n, err := stdoutPipe.Read(urlBuf)
	if err != nil {
		t.Fatalf("read server url: %v", err)
	}
	url := strings.TrimSpace(string(urlBuf[:n]))
	if !strings.HasPrefix(url, "http://") {
		t.Fatalf("bad server url %q", url)
	}
	t.Logf("test server at %s", url)

	runM8Args(t, "m9_http_get", "hello-fetch\n", 0, []string{url})
}

const httpHeaderWant = `canon X-Foo-Bar
get text/plain text/plain
values a,b
del  clone a,b
handler POST /hook payload one,two
rec 201 one m1,m2 created
srv 202 Accepted 202 PUT Bearer z put-body
result 204 No Content 204 ok HTTP/1.1
`

const httpClientWant = `post 200 OK 200 HTTP/1.1 text/plain POST hello-post
put 200 PUT abc one, two PUT hello-put
form 200 POST A=1&B=two
chunk 4 hell true
stream o-stream 12
early 4 true
ctx canceled
timeout true
`

// TestHTTPHeaderE2E covers Header canonicalization and httptest recorder/server.
func TestHTTPHeaderE2E(t *testing.T) {
	if !pipeline.Default.Real() {
		t.Fatal("expected real lowerer")
	}
	runM8(t, "http_header", httpHeaderWant, 0)
}

// TestHTTPClientE2E posts bodies, forwards headers, streams, cancels, times out.
func TestHTTPClientE2E(t *testing.T) {
	if !pipeline.Default.Real() {
		t.Fatal("expected real lowerer")
	}
	if !jspiAvailable(t) {
		t.Fatal("JSPI (WebAssembly.Suspending) required; need Node.js 25+")
	}
	url := startHTTPClientServer(t)
	runM8Args(t, "http_client", httpClientWant, 0, []string{url})
}

// TestHTTPBodyCancelE2E: canceling the request context while reading resp.Body
// must surface context.Canceled (not a raw JS AbortError string).
func TestHTTPBodyCancelE2E(t *testing.T) {
	if !pipeline.Default.Real() {
		t.Fatal("expected real lowerer")
	}
	if !jspiAvailable(t) {
		t.Fatal("JSPI (WebAssembly.Suspending) required; need Node.js 25+")
	}
	url := startSlowStreamServer(t)
	runM8Args(t, "http_body_cancel", "canceled\n", 0, []string{url})
}

// TestJSPITimeoutGoroutineE2E: goroutine blocked on HTTP body/JSPI with
// context.WithTimeout must produce valid Wasm (no uninitialized non-defaultable
// local) and complete with a context error rather than trap.
func TestJSPITimeoutGoroutineE2E(t *testing.T) {
	if !pipeline.Default.Real() {
		t.Fatal("expected real lowerer")
	}
	if !jspiAvailable(t) {
		t.Fatal("JSPI (WebAssembly.Suspending) required; need Node.js 25+")
	}
	url := startSlowStreamServer(t)
	runM8Args(t, "jspi_timeout_goroutine", "canceled\n", 0, []string{url})
}

func startSlowStreamServer(t *testing.T) string {
	t.Helper()
	node := "node"
	for _, c := range jspiNodeCandidates() {
		if c == "node" {
			continue
		}
		if _, err := os.Stat(c); err == nil {
			if err := exec.Command(c, "-e",
				`try{new WebAssembly.Suspending(()=>{});process.exit(0)}catch(e){process.exit(1)}`).Run(); err == nil {
				node = c
				break
			}
		}
	}
	srvScript := `
const http = require("http");
const srv = http.createServer((req, res) => {
  if (req.url === "/stream-slow") {
    res.writeHead(200, {"Content-Type":"text/plain"});
    res.write("aaaa");
    setTimeout(() => {
      res.write("bbbb");
      setTimeout(() => res.end("cccc"), 200);
    }, 200);
    return;
  }
  res.end("ok");
});
srv.listen(0, "127.0.0.1", () => {
  const { port } = srv.address();
  process.stdout.write("http://127.0.0.1:" + port + "\n");
});
`
	srvCmd := exec.Command(node, "-e", srvScript)
	stdoutPipe, err := srvCmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	srvCmd.Stderr = os.Stderr
	if err := srvCmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = srvCmd.Process.Kill()
		_, _ = srvCmd.Process.Wait()
	})
	urlBuf := make([]byte, 256)
	n, err := stdoutPipe.Read(urlBuf)
	if err != nil {
		t.Fatalf("read server url: %v", err)
	}
	url := strings.TrimSpace(string(urlBuf[:n]))
	if !strings.HasPrefix(url, "http://") {
		t.Fatalf("bad server url %q", url)
	}
	return url
}

func startHTTPClientServer(t *testing.T) string {
	t.Helper()
	node := "node"
	for _, c := range jspiNodeCandidates() {
		if c == "node" {
			continue
		}
		if _, err := os.Stat(c); err == nil {
			if err := exec.Command(c, "-e",
				`try{new WebAssembly.Suspending(()=>{});process.exit(0)}catch(e){process.exit(1)}`).Run(); err == nil {
				node = c
				break
			}
		}
	}
	srvScript := `
const http = require("http");
const srv = http.createServer((req, res) => {
  const u = req.url;
  if (u === "/hang") { return; }
  if (u === "/stream") {
    res.writeHead(200, {"Content-Type":"text/plain","Content-Length":"12"});
    res.write("hello-");
    setTimeout(() => res.end("stream"), 20);
    return;
  }
  const chunks = [];
  req.on("data", c => chunks.push(c));
  req.on("end", () => {
    const body = Buffer.concat(chunks).toString();
    res.writeHead(200, {
      "Content-Type": "text/plain",
      "X-Echo": req.headers["content-type"] || "",
      "X-Method": req.method,
      "X-Token": req.headers["x-token"] || "",
      "X-Multi": req.headers["x-multi"] || "",
    });
    res.end(req.method + " " + body);
  });
});
srv.listen(0, "127.0.0.1", () => {
  const { port } = srv.address();
  process.stdout.write("http://127.0.0.1:" + port + "\n");
});
`
	srvCmd := exec.Command(node, "-e", srvScript)
	stdoutPipe, err := srvCmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	srvCmd.Stderr = os.Stderr
	if err := srvCmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = srvCmd.Process.Kill()
		_, _ = srvCmd.Process.Wait()
	})
	urlBuf := make([]byte, 256)
	n, err := stdoutPipe.Read(urlBuf)
	if err != nil {
		t.Fatalf("read server url: %v", err)
	}
	url := strings.TrimSpace(string(urlBuf[:n]))
	if !strings.HasPrefix(url, "http://") {
		t.Fatalf("bad server url %q", url)
	}
	return url
}

func TestM7SizeBudgets(t *testing.T) {
	if !pipeline.Default.Real() {
		t.Fatal("expected real lowerer")
	}
	exe := buildDriver(t)
	for _, tc := range []struct {
		name string
		want int
	}{
		{"empty_main", 369}, // compact Type/Element encoding (unary Singleton rec)
		{"println", 1542},   // pooled passive data (one segment); under old 2KiB budget
	} {
		dir := t.TempDir()
		srcDir := filepath.Join("testdata", tc.name)
		for _, n := range []string{"main.go", "go.mod"} {
			data, err := os.ReadFile(filepath.Join(srcDir, n))
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dir, n), data, 0o644); err != nil {
				t.Fatal(err)
			}
		}
		wasmPath := filepath.Join(dir, tc.name+".wasm")
		cmd := exec.Command(exe, "build", "-skip-stdlib", "-o", wasmPath, ".")
		cmd.Dir = dir
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("%s build: %v\n%s", tc.name, err, out)
		}
		wasm, err := os.ReadFile(wasmPath)
		if err != nil {
			t.Fatal(err)
		}
		t.Logf("%s.wasm size = %d (want %d)", tc.name, len(wasm), tc.want)
		if len(wasm) != tc.want {
			t.Fatalf("%s.wasm size %d, want %d", tc.name, len(wasm), tc.want)
		}
	}
}

func runM5Exit(t *testing.T, name string, wantExit int, wantStdout, wantStderr string, maxSize int) {
	t.Helper()
	dir := t.TempDir()
	srcDir := filepath.Join("testdata", name)
	for _, n := range []string{"main.go", "go.mod"} {
		data, err := os.ReadFile(filepath.Join(srcDir, n))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, n), data, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	exe := buildDriver(t)
	if maxSize > 0 {
		wasmPath := filepath.Join(dir, name+".wasm")
		cmd := exec.Command(exe, "build", "-skip-stdlib", "-o", wasmPath, ".")
		cmd.Dir = dir
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("build: %v\n%s", err, out)
		}
		wasm, err := os.ReadFile(wasmPath)
		if err != nil {
			t.Fatal(err)
		}
		if len(wasm) > maxSize {
			t.Fatalf("wasm size %d > %d", len(wasm), maxSize)
		}
		t.Logf("%s.wasm size = %d", name, len(wasm))
	}
	cmd := exec.Command(exe, "run", "-skip-stdlib", ".")
	cmd.Dir = dir
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	ec := 0
	if err != nil {
		if ee, ok := err.(*exec.ExitError); ok {
			ec = ee.ExitCode()
		} else {
			t.Fatalf("run: %v\nstdout=%q stderr=%q", err, stdout.String(), stderr.String())
		}
	}
	if ec != wantExit {
		t.Fatalf("exit %d, want %d\nstdout=%q stderr=%q", ec, wantExit, stdout.String(), stderr.String())
	}
	if stdout.String() != wantStdout {
		t.Fatalf("stdout %q, want %q", stdout.String(), wantStdout)
	}
	if stderr.String() != wantStderr {
		t.Fatalf("stderr %q, want %q", stderr.String(), wantStderr)
	}
}

// TestGoexitChildE2E: Goexit in a child runs defers, recover sees nil, main continues.
func TestGoexitChildE2E(t *testing.T) {
	if !pipeline.Default.Real() {
		t.Fatal("expected real lowerer")
	}
	runHostMatch(t, "goexit_child", "")
}

// TestGoexitMainE2E: main Goexit runs defers, then the Go deadlock report and exit 2.
func TestGoexitMainE2E(t *testing.T) {
	if !pipeline.Default.Real() {
		t.Fatal("expected real lowerer")
	}
	runHostMatch(t, "goexit_main", "")
}

// TestTimeZonesE2E compares Local and IANA LoadLocation against host Go
// under several TZ values, including DST and a historical transition.
func TestTimeZonesE2E(t *testing.T) {
	if !pipeline.Default.Real() {
		t.Fatal("expected real lowerer")
	}
	for _, tz := range []string{"Europe/Paris", "Asia/Taipei", "America/New_York", "Australia/Sydney"} {
		tz := tz
		t.Run(tz, func(t *testing.T) {
			runHostMatch(t, "time_zones", tz)
		})
	}
}

// TestHostIntlZonesE2E forces the Intl fallback (WASMGC_HOST_TZ) and compares
// offsets and IsDST to host Go across 1970–2110, including Istanbul 2016.
func TestHostIntlZonesE2E(t *testing.T) {
	if !pipeline.Default.Real() {
		t.Fatal("expected real lowerer")
	}
	runHostTZMode(t, "check", "", true)
}

// TestInvalidTZFallbackE2E: an unrecognized TZ falls back to UTC without panic.
func TestInvalidTZFallbackE2E(t *testing.T) {
	if !pipeline.Default.Real() {
		t.Fatal("expected real lowerer")
	}
	got := runWasmTZProgram(t, "time_host_tz", []string{"invalid_tz"}, "Invalid/Zone", false)
	if !strings.Contains(got, "LocalName UTC") {
		t.Fatalf("want LocalName UTC, got %q", got)
	}
	if !strings.Contains(got, "Local UTC 0 dst=false") {
		t.Fatalf("want UTC local instant, got %q", got)
	}
}

// TestHostZoneLatencyE2E: a cold Intl year lookup must finish well under 50ms.
func TestHostZoneLatencyE2E(t *testing.T) {
	if !pipeline.Default.Real() {
		t.Fatal("expected real lowerer")
	}
	got := runWasmTZProgram(t, "time_host_tz", []string{"latency"}, "", true)
	if !strings.Contains(got, "OK\n") || strings.Contains(got, "SLOW") {
		t.Fatalf("latency check failed: %q", got)
	}
	t.Log(strings.TrimSpace(got))
}

// runHostMatch builds a stdlib program and requires combined output and exit
// status to match the host Go binary under the same TZ (empty TZ leaves the host zone).
func runHostMatch(t *testing.T, name, tz string) {
	t.Helper()
	if !jspiAvailable(t) {
		t.Fatal("JSPI (WebAssembly.Suspending) required; need Node.js 25+")
	}
	dir := t.TempDir()
	srcDir := filepath.Join("testdata", name)
	for _, n := range []string{"main.go", "go.mod"} {
		data, err := os.ReadFile(filepath.Join(srcDir, n))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, n), data, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	env := os.Environ()
	if tz != "" {
		env = append(env, "TZ="+tz)
	}

	// Build and run the host binary. `go run` rewrites a non-zero status to 1
	// and appends "exit status N", which is not the program's own report.
	hostBin := filepath.Join(dir, "host.bin")
	buildHost := exec.Command("go", "build", "-o", hostBin, ".")
	buildHost.Dir = dir
	if out, err := buildHost.CombinedOutput(); err != nil {
		t.Fatalf("host go build: %v\n%s", err, out)
	}
	host := exec.Command(hostBin)
	host.Dir = dir
	host.Env = env
	var hostOut, hostErr bytes.Buffer
	host.Stdout = &hostOut
	host.Stderr = &hostErr
	hostEC := 0
	if err := host.Run(); err != nil {
		if ee, ok := err.(*exec.ExitError); ok {
			hostEC = ee.ExitCode()
		} else {
			t.Fatalf("host run: %v", err)
		}
	}

	exe := buildDriver(t)
	goroot := materializeGOROOT(t, exe)
	cmd := exec.Command(exe, "run", "-goroot", goroot, ".")
	cmd.Dir = dir
	cmd.Env = append(append([]string{}, env...), "PATH="+jspiNodePATH())
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	ec := 0
	if err := cmd.Run(); err != nil {
		if ee, ok := err.(*exec.ExitError); ok {
			ec = ee.ExitCode()
		} else {
			t.Fatalf("wasm run: %v\nstdout=%q stderr=%q", err, stdout.String(), stderr.String())
		}
	}
	// Fatal runtime reports currently go to stdout in this runtime; host Go
	// writes them to stderr. Compare the combined text and the exit status.
	wasmAll := stdout.String() + stderr.String()
	hostAll := hostOut.String() + hostErr.String()
	if wasmAll != hostAll || ec != hostEC {
		t.Fatalf("mismatch vs host go\nwasm exit %d output=%q\nhost exit %d output=%q",
			ec, wasmAll, hostEC, hostAll)
	}
}

func runHostTZMode(t *testing.T, mode, tz string, forceHost bool) {
	t.Helper()
	if !jspiAvailable(t) {
		t.Fatal("JSPI (WebAssembly.Suspending) required; need Node.js 25+")
	}
	dir := t.TempDir()
	srcDir := filepath.Join("testdata", "time_host_tz")
	for _, n := range []string{"main.go", "go.mod"} {
		data, err := os.ReadFile(filepath.Join(srcDir, n))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, n), data, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	hostEnv := os.Environ()
	if tz != "" {
		hostEnv = append(hostEnv, "TZ="+tz)
	}
	hostBin := filepath.Join(dir, "host.bin")
	buildHost := exec.Command("go", "build", "-o", hostBin, ".")
	buildHost.Dir = dir
	if out, err := buildHost.CombinedOutput(); err != nil {
		t.Fatalf("host go build: %v\n%s", err, out)
	}
	hostArgs := []string{}
	if mode != "" && mode != "check" {
		hostArgs = append(hostArgs, mode)
	} else if mode == "check" {
		hostArgs = append(hostArgs, "check")
	}
	host := exec.Command(hostBin, hostArgs...)
	host.Dir = dir
	host.Env = hostEnv
	hostOut, err := host.CombinedOutput()
	if err != nil {
		t.Fatalf("host run: %v\n%s", err, hostOut)
	}

	wasmOut := runWasmTZProgram(t, "time_host_tz", hostArgs, tz, forceHost)
	if err := compareHostTZSpan(string(hostOut), wasmOut); err != nil {
		t.Fatalf("Intl host-tz mismatch: %v\nwasm:\n%s\nhost:\n%s", err, wasmOut, hostOut)
	}
}

func TestCompareHostTZSpanDublin(t *testing.T) {
	host := "Europe/Dublin 2016-01-15T12:00:00Z 0 dst=true\nEurope/Paris 2016-07-15T12:00:00Z 7200 dst=true\n"
	got := "Europe/Dublin 2016-01-15T12:00:00Z 0 dst=false\nEurope/Paris 2016-07-15T12:00:00Z 7200 dst=true\n"
	if err := compareHostTZSpan(host, got); err != nil {
		t.Fatalf("Dublin IsDST may differ: %v", err)
	}
	bad := "Europe/Dublin 2016-01-15T12:00:00Z 3600 dst=false\nEurope/Paris 2016-07-15T12:00:00Z 7200 dst=true\n"
	if err := compareHostTZSpan(host, bad); err == nil {
		t.Fatal("want offset mismatch for Dublin")
	}
}

// compareHostTZSpan compares time_host_tz "check" output. Offsets must match
// for every zone. IsDST must match except Europe/Dublin, where Intl cannot
// expose IANA's negative-DST bit (see docs/stdlib-gaps.md).
func compareHostTZSpan(host, got string) error {
	hostLines := strings.Split(strings.TrimSpace(host), "\n")
	gotLines := strings.Split(strings.TrimSpace(got), "\n")
	if len(hostLines) != len(gotLines) {
		return fmt.Errorf("line count host %d got %d", len(hostLines), len(gotLines))
	}
	for i := range hostLines {
		hf := strings.Fields(hostLines[i])
		gf := strings.Fields(gotLines[i])
		// zone instant offset dst=...
		if len(hf) < 4 || len(gf) < 4 {
			return fmt.Errorf("line %d: host %q got %q", i, hostLines[i], gotLines[i])
		}
		if hf[0] != gf[0] || hf[1] != gf[1] || hf[2] != gf[2] {
			return fmt.Errorf("line %d: host %q got %q", i, hostLines[i], gotLines[i])
		}
		if hf[0] == "Europe/Dublin" {
			continue
		}
		if hf[3] != gf[3] {
			return fmt.Errorf("line %d IsDST: host %q got %q", i, hostLines[i], gotLines[i])
		}
	}
	return nil
}

func runWasmTZProgram(t *testing.T, name string, args []string, tz string, forceHost bool) string {
	t.Helper()
	if !jspiAvailable(t) {
		t.Fatal("JSPI (WebAssembly.Suspending) required; need Node.js 25+")
	}
	dir := t.TempDir()
	srcDir := filepath.Join("testdata", name)
	for _, n := range []string{"main.go", "go.mod"} {
		data, err := os.ReadFile(filepath.Join(srcDir, n))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, n), data, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	exe := buildDriver(t)
	goroot := materializeGOROOT(t, exe)
	cmdArgs := []string{"run", "-goroot", goroot, "."}
	if len(args) > 0 {
		cmdArgs = append(cmdArgs, "--")
		cmdArgs = append(cmdArgs, args...)
	}
	cmd := exec.Command(exe, cmdArgs...)
	cmd.Dir = dir
	env := append([]string{}, os.Environ()...)
	env = append(env, "PATH="+jspiNodePATH())
	if tz != "" {
		env = append(env, "TZ="+tz)
	}
	if forceHost {
		env = append(env, "WASMGC_HOST_TZ=1")
	}
	cmd.Env = env
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		t.Fatalf("wasm run: %v\nstdout=%q stderr=%q", err, stdout.String(), stderr.String())
	}
	return stdout.String() + stderr.String()
}
