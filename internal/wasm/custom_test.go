package wasm_test

import (
	"bytes"
	"testing"

	"github.com/achille-roussel/wasmgc-go/internal/wasm"
)

func TestCustomSections(t *testing.T) {
	m := wasm.EmptyRunModule()
	m.Names = &wasm.NameSection{ModuleName: "mod", Functions: []wasm.FuncName{{Index: 0, Name: "run"}}}
	bin, err := m.Encode()
	if err != nil {
		t.Fatal(err)
	}
	if p, err := wasm.CustomSectionPayload(bin, "x"); err != nil || p != nil {
		t.Fatalf("absent section = %x, %v", p, err)
	}
	with := wasm.AppendCustomSection(bin, "x", []byte{1, 2, 3})
	if p, err := wasm.CustomSectionPayload(with, "x"); err != nil || !bytes.Equal(p, []byte{1, 2, 3}) {
		t.Fatalf("payload = %x, %v", p, err)
	}
	stripped, err := wasm.StripCustomSection(with, "x")
	if err != nil || !bytes.Equal(stripped, bin) {
		t.Fatalf("strip did not restore module: %v", err)
	}

	renamed, err := wasm.WithFuncNames(bin, []wasm.FuncName{{Index: 0, Name: "other"}})
	if err != nil {
		t.Fatal(err)
	}
	names, err := wasm.FuncNames(renamed)
	if err != nil || names[0] != "other" {
		t.Fatalf("names = %v, %v", names, err)
	}
	m.Names.Functions[0].Name = "other"
	want, err := m.Encode()
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(renamed, want) {
		t.Fatalf("WithFuncNames lost name subsections:\n got %x\nwant %x", renamed, want)
	}
}
