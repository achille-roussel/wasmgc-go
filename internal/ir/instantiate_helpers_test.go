package ir

import "testing"

func TestStdlibBufferCloseHelpers(t *testing.T) {
	if !isBufferishUint8Type("[]uint8") {
		t.Fatal("[]uint8 should be bufferish")
	}
	if !isStdlibInternalType("strings.Builder") {
		t.Fatal("strings.Builder should be stdlib internal")
	}
	if !isStdlibInternalType("encoding.json.jsontext.objectMember") {
		t.Fatal("objectMember should be stdlib internal")
	}
	if isStdlibInternalType("main.Payload") {
		t.Fatal("main.Payload must not be stdlib internal")
	}
	if !isStdlibBufferSeedFunc("fmt.(*pp).printValue") {
		t.Fatal("fmt should be buffer seed func")
	}
	if !isStdlibBufferSeedFunc("reflect.Value.SetBytes") {
		t.Fatal("reflect.SetBytes should be buffer seed func")
	}
	if isStdlibBufferSeedFunc("main.main") {
		t.Fatal("main must not be buffer seed")
	}
	if !isStdlibBufferSeedFunc("io.Copy") {
		t.Fatal("io should be buffer seed func")
	}
	if !isBufferishUint8Type("[256][]uint8") {
		t.Fatal("[256][]uint8 should be bufferish")
	}
}

func TestGoTestFuncPackageDetection(t *testing.T) {
	if !isGoTestFuncName("encoding.json.TestEncodeBytekind") {
		t.Fatal("encoding.json.TestEncodeBytekind")
	}
	if !isGoTestFuncName("time.TestUnmarshalJSON.func1") {
		t.Fatal("time.TestUnmarshalJSON.func1")
	}
	if isGoTestFuncName("time.Time.UnmarshalJSON") {
		t.Fatal("Time.UnmarshalJSON is not a test func")
	}
	if got := irFuncPackage("encoding.json.TestEncodeBytekind"); got != "encoding.json" {
		t.Fatalf("pkg = %q", got)
	}
	if got := irFuncPackage("encoding.json.init.0"); got != "encoding.json" {
		t.Fatalf("init pkg = %q", got)
	}
	if got := irFuncPackage("encoding.json.init"); got != "encoding.json" {
		t.Fatalf("init pkg = %q", got)
	}
	if got := irFuncPackage("(*time.Time).UnmarshalJSON"); got != "time" {
		t.Fatalf("method pkg = %q", got)
	}
	if got := typeKeyPackage("encoding.json.ByteSlice"); got != "encoding.json" {
		t.Fatalf("type pkg = %q", got)
	}
	if typeKeyFromIRTypeBytes(&Ref{Named: "$go.slice.i8"}) != "[]uint8" {
		t.Fatal("test seed must map $go.slice.i8")
	}
	if typeKeyFromIRType(&Ref{Named: "$go.slice.i8"}) != "" {
		t.Fatal("app seed must not map $go.slice.i8")
	}
}

func TestCloseSkipsBuilderBuf(t *testing.T) {
	m := &Module{}
	m.Types = []*TypeDef{
		{Name: "$go.struct.strings.Builder", Kind: TypeStruct, Fields: []Field{
			{Name: "buf", Type: &Ref{Named: "$go.slice.i8"}},
		}},
	}
	m.Funcs = []*Func{
		{Name: "$go.fieldType.strings_Builder", Body: &Seq{Stmts: []Stmt{
			&Return{Results: []Expr{&Instr{Op: OpGlobalGet, Global: "$go.type.[]uint8"}}},
		}}},
	}
	inst := map[string]bool{"strings.Builder": true}
	closeInstantiated(m, inst, nil)
	if inst["[]uint8"] {
		t.Fatalf("close must not Instantiated []uint8 from Builder, got %v", inst)
	}
}
