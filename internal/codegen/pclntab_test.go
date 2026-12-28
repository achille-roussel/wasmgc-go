package codegen_test

import (
	"bytes"
	"testing"

	"github.com/achille-roussel/wasmgc-go/internal/codegen"
	"github.com/achille-roussel/wasmgc-go/internal/ir"
	"github.com/achille-roussel/wasmgc-go/internal/pclntab"
	"github.com/achille-roussel/wasmgc-go/internal/wasm"
)

func TestPCLNTabRecordsCallSites(t *testing.T) {
	src := `low
func runtime.Caller(skip i32) {
  return
}

func export "run" main.main() {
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
	f := m.LookupFunc("main.main")
	f.GoName = "main.main"
	f.Pos = ir.Pos{File: "main.go", Line: 3}
	call := f.Body.(*ir.Seq).Stmts[0].(*ir.ExprStmt).X.(*ir.Instr)
	call.Pos = ir.Pos{File: "main.go", Line: 7}
	m.FuncPCRefs = []string{"main.main"}

	bin, err := codegen.Module(m, codegen.Options{})
	if err != nil {
		t.Fatal(err)
	}
	again, err := codegen.Module(m, codegen.Options{})
	if err != nil || !bytes.Equal(bin, again) {
		t.Fatalf("codegen output is not deterministic: %v", err)
	}
	payload, err := wasm.CustomSectionPayload(bin, pclntab.SectionName)
	if err != nil || payload == nil {
		t.Fatalf("missing pclntab: %v", err)
	}
	tab, err := pclntab.Decode(payload)
	if err != nil {
		t.Fatal(err)
	}
	if len(tab.Funcs) != 1 || tab.Funcs[0].Name != "main.main" || len(tab.Refs) != 1 || tab.Refs[0] != 0 {
		t.Fatalf("unexpected table %+v", tab)
	}
	entry, ok := tab.Lookup(tab.Funcs[0].Entry)
	if !ok || entry.Line != 3 {
		t.Fatalf("entry = %+v", entry)
	}
	found := false
	for _, pc := range tab.PCs {
		if pc.Line == 7 {
			found = true
			if bin[pc.Offset] != 0x10 {
				t.Fatalf("call mark at %d is opcode %#x", pc.Offset, bin[pc.Offset])
			}
		}
	}
	if !found {
		t.Fatalf("missing call site: %+v", tab.PCs)
	}
}

func TestPCLNTabOmittedWithoutStackIntrospection(t *testing.T) {
	b := compileGolden(t, "empty_main.ir", codegen.Options{})
	payload, err := wasm.CustomSectionPayload(b, pclntab.SectionName)
	if err != nil {
		t.Fatal(err)
	}
	if payload != nil {
		t.Fatal("unexpected pclntab")
	}
}
