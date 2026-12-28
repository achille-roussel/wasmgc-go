package pclntab

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/achille-roussel/wasmgc-go/internal/wasm"
	"github.com/achille-roussel/wasmgc-go/internal/wasmopt"
)

func TestSourceMapRoundTrip(t *testing.T) {
	in := sampleTable()
	js, err := SourceMap(in)
	if err != nil {
		t.Fatal(err)
	}
	var doc sourceMapV3
	if err := json.Unmarshal(js, &doc); err != nil {
		t.Fatal(err)
	}
	if doc.Version != 3 {
		t.Fatalf("version=%d", doc.Version)
	}
	if len(doc.Sources) == 0 {
		t.Fatal("no sources")
	}
	for _, s := range doc.Sources {
		if !strings.Contains(s, sourceSep) {
			t.Fatalf("source %q missing record separator", s)
		}
	}
	got, err := TableFromSourceMap(js)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.PCs) == 0 {
		t.Fatal("no PCs rebuilt")
	}
	if len(got.Funcs) != 2 {
		t.Fatalf("nfuncs=%d %+v", len(got.Funcs), got.Funcs)
	}
	if got.Funcs[0].Name != "main.foo" || got.Funcs[0].EntryOff != 10 {
		t.Fatalf("foo range: %+v", got.Funcs[0])
	}
	if got.Funcs[0].EndOff != 40 {
		t.Fatalf("foo EndOff=%d want 40 (next func entry)", got.Funcs[0].EndOff)
	}
	if got.Funcs[1].Name != "main.bar" || got.Funcs[1].EntryOff != 40 {
		t.Fatalf("bar range: %+v", got.Funcs[1])
	}

	pc, ok := Lookup(got, 22)
	if !ok || pc.FuncName != "main.foo" || pc.File != "foo.go" || pc.Line != 5 {
		t.Fatalf("lookup 22: %+v ok=%v", pc, ok)
	}
	pc, ok = Lookup(got, 50)
	if !ok || pc.FuncName != "main.bar" || pc.Line != 12 {
		t.Fatalf("lookup 50: %+v ok=%v", pc, ok)
	}
}

func TestSourceMapDeterministic(t *testing.T) {
	a, err := SourceMap(sampleTable())
	if err != nil {
		t.Fatal(err)
	}
	b, err := SourceMap(&Table{
		Funcs: []FuncRange{
			{Name: "main.foo", EntryOff: 10, EndOff: 40, File: "foo.go", Line: 3},
			{Name: "main.bar", EntryOff: 40, EndOff: 80, File: "bar.go", Line: 10},
		},
		PCs: []PCEntry{
			{Offset: 40, FuncName: "main.bar", File: "bar.go", Line: 10},
			{Offset: 50, FuncName: "main.bar", File: "bar.go", Line: 12},
			{Offset: 22, FuncName: "main.foo", File: "foo.go", Line: 5},
			{Offset: 10, FuncName: "main.foo", File: "foo.go", Line: 3},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if string(a) != string(b) {
		t.Fatalf("source map not deterministic:\n%s\n%s", a, b)
	}
}

func TestVLQSigned(t *testing.T) {
	cases := []int{0, 1, -1, 15, 16, -16, 31, 32, -32, 123, -123, 1000, -1000}
	for _, n := range cases {
		enc := encodeVLQ(n)
		got, k, err := decodeVLQ(enc)
		if err != nil {
			t.Fatalf("decode %d (%q): %v", n, enc, err)
		}
		if k != len(enc) {
			t.Fatalf("decode %d consumed %d of %d", n, k, len(enc))
		}
		if got != n {
			t.Fatalf("vlq %d: got %d via %q", n, got, enc)
		}
	}
}

func TestTableFromSourceMapEmpty(t *testing.T) {
	got, err := TableFromSourceMap([]byte(`{"version":3,"sources":[],"names":[],"mappings":""}`))
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Funcs) != 0 || len(got.PCs) != 0 {
		t.Fatalf("empty map: %+v", got)
	}
}

func TestBinaryenSourceMapRemap(t *testing.T) {
	if _, err := exec.LookPath("wasm-opt"); err != nil {
		t.Skip("wasm-opt not on PATH")
	}

	m := wasm.NewModule()
	ft := m.AddFuncType(nil, nil)
	enc := wasm.NewEncoder()
	enc.Nop()
	enc.Nop()
	enc.Nop()
	m.DefineFunc(ft, wasm.CodeFrom(nil, enc))
	m.ExportFunc("run", 0)
	bin, err := m.Encode()
	if err != nil {
		t.Fatal(err)
	}

	// Map the three nops. Offsets are discovered from the encoded bytes.
	var nopOff []uint32
	for i, b := range bin {
		if b == wasm.OpNop {
			nopOff = append(nopOff, uint32(i))
		}
	}
	if len(nopOff) < 3 {
		t.Fatalf("expected nops in module, got %v hex=%x", nopOff, bin)
	}
	nopOff = nopOff[len(nopOff)-3:]

	tab := &Table{
		Funcs: []FuncRange{{
			Name: "main.run", EntryOff: nopOff[0], EndOff: nopOff[2] + 1,
			File: "main.go", Line: 4,
		}},
		PCs: []PCEntry{
			{Offset: nopOff[0], FuncName: "main.run", File: "main.go", Line: 4},
			{Offset: nopOff[1], FuncName: "main.run", File: "main.go", Line: 5},
			{Offset: nopOff[2], FuncName: "main.run", File: "main.go", Line: 6},
		},
	}
	smap, err := SourceMap(tab)
	if err != nil {
		t.Fatal(err)
	}

	out, outMap, err := wasmopt.Optimize(bin, wasmopt.Options{
		Level:     wasmopt.Z,
		SourceMap: smap,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(out) < 8 || string(out[:4]) != "\x00asm" {
		t.Fatalf("not wasm: %d bytes", len(out))
	}
	if len(outMap) == 0 {
		t.Fatal("wasm-opt produced empty source map")
	}

	var doc sourceMapV3
	if err := json.Unmarshal(outMap, &doc); err != nil {
		t.Fatalf("out map json: %v\n%s", err, outMap)
	}
	found := false
	for _, s := range doc.Sources {
		if strings.Contains(s, "main.run") && strings.Contains(s, "main.go") {
			found = true
		}
	}
	if !found {
		t.Fatalf("Binaryen dropped sources: %v", doc.Sources)
	}

	rebuilt, err := TableFromSourceMap(outMap)
	if err != nil {
		t.Fatal(err)
	}
	if len(rebuilt.Funcs) == 0 && len(rebuilt.PCs) == 0 {
		// -Oz may drop all nops; still require sources survived in the map JSON.
		t.Logf("optimizer dropped mapped nops; sources preserved: %v", doc.Sources)
	} else {
		for _, f := range rebuilt.Funcs {
			if f.Name != "main.run" {
				t.Fatalf("rebuilt func %q", f.Name)
			}
			if f.File != "main.go" {
				t.Fatalf("rebuilt file %q", f.File)
			}
		}
	}

	// Custom sections at the end do not shift code offsets: append after opt.
	payload := Encode(rebuilt)
	withSec := wasm.AppendCustomSection(out, SectionName, payload)
	if len(withSec) <= len(out) {
		t.Fatal("pclntab section not appended")
	}
	secs, err := wasm.SectionSizes(withSec)
	if err != nil {
		t.Fatal(err)
	}
	last := secs[len(secs)-1]
	if last.Name != "custom:"+SectionName {
		t.Fatalf("last section %q", last.Name)
	}

	dir := t.TempDir()
	path := filepath.Join(dir, "opt.wasm")
	if err := os.WriteFile(path, withSec, 0o644); err != nil {
		t.Fatal(err)
	}
}
