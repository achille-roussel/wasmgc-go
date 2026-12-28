package pclntab

import (
	"bytes"
	"testing"
)

func sampleTable() *Table {
	return &Table{
		Funcs: []FuncRange{
			{Name: "main.bar", EntryOff: 40, EndOff: 80, File: "bar.go", Line: 10},
			{Name: "main.foo", EntryOff: 10, EndOff: 40, File: "foo.go", Line: 3},
		},
		PCs: []PCEntry{
			{Offset: 50, FuncName: "main.bar", File: "bar.go", Line: 12},
			{Offset: 10, FuncName: "main.foo", File: "foo.go", Line: 3},
			{Offset: 22, FuncName: "main.foo", File: "foo.go", Line: 5},
			{Offset: 40, FuncName: "main.bar", File: "bar.go", Line: 10},
		},
	}
}

func TestEncodeDecodeRoundTrip(t *testing.T) {
	in := sampleTable()
	enc := Encode(in)
	if len(enc) < 5 || string(enc[:4]) != "WPCL" || enc[4] != 1 {
		t.Fatalf("bad header: %x", enc[:min(5, len(enc))])
	}
	got, err := Decode(enc)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Funcs) != 2 {
		t.Fatalf("nfuncs=%d", len(got.Funcs))
	}
	if got.Funcs[0].Name != "main.foo" || got.Funcs[0].EntryOff != 10 {
		t.Fatalf("funcs not sorted by EntryOff: %+v", got.Funcs)
	}
	if got.Funcs[1].Name != "main.bar" || got.Funcs[1].EndOff != 80 {
		t.Fatalf("second func: %+v", got.Funcs[1])
	}
	if len(got.PCs) != 4 {
		t.Fatalf("npcs=%d", len(got.PCs))
	}
	for i := 1; i < len(got.PCs); i++ {
		if got.PCs[i].Offset < got.PCs[i-1].Offset {
			t.Fatalf("PCs not sorted: %+v", got.PCs)
		}
	}
	if got.PCs[0].Offset != 10 || got.PCs[0].Line != 3 || got.PCs[0].FuncName != "main.foo" {
		t.Fatalf("first pc: %+v", got.PCs[0])
	}
	if got.PCs[2].Offset != 40 || got.PCs[2].File != "bar.go" {
		t.Fatalf("bar entry pc: %+v", got.PCs[2])
	}
}

func TestEncodeDeterministic(t *testing.T) {
	a := Encode(sampleTable())
	shuffled := &Table{
		Funcs: []FuncRange{
			{Name: "main.foo", EntryOff: 10, EndOff: 40, File: "foo.go", Line: 3},
			{Name: "main.bar", EntryOff: 40, EndOff: 80, File: "bar.go", Line: 10},
		},
		PCs: []PCEntry{
			{Offset: 40, FuncName: "main.bar", File: "bar.go", Line: 10},
			{Offset: 10, FuncName: "main.foo", File: "foo.go", Line: 3},
			{Offset: 50, FuncName: "main.bar", File: "bar.go", Line: 12},
			{Offset: 22, FuncName: "main.foo", File: "foo.go", Line: 5},
		},
	}
	b := Encode(shuffled)
	if !bytes.Equal(a, b) {
		t.Fatalf("encode not deterministic:\n%x\n%x", a, b)
	}
	// Encoding twice is identical.
	if !bytes.Equal(a, Encode(sampleTable())) {
		t.Fatal("second encode differed")
	}
}

func TestDecodeErrors(t *testing.T) {
	if _, err := Decode(nil); err == nil {
		t.Fatal("want truncated error")
	}
	if _, err := Decode([]byte("XXXX\x01")); err == nil {
		t.Fatal("want bad magic")
	}
	if _, err := Decode([]byte("WPCL\x02")); err == nil {
		t.Fatal("want bad version")
	}
	good := Encode(sampleTable())
	if _, err := Decode(append(append([]byte{}, good...), 0x00)); err == nil {
		t.Fatal("want trailing bytes error")
	}
	if _, err := Decode(good[:len(good)-1]); err == nil {
		t.Fatal("want truncated payload error")
	}
}

func TestLookup(t *testing.T) {
	tab, err := Decode(Encode(sampleTable()))
	if err != nil {
		t.Fatal(err)
	}
	pc, ok := Lookup(tab, 10)
	if !ok || pc.Line != 3 || pc.FuncName != "main.foo" {
		t.Fatalf("lookup 10: %+v ok=%v", pc, ok)
	}
	pc, ok = Lookup(tab, 21)
	if !ok || pc.Offset != 10 || pc.Line != 3 {
		t.Fatalf("lookup 21 should snap to 10: %+v ok=%v", pc, ok)
	}
	pc, ok = Lookup(tab, 22)
	if !ok || pc.Line != 5 {
		t.Fatalf("lookup 22: %+v ok=%v", pc, ok)
	}
	pc, ok = Lookup(tab, 79)
	if !ok || pc.FuncName != "main.bar" || pc.Line != 12 {
		t.Fatalf("lookup 79: %+v ok=%v", pc, ok)
	}
	if _, ok := Lookup(tab, 9); ok {
		t.Fatal("offset before first PC should miss")
	}
	if _, ok := Lookup(nil, 10); ok {
		t.Fatal("nil table")
	}

	// Empty FuncName on the PC is filled from the owning FuncRange.
	bare := &Table{
		Funcs: []FuncRange{{Name: "main.foo", EntryOff: 10, EndOff: 40, File: "foo.go", Line: 3}},
		PCs:   []PCEntry{{Offset: 10, File: "foo.go", Line: 3}},
	}
	pc, ok = Lookup(bare, 15)
	if !ok || pc.FuncName != "main.foo" {
		t.Fatalf("fill FuncName: %+v ok=%v", pc, ok)
	}
}

func TestEmptyTable(t *testing.T) {
	enc := Encode(&Table{})
	got, err := Decode(enc)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Funcs) != 0 || len(got.PCs) != 0 {
		t.Fatalf("empty: %+v", got)
	}
	if Encode(nil) == nil {
		t.Fatal("Encode(nil) should still emit a header")
	}
}

func TestModuleNeedsPCLN(t *testing.T) {
	if ModuleNeedsPCLN(false) {
		t.Fatal("no caller => no pclntab")
	}
	if !ModuleNeedsPCLN(true) {
		t.Fatal("caller => pclntab")
	}
	want := map[string]bool{
		"runtime.Caller":        true,
		"runtime.Callers":       true,
		"runtime.CallersFrames": true,
		"runtime.Stack":         true,
	}
	if len(StackIntrospectionFuncs) != len(want) {
		t.Fatalf("StackIntrospectionFuncs=%v", StackIntrospectionFuncs)
	}
	for _, n := range StackIntrospectionFuncs {
		if !want[n] {
			t.Fatalf("unexpected %q", n)
		}
	}
}

func TestAppendCustomSectionDoesNotShiftPrefix(t *testing.T) {
	mod := []byte{0x00, 0x61, 0x73, 0x6d, 0x01, 0x00, 0x00, 0x00}
	payload := Encode(sampleTable())
	out := AppendCustomSection(mod, SectionName, payload)
	if !bytes.Equal(out[:len(mod)], mod) {
		t.Fatal("custom section shifted module prefix")
	}
	if len(out) <= len(mod) {
		t.Fatal("section not appended")
	}
}
