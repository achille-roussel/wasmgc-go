package pclntab_test

import (
	"bytes"
	"encoding/json"
	"reflect"
	"testing"

	"github.com/achille-roussel/wasmgc-go/internal/pclntab"
	"github.com/achille-roussel/wasmgc-go/internal/wasm"
)

func sample() *pclntab.Table {
	t := &pclntab.Table{
		Funcs: []pclntab.Func{
			{Name: "main.main", Entry: 100, File: "/src/main.go", Line: 10, Flags: pclntab.FuncKeep},
			{Name: "main.helper", Entry: 50, File: "/src/main.go", Line: 3},
		},
		Refs:   []int{1, 0},
		Ranges: []pclntab.Range{{Start: 50, End: 80}, {Start: 100, End: 140}},
		PCs: []pclntab.PCEntry{
			{Offset: 50, Func: 1, File: "/src/main.go", Line: 3},
			{Offset: 60, Func: 1, File: "/src/main.go", Line: 4, Flags: pclntab.PCPanic},
			{Offset: 100, Func: 0, File: "/src/main.go", Line: 10},
			{Offset: 110, Func: 0, File: "", Line: 700},
			{Offset: 120, Func: 0, File: "/src/main.go", Line: 2, Flags: pclntab.PCPanicDefer},
		},
	}
	t.AddSynthetic(pclntab.Func{Name: "runtime.goexit", File: "runtime/asm_wasm.s", Line: 1, Flags: pclntab.FuncGoexit})
	t.AddSynthetic(pclntab.Func{Name: "runtime.main", File: "runtime/proc.go", Line: 1, Flags: pclntab.FuncMain})
	return t
}

func TestRoundTrip(t *testing.T) {
	in := sample()
	b := pclntab.Encode(in)
	if !bytes.Equal(b, pclntab.Encode(sample())) {
		t.Fatal("encoding is not deterministic")
	}
	out, err := pclntab.Decode(b)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(in, out) {
		t.Fatalf("round trip mismatch:\n got %+v\nwant %+v", out, in)
	}
	if out.Funcs[2].Entry != pclntab.SyntheticBase || out.Funcs[3].Entry != pclntab.SyntheticBase+2 {
		t.Fatalf("synthetic entries: %x %x", out.Funcs[2].Entry, out.Funcs[3].Entry)
	}
}

func TestDecodeRejectsGarbage(t *testing.T) {
	b := pclntab.Encode(sample())
	for _, bad := range [][]byte{nil, []byte("nope!"), b[:len(b)-1], append(append([]byte(nil), b...), 0)} {
		if _, err := pclntab.Decode(bad); err == nil {
			t.Fatalf("Decode(%x) succeeded", bad)
		}
	}
}

func TestLookup(t *testing.T) {
	tab := sample()
	cases := []struct {
		off  uint32
		line int
		ok   bool
	}{
		{49, 0, false},
		{50, 3, true},
		{79, 4, true},
		{80, 0, false},
		{115, 700, true},
		{139, 2, true},
		{140, 0, false},
		{pclntab.SyntheticBase, 1, true},
		{pclntab.SyntheticBase + 1, 0, false},
	}
	for _, c := range cases {
		pc, ok := tab.Lookup(c.off)
		if ok != c.ok || pc.Line != c.line {
			t.Errorf("Lookup(%d) = %+v, %v; want line %d, %v", c.off, pc, ok, c.line, c.ok)
		}
	}
}

func TestSourceMapRemap(t *testing.T) {
	m := wasm.NewModule()
	ft := m.AddFuncType(nil, nil)
	imp := m.ImportFunc("go", "f", ft)
	for i := 0; i < 2; i++ {
		enc := wasm.NewEncoder()
		enc.Nop()
		enc.Call(imp)
		m.DefineFunc(ft, wasm.CodeFrom(nil, enc))
	}
	bin, err := m.Encode()
	if err != nil {
		t.Fatal(err)
	}
	ranges, _, err := wasm.CodeFuncRanges(bin)
	if err != nil {
		t.Fatal(err)
	}
	tab := &pclntab.Table{}
	for i, r := range ranges {
		name := []string{"main.a", "main.b"}[i]
		tab.Funcs = append(tab.Funcs, pclntab.Func{Name: name, Entry: r.InstrStart - 1, File: "c:/x.go", Line: 1 + 10*i})
		tab.Ranges = append(tab.Ranges, pclntab.Range{Start: r.InstrStart - 1, End: r.InstrEnd})
		tab.PCs = append(tab.PCs,
			pclntab.PCEntry{Offset: r.InstrStart - 1, Func: i, File: "c:/x.go", Line: 1 + 10*i},
			pclntab.PCEntry{Offset: r.InstrStart + 1, Func: i, File: "", Line: 5 + 10*i, Flags: pclntab.PCPanic})
	}
	tab.Refs = []int{1}
	tab.AddSynthetic(pclntab.Func{Name: "runtime.goexit", File: "r", Line: 1, Flags: pclntab.FuncGoexit})

	sm, err := pclntab.SourceMap(tab)
	if err != nil {
		t.Fatal(err)
	}
	sm2, _ := pclntab.SourceMap(tab)
	if !bytes.Equal(sm, sm2) {
		t.Fatal("source map is not deterministic")
	}
	var doc struct {
		Version int      `json:"version"`
		Sources []string `json:"sources"`
	}
	if err := json.Unmarshal(sm, &doc); err != nil || doc.Version != 3 || len(doc.Sources) != 4 {
		t.Fatalf("bad source map %s", sm)
	}
	out, err := pclntab.Remap(tab, sm, bin)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(tab, out) {
		t.Fatalf("identity remap:\n got %+v\nwant %+v", out, tab)
	}

	// Functions without remaining code keep a resolvable entry.
	out, err = pclntab.Remap(tab, []byte(`{"version":3,"sources":[],"names":[],"mappings":"A"}`), bin)
	if err != nil {
		t.Fatal(err)
	}
	for i, f := range out.Funcs {
		pc, ok := out.Lookup(f.Entry)
		if !ok || pc.Func != i || pc.Line != f.Line {
			t.Fatalf("entry of %s unresolved: %+v", f.Name, pc)
		}
	}
}

func TestExpandCalls(t *testing.T) {
	m := wasm.NewModule()
	ft := m.AddFuncType(nil, nil)
	imp := m.ImportFunc("go", "f", ft)
	enc := wasm.NewEncoder()
	enc.Call(imp)
	enc.I32Const(0x10).Drop()
	enc.Call(imp)
	m.DefineFunc(ft, wasm.CodeFrom(nil, enc))
	bin, err := m.Encode()
	if err != nil {
		t.Fatal(err)
	}
	ranges, _, err := wasm.CodeFuncRanges(bin)
	if err != nil {
		t.Fatal(err)
	}
	r := ranges[0]
	tab := &pclntab.Table{
		Funcs:  []pclntab.Func{{Name: "main.a", Entry: r.InstrStart - 1, File: "a.go", Line: 1}},
		Ranges: []pclntab.Range{{Start: r.InstrStart - 1, End: r.InstrEnd}},
		PCs:    []pclntab.PCEntry{{Offset: r.InstrStart - 1, File: "a.go", Line: 1}},
	}
	tab.AddSynthetic(pclntab.Func{Name: "runtime.goexit", File: "r", Line: 1})
	out, err := pclntab.ExpandCalls(tab, bin)
	if err != nil {
		t.Fatal(err)
	}
	if len(out.PCs) != 4 || out.PCs[1].Offset != r.InstrStart || bin[out.PCs[2].Offset] != 0x10 || out.PCs[3] != tab.PCs[1] {
		t.Fatalf("expanded = %+v", out.PCs)
	}
}
