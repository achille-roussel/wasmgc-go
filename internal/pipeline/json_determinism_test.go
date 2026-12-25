package pipeline_test

import (
	"crypto/sha256"
	"fmt"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/achille-roussel/wasmgc-go/internal/pipeline"
)

// TestJsonRoundtripDeterminism verifies byte-for-byte identical names-off
// builds across three compiles (Round 9/11 determinism invariant).
func TestJsonRoundtripDeterminism(t *testing.T) {
	_, file, _, _ := runtime.Caller(0)
	root := filepath.Join(filepath.Dir(file), "..", "..")
	dir := filepath.Join(root, "cmd/wasmgc-go/testdata/json_roundtrip")
	var hashes [3]string
	for i := 0; i < 3; i++ {
		r, err := pipeline.Compile(pipeline.Options{Dir: dir, Package: ".", Names: false})
		if err != nil {
			t.Fatal(err)
		}
		sum := sha256.Sum256(r.Wasm)
		hashes[i] = fmt.Sprintf("%x", sum)
		t.Logf("build %d size=%d sha=%s", i+1, len(r.Wasm), hashes[i])
	}
	if hashes[0] != hashes[1] || hashes[1] != hashes[2] {
		t.Fatalf("non-deterministic json_roundtrip builds: %v", hashes)
	}
}
