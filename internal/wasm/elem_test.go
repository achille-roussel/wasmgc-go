package wasm_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/achille-roussel/wasmgc-go/internal/wasm"
)

func TestDeclarativeElementFlags3(t *testing.T) {
	m := wasm.NewModule()
	ft := m.AddFuncType(nil, nil)
	enc := wasm.NewEncoder()
	enc.RefFunc(0)
	enc.Drop()
	m.DefineFunc(ft, wasm.CodeFrom(nil, enc))
	m.ExportFunc("run", 0)
	m.AddDeclarativeFuncs(0)

	b, err := m.Encode()
	if err != nil {
		t.Fatal(err)
	}
	// Locate element section and check flags=3.
	i := 8
	found := false
	for i < len(b) {
		id := b[i]
		i++
		size, n, err := wasm.ReadU32(b[i:])
		if err != nil {
			t.Fatal(err)
		}
		i += n
		body := b[i : i+int(size)]
		i += int(size)
		if id != wasm.SectionElement {
			continue
		}
		found = true
		j := 0
		nseg, nn, err := wasm.ReadU32(body[j:])
		if err != nil {
			t.Fatal(err)
		}
		j += nn
		if nseg != 1 {
			t.Fatalf("nseg=%d", nseg)
		}
		if body[j] != 0x03 {
			t.Fatalf("element flags=%d, want 3 (compact funcidx form)", body[j])
		}
		j++
		if body[j] != 0x00 {
			t.Fatalf("elemkind=%d, want 0", body[j])
		}
		break
	}
	if !found {
		t.Fatal("missing element section")
	}
	path := filepath.Join(t.TempDir(), "elem.wasm")
	if err := os.WriteFile(path, b, 0o644); err != nil {
		t.Fatal(err)
	}
	validateWithWasmTools(t, path)
}
