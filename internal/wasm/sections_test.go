package wasm_test

import (
	"testing"

	"github.com/achille-roussel/wasmgc-go/internal/wasm"
)

func TestSectionSizesEmptyRun(t *testing.T) {
	m := wasm.EmptyRunModule()
	bin, err := m.Encode()
	if err != nil {
		t.Fatal(err)
	}
	secs, err := wasm.SectionSizes(bin)
	if err != nil {
		t.Fatal(err)
	}
	if len(secs) == 0 {
		t.Fatal("no sections")
	}
	var total int
	for _, s := range secs {
		total += s.Size
		if s.Name == "" {
			t.Fatal("empty section name")
		}
	}
	if total <= 0 || total > len(bin) {
		t.Fatalf("payload total %d vs bin %d", total, len(bin))
	}
}
