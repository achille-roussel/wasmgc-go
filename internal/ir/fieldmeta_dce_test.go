package ir

import (
	"encoding/binary"
	"testing"
)

func fieldMetaDCEModule() *Module {
	typeTy := &Ref{Named: "$go.type"}
	mkType := func(name string, id int64) *Global {
		return &Global{
			Name: name,
			Typ:  typeTy,
			Init: &Instr{
				Op:   OpStructNew,
				Type: typeTy,
				Args: []Expr{&Const{Op: OpI32Const, I64: id}},
			},
		}
	}
	return &Module{
		StructFieldGoKeys: map[string][]string{
			"main.S": {"[]main.OnlyField"},
		},
		Globals: []*Global{
			mkType("$go.type.main.S", 1),
			mkType("$go.type.[]main.OnlyField", 2),
			mkType("$go.type.int", 3),
		},
		Funcs: []*Func{
			{
				Name:   "main.run",
				Export: "run",
				Body: &Seq{Stmts: []Stmt{
					&ExprStmt{X: &Instr{Op: OpGlobalGet, Global: "$go.type.main.S"}},
					&ExprStmt{X: &Instr{
						Op:   OpCall,
						Func: "$go.fieldType.at",
						Args: []Expr{
							&Const{Op: OpI32Const, I64: 1},
							&Const{Op: OpI32Const, I64: 0},
						},
					}},
					&Return{},
				}},
			},
			{
				Name:    "$go.fieldType.at",
				Params:  []*Var{{Name: "tid", Typ: TypeI32}, {Name: "i", Typ: TypeI32}},
				Results: []Type{typeTy},
				Body: &Seq{Stmts: []Stmt{
					&Return{Results: []Expr{&Instr{Op: OpGlobalGet, Global: "$go.type.int"}}},
				}},
			},
		},
	}
}

func TestPruneUnreachableKeepsStructFieldTypes(t *testing.T) {
	m := fieldMetaDCEModule()
	PruneUnreachable(m)
	if m.LookupGlobal("$go.type.[]main.OnlyField") == nil {
		t.Fatal("field type descriptor dropped; DCE must follow struct field-type edges")
	}
}

func TestDropUnreferencedTypeGlobalsKeepsFieldTypes(t *testing.T) {
	m := fieldMetaDCEModule()
	dropUnreferencedTypeGlobals(m)
	if m.LookupGlobal("$go.type.[]main.OnlyField") == nil {
		t.Fatal("dropUnreferencedTypeGlobals dropped a field type only named in the field-type table")
	}
}

func TestPruneUnreachableKeepsStructFieldTypesFromTab(t *testing.T) {
	m := fieldMetaDCEModule()
	m.StructFieldGoKeys = nil
	var buf []byte
	put := func(v uint32) {
		var b [4]byte
		binary.LittleEndian.PutUint32(b[:], v)
		buf = append(buf, b[:]...)
	}
	put(1) // n entries
	put(1) // struct type id
	put(1) // n fields
	put(2) // field type id
	m.Data = []*Data{{Name: fieldTypeTab, Bytes: buf}}
	PruneUnreachable(m)
	if m.LookupGlobal("$go.type.[]main.OnlyField") == nil {
		t.Fatal("field type descriptor dropped; DCE must read $go.fieldType.tab edges")
	}
}

func TestScrubDeadGlobalStoresKeepsStructFieldTypes(t *testing.T) {
	m := fieldMetaDCEModule()
	ScrubDeadGlobalStores(m)
	if m.LookupGlobal("$go.type.[]main.OnlyField") == nil {
		t.Fatal("ScrubDeadGlobalStores dropped a field type only named in the field-type table")
	}
}

func TestIsReflectTypeCompareCallEqualWrap(t *testing.T) {
	if !isReflectTypeCompareCall("$go.wrap.ptr_reflect_rtype.reflect_ptr_rtype_Equal") {
		t.Fatal("shared wrap names end in _Equal, not _equal")
	}
	if isReflectTypeCompareCall("$go.wrap.main_T.main_T_M") {
		t.Fatal("unrelated wrap must not match Equal")
	}
}
