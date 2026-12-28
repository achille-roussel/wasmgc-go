package codegen_test

import (
	"testing"

	"github.com/achille-roussel/wasmgc-go/internal/codegen"
	"github.com/achille-roussel/wasmgc-go/internal/ir"
	"github.com/achille-roussel/wasmgc-go/internal/pclntab"
	"github.com/achille-roussel/wasmgc-go/internal/wasm"
)

func TestPCLNTabEmittedWhenCallerReachable(t *testing.T) {
	src := `low
func runtime.Caller(skip i32) {
  return
}

func export "run" main.run() {
  call runtime.Caller(0)
  return
}
`
	m, err := ir.Parse("caller.ir", src)
	if err != nil {
		t.Fatal(err)
	}
	if err := codegen.PrepareForCodegen(m); err != nil {
		t.Fatal(err)
	}
	bin, err := codegen.Module(m, codegen.Options{})
	if err != nil {
		t.Fatal(err)
	}
	payload, err := wasm.CustomSectionPayload(bin, pclntab.SectionName)
	if err != nil {
		t.Fatal(err)
	}
	if len(payload) == 0 {
		t.Fatal("expected wasmgc.pclntab custom section")
	}
	tab, err := pclntab.Decode(payload)
	if err != nil {
		t.Fatal(err)
	}
	if len(tab.Funcs) == 0 {
		t.Fatal("pclntab has no function ranges")
	}
	foundRun := false
	for _, f := range tab.Funcs {
		if f.Name == "main.run" || f.Name == "runtime.Caller" {
			foundRun = true
			if f.EntryOff == 0 || f.EndOff <= f.EntryOff {
				t.Fatalf("bad range for %s: %+v", f.Name, f)
			}
			if int(f.EntryOff) >= len(bin) {
				t.Fatalf("%s EntryOff %d past module", f.Name, f.EntryOff)
			}
		}
	}
	if !foundRun {
		t.Fatalf("missing main.run/runtime.Caller in pclntab funcs: %+v", tab.Funcs)
	}
	if len(tab.PCs) == 0 {
		t.Fatal("expected PC marks from call/entry Pos")
	}
	ranges, _, err := wasm.CodeFuncRanges(bin)
	if err != nil {
		t.Fatal(err)
	}
	if len(ranges) == 0 {
		t.Fatal("no code ranges")
	}
}

func TestPCLNTabOmittedWithoutStackIntrospection(t *testing.T) {
	b := compileGolden(t, "empty_main.ir", codegen.Options{})
	payload, err := wasm.CustomSectionPayload(b, pclntab.SectionName)
	if err != nil {
		t.Fatal(err)
	}
	if len(payload) != 0 {
		t.Fatal("pclntab section should be omitted when Caller is unreachable")
	}
}

func TestStackNameFillAndHostImports(t *testing.T) {
	src := `low
type $go.bytes array mut i8
type $go.string struct {
  data ref $go.bytes
  start i32
  len i32
}

func runtime.stackNameBytes(i i32, ptr i32, max i32) i32 {
}

func runtime.stackName(i i32) ref $go.string {
}

func runtime.Caller(skip i32) {
  %s = call runtime.stackName(0)
  return
}

func export "run" main.run() {
  call runtime.Caller(0)
  return
}
`
	m, err := ir.Parse("stackname.ir", src)
	if err != nil {
		t.Fatal(err)
	}
	if err := codegen.PrepareForCodegen(m); err != nil {
		t.Fatal(err)
	}
	bin, err := codegen.Module(m, codegen.Options{})
	if err != nil {
		t.Fatal(err)
	}
	payload, err := wasm.CustomSectionPayload(bin, pclntab.SectionName)
	if err != nil {
		t.Fatal(err)
	}
	if len(payload) == 0 {
		t.Fatal("expected wasmgc.pclntab custom section")
	}
	if !bytesContainsImport(bin, "runtime.stackNameBytes") {
		t.Fatal("expected go.runtime.stackNameBytes import")
	}
}

func bytesContainsImport(bin []byte, name string) bool {
	// Import names are stored as UTF-8 in the import section; a substring
	// check is enough for this unit test.
	return len(bin) > 0 && stringIndex(bin, name) >= 0
}

func stringIndex(b []byte, s string) int {
	n := len(s)
	if n == 0 {
		return 0
	}
	for i := 0; i+n <= len(b); i++ {
		if string(b[i:i+n]) == s {
			return i
		}
	}
	return -1
}
