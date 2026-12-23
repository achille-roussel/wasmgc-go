package desc

import (
	"encoding/binary"
	"strings"

	"github.com/achille-roussel/wasmgc-go/internal/ir"
)

const (
	typeNameTable  = "$descname.tab"
	typeNameLoad32 = "$descname.load32"
)

type idNameRec struct {
	id   int32
	name string
}

func packTypeNameTable(entries []idNameRec) []byte {
	n := 4
	for _, e := range entries {
		n += 8 + len(e.name)
	}
	buf := make([]byte, 0, n)
	var hdr [4]byte
	binary.LittleEndian.PutUint32(hdr[:], uint32(len(entries)))
	buf = append(buf, hdr[:]...)
	for _, e := range entries {
		binary.LittleEndian.PutUint32(hdr[:], uint32(e.id))
		buf = append(buf, hdr[:]...)
		binary.LittleEndian.PutUint32(hdr[:], uint32(len(e.name)))
		buf = append(buf, hdr[:]...)
		buf = append(buf, e.name...)
	}
	return buf
}

func unpackTypeNameTable(b []byte) []idNameRec {
	if len(b) < 4 {
		return nil
	}
	n := int(binary.LittleEndian.Uint32(b[:4]))
	off := 4
	out := make([]idNameRec, 0, n)
	for i := 0; i < n; i++ {
		if off+8 > len(b) {
			return nil
		}
		id := int32(binary.LittleEndian.Uint32(b[off : off+4]))
		ln := int(binary.LittleEndian.Uint32(b[off+4 : off+8]))
		off += 8
		if ln < 0 || off+ln > len(b) {
			return nil
		}
		out = append(out, idNameRec{id: id, name: string(b[off : off+ln])})
		off += ln
	}
	return out
}

func (g *gen) installTypeNameTable(entries []idNameRec) {
	blob := packTypeNameTable(entries)
	if d := g.mod.LookupData(typeNameTable); d != nil {
		d.Bytes = blob
		return
	}
	g.mod.Data = append(g.mod.Data, &ir.Data{Name: typeNameTable, Bytes: blob})
}

func (g *gen) emitTypeNameLoad32() {
	if g.mod.LookupFunc(typeNameLoad32) != nil {
		return
	}
	bytesTy := &ir.Ref{Named: "$go.bytes"}
	a := &ir.Var{Name: "a", Typ: bytesTy}
	off := &ir.Var{Name: "off", Typ: ir.TypeI32}
	get := func(delta int64) ir.Expr {
		idx := ir.Expr(&ir.Name{Raw: "off", Var: off})
		if delta != 0 {
			idx = &ir.Instr{Op: ir.OpI32Add, Args: []ir.Expr{
				&ir.Name{Raw: "off", Var: off},
				&ir.Const{Op: ir.OpI32Const, I64: delta},
			}}
		}
		return &ir.Instr{Op: ir.OpArrayGetU, Type: bytesTy, Args: []ir.Expr{
			&ir.Name{Raw: "a", Var: a},
			idx,
		}}
	}
	shl := func(x ir.Expr, n int64) ir.Expr {
		return &ir.Instr{Op: ir.OpI32Shl, Args: []ir.Expr{x, &ir.Const{Op: ir.OpI32Const, I64: n}}}
	}
	or := func(x, y ir.Expr) ir.Expr {
		return &ir.Instr{Op: ir.OpI32Or, Args: []ir.Expr{x, y}}
	}
	body := &ir.Seq{Stmts: []ir.Stmt{
		&ir.Return{Results: []ir.Expr{
			or(or(get(0), shl(get(1), 8)), or(shl(get(2), 16), shl(get(3), 24))),
		}},
	}}
	g.mod.Funcs = append(g.mod.Funcs, &ir.Func{
		Name:    typeNameLoad32,
		Params:  []*ir.Var{a, off},
		Results: []ir.Type{ir.TypeI32},
		Body:    body,
	})
}

// PruneDeadTypeNameTable drops packed display-name records whose type
// descriptor global was removed by DCE. The lookup helper stays O(1) code;
// only the data blob shrinks.
func PruneDeadTypeNameTable(m *ir.Module) {
	if m == nil {
		return
	}
	d := m.LookupData(typeNameTable)
	if d == nil {
		return
	}
	entries := unpackTypeNameTable(d.Bytes)
	if entries == nil && len(d.Bytes) > 0 {
		return
	}
	live := map[int32]bool{}
	for _, g := range m.Globals {
		if g == nil || !strings.HasPrefix(g.Name, "$go.type.") {
			continue
		}
		if id, ok := typeGlobalID(g); ok {
			live[id] = true
		}
	}
	kept := entries[:0]
	for _, e := range entries {
		if live[e.id] {
			kept = append(kept, e)
		}
	}
	d.Bytes = packTypeNameTable(kept)
}

func typeGlobalID(g *ir.Global) (int32, bool) {
	in, ok := g.Init.(*ir.Instr)
	if !ok || in.Op != ir.OpStructNew || len(in.Args) < 1 {
		return 0, false
	}
	c, ok := in.Args[0].(*ir.Const)
	if !ok || c.Op != ir.OpI32Const {
		return 0, false
	}
	return int32(c.I64), true
}
