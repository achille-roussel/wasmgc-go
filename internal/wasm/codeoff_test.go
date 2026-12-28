package wasm_test

import (
	"testing"

	"github.com/achille-roussel/wasmgc-go/internal/wasm"
)

func TestCodeFuncRangesEmptyRun(t *testing.T) {
	m := wasm.EmptyRunModule()
	bin, err := m.Encode()
	if err != nil {
		t.Fatal(err)
	}
	ranges, nImport, err := wasm.CodeFuncRanges(bin)
	if err != nil {
		t.Fatal(err)
	}
	if nImport != 0 {
		t.Fatalf("imported funcs = %d, want 0", nImport)
	}
	if len(ranges) != 1 {
		t.Fatalf("ranges = %d, want 1", len(ranges))
	}
	r := ranges[0]
	if r.InstrStart == 0 || r.InstrEnd <= r.InstrStart {
		t.Fatalf("bad range %+v", r)
	}
	if int(r.InstrEnd) > len(bin) {
		t.Fatalf("InstrEnd %d past module %d", r.InstrEnd, len(bin))
	}
	// Empty body is just the Encode-appended end opcode.
	if r.InstrEnd-r.InstrStart != 1 {
		t.Fatalf("empty func instr len %d, want 1 (end)", r.InstrEnd-r.InstrStart)
	}
	if bin[r.InstrStart] != 0x0b {
		t.Fatalf("first instr %#x, want end", bin[r.InstrStart])
	}
}

func TestCodeFuncRangesImportAndLocals(t *testing.T) {
	m := wasm.NewModule()
	writeTy := m.AddFuncType([]wasm.ValType{wasm.I32(), wasm.I32(), wasm.I32()}, []wasm.ValType{wasm.I32()})
	m.ImportFunc("go", "runtime.write", writeTy)
	ft := m.AddFuncType(nil, nil)
	enc := wasm.NewEncoder()
	enc.I32Const(1)
	enc.Drop()
	m.DefineFunc(ft, wasm.CodeFrom([]wasm.Local{{Count: 1, Type: wasm.I32()}}, enc))
	bin, err := m.Encode()
	if err != nil {
		t.Fatal(err)
	}
	ranges, nImport, err := wasm.CodeFuncRanges(bin)
	if err != nil {
		t.Fatal(err)
	}
	if nImport != 1 {
		t.Fatalf("imported funcs = %d, want 1", nImport)
	}
	if len(ranges) != 1 {
		t.Fatalf("ranges = %d, want 1", len(ranges))
	}
	r := ranges[0]
	// i32.const 1; drop; end
	if r.InstrEnd-r.InstrStart != 4 {
		t.Fatalf("instr len %d, want 4; range %+v bytes %x", r.InstrEnd-r.InstrStart, r, bin[r.InstrStart:r.InstrEnd])
	}
	if bin[r.InstrStart] != 0x41 { // i32.const
		t.Fatalf("first instr %#x, want i32.const", bin[r.InstrStart])
	}
}
