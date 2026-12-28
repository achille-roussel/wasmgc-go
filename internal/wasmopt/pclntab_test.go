package wasmopt_test

import (
	"bytes"
	"os"
	"testing"

	"github.com/achille-roussel/wasmgc-go/internal/pclntab"
	"github.com/achille-roussel/wasmgc-go/internal/wasm"
	"github.com/achille-roussel/wasmgc-go/internal/wasmopt"
)

func TestOptimizeRemapsPCLNTab(t *testing.T) {
	bin, err := wasmopt.ResolveBin(wasmopt.Options{})
	if err != nil {
		if os.Getenv("WASMGC_REQUIRE_WASM_OPT") == "1" {
			t.Fatal(err)
		}
		t.Skip("wasm-opt not installed")
	}
	m := wasm.NewModule()
	ft := m.AddFuncType(nil, nil)
	imp := m.ImportFunc("go", "host", ft)
	// An unused function ahead of the others shifts offsets once removed.
	dead := wasm.NewEncoder()
	dead.I32Const(1).Drop()
	m.DefineFunc(ft, wasm.CodeFrom(nil, dead))
	leaf := wasm.NewEncoder()
	leaf.Nop().Call(imp)
	leafIdx := m.DefineFunc(ft, wasm.CodeFrom(nil, leaf))
	root := wasm.NewEncoder()
	root.Nop().Call(leafIdx)
	rootIdx := m.DefineFunc(ft, wasm.CodeFrom(nil, root))
	m.ExportFunc("run", rootIdx)
	m.Names = &wasm.NameSection{Functions: []wasm.FuncName{{Index: leafIdx, Name: "leaf"}, {Index: rootIdx, Name: "root"}}}
	raw, err := m.Encode()
	if err != nil {
		t.Fatal(err)
	}
	ranges, nImport, err := wasm.CodeFuncRanges(raw)
	if err != nil {
		t.Fatal(err)
	}
	tab := &pclntab.Table{}
	for i, idx := range []uint32{leafIdx, rootIdx} {
		r := ranges[idx-nImport]
		name := []string{"main.leaf", "main.root"}[i]
		tab.Funcs = append(tab.Funcs, pclntab.Func{Name: name, Entry: r.InstrStart - 1, File: "a.go", Line: 10 * (i + 1), Flags: pclntab.FuncKeep})
		tab.Ranges = append(tab.Ranges, pclntab.Range{Start: r.InstrStart - 1, End: r.InstrEnd})
		tab.PCs = append(tab.PCs,
			pclntab.PCEntry{Offset: r.InstrStart - 1, Func: i, File: "a.go", Line: 10 * (i + 1)},
			pclntab.PCEntry{Offset: r.InstrStart + 1, Func: i, File: "a.go", Line: 10*(i+1) + 1})
	}
	in := wasm.AppendCustomSection(raw, pclntab.SectionName, pclntab.Encode(tab))

	for _, keep := range []bool{false, true} {
		out, err := wasmopt.Optimize(in, wasmopt.Options{Level: wasmopt.Z, BinPath: bin, KeepDebug: keep})
		if err != nil {
			t.Fatal(err)
		}
		if bytes.Contains(out, []byte("wasmgc_keep$")) {
			t.Fatal("no-inline name prefix leaked into output")
		}
		names, err := wasm.FuncNames(out)
		if err != nil {
			t.Fatal(err)
		}
		if keep {
			found := false
			for _, n := range names {
				found = found || n == "leaf"
			}
			if !found {
				t.Fatalf("debug names lost: %v", names)
			}
		} else if len(names) != 0 {
			t.Fatalf("unexpected names: %v", names)
		}
		payload, err := wasm.CustomSectionPayload(out, pclntab.SectionName)
		if err != nil || payload == nil {
			t.Fatalf("missing pclntab: %v", err)
		}
		got, err := pclntab.Decode(payload)
		if err != nil {
			t.Fatal(err)
		}
		code, _, err := wasm.CodeFuncRanges(out)
		if err != nil {
			t.Fatal(err)
		}
		if len(code) != 2 {
			t.Fatalf("kept functions were inlined or removed: %d bodies", len(code))
		}
		calls := 0
		for _, r := range code {
			for off := r.InstrStart; off < r.InstrEnd; off++ {
				if out[off] != 0x10 {
					continue
				}
				pc, ok := got.Lookup(off)
				if !ok || pc.Line != got.Funcs[pc.Func].Line+1 {
					t.Fatalf("call at %d maps to %+v", off, pc)
				}
				calls++
				break
			}
		}
		if calls != 2 {
			t.Fatalf("found %d calls", calls)
		}
	}
}
