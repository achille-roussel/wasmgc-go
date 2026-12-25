package pipeline_test

import (
	"bytes"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/achille-roussel/wasmgc-go/internal/pipeline"
)

// TestCompileDeterminism compiles a non-trivial program twice in-process and
// asserts byte-for-byte identical names-off Wasm (Round 9).
func TestCompileDeterminism(t *testing.T) {
	_, file, _, _ := runtime.Caller(0)
	root := filepath.Join(filepath.Dir(file), "..", "..")
	dir := filepath.Join(root, "cmd", "wasmgc-go", "testdata", "json_roundtrip")

	opts := pipeline.Options{Dir: dir, Package: ".", Names: false}
	r1, err := pipeline.Compile(opts)
	if err != nil {
		t.Fatal(err)
	}
	r2, err := pipeline.Compile(opts)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(r1.Wasm, r2.Wasm) {
		t.Fatalf("nondeterministic Wasm: first %d B, second %d B (sha differs)", len(r1.Wasm), len(r2.Wasm))
	}
	if len(r1.Wasm) < 100_000 {
		t.Fatalf("json_roundtrip Wasm unexpectedly small: %d B", len(r1.Wasm))
	}
}
