package pipeline_test

import (
	"bytes"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/achille-roussel/wasmgc-go/internal/pclntab"
	"github.com/achille-roussel/wasmgc-go/internal/pipeline"
	"github.com/achille-roussel/wasmgc-go/internal/wasm"
)

func TestPCLNTabReplacesShadowStack(t *testing.T) {
	_, file, _, _ := runtime.Caller(0)
	root := filepath.Join(filepath.Dir(file), "..", "..")
	dir := filepath.Join(root, "cmd", "wasmgc-go", "testdata", "framepos_lines")
	opts := pipeline.Options{Dir: dir, Package: "."}

	text, _, err := pipeline.DumpIR(opts)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"runtime.pushFrame", "runtime.popFrame", "runtime.setFramePos", "runtime.setFrameLine"} {
		if strings.Contains(text, name) {
			t.Fatalf("IR must not emit %s", name)
		}
	}

	r1, err := pipeline.Compile(opts)
	if err != nil {
		t.Fatal(err)
	}
	r2, err := pipeline.Compile(opts)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(r1.Wasm, r2.Wasm) {
		t.Fatalf("nondeterministic Wasm: first %d B, second %d B", len(r1.Wasm), len(r2.Wasm))
	}
	payload, err := wasm.CustomSectionPayload(r1.Wasm, pclntab.SectionName)
	if err != nil || payload == nil {
		t.Fatalf("missing pclntab: %v", err)
	}
	tab, err := pclntab.Decode(payload)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pclntab.ExpandCalls(tab, r1.Wasm); err != nil {
		t.Fatal(err)
	}
}
