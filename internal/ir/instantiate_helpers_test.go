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
	closeInstantiated(m, inst)
	if inst["[]uint8"] {
		t.Fatalf("close must not Instantiated []uint8 from Builder, got %v", inst)
	}
}
