package desc

import (
	"encoding/binary"
	"fmt"
	"sort"
	"strings"

	"github.com/achille-roussel/wasmgc-go/internal/ir"
)

const (
	fieldNameTab  = "$go.fieldName.tab"
	fieldTagTab   = "$go.fieldTag.tab"
	fieldTypeAtFn = "$go.fieldType.at"
	fieldNameAtFn = "$go.fieldName.at"
	fieldTagAtFn  = "$go.fieldTag.at"
)

// fieldStringEntry is one struct's packed name or tag blob keyed by type id.
type fieldStringEntry struct {
	id   int32
	blob []byte // packFieldStringBlob encoding
}

// fieldTypeEntry is one struct's field-type ids keyed by type id.
type fieldTypeEntry struct {
	id       int32
	fieldIDs []int32 // per-field $go.type.id
}

func packFieldStringTab(entries []fieldStringEntry) []byte {
	n := 4
	for _, e := range entries {
		n += 8 + len(e.blob)
	}
	buf := make([]byte, 0, n)
	var hdr [4]byte
	binary.LittleEndian.PutUint32(hdr[:], uint32(len(entries)))
	buf = append(buf, hdr[:]...)
	for _, e := range entries {
		binary.LittleEndian.PutUint32(hdr[:], uint32(e.id))
		buf = append(buf, hdr[:]...)
		binary.LittleEndian.PutUint32(hdr[:], uint32(len(e.blob)))
		buf = append(buf, hdr[:]...)
		buf = append(buf, e.blob...)
	}
	return buf
}

func unpackFieldStringTab(b []byte) []fieldStringEntry {
	if len(b) < 4 {
		return nil
	}
	n := int(binary.LittleEndian.Uint32(b[:4]))
	off := 4
	out := make([]fieldStringEntry, 0, n)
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
		blob := append([]byte(nil), b[off:off+ln]...)
		off += ln
		out = append(out, fieldStringEntry{id: id, blob: blob})
	}
	return out
}

func packFieldTypeTab(entries []fieldTypeEntry) []byte {
	n := 4
	for _, e := range entries {
		n += 8 + 4*len(e.fieldIDs)
	}
	buf := make([]byte, 0, n)
	var hdr [4]byte
	binary.LittleEndian.PutUint32(hdr[:], uint32(len(entries)))
	buf = append(buf, hdr[:]...)
	for _, e := range entries {
		binary.LittleEndian.PutUint32(hdr[:], uint32(e.id))
		buf = append(buf, hdr[:]...)
		binary.LittleEndian.PutUint32(hdr[:], uint32(len(e.fieldIDs)))
		buf = append(buf, hdr[:]...)
		for _, fid := range e.fieldIDs {
			binary.LittleEndian.PutUint32(hdr[:], uint32(fid))
			buf = append(buf, hdr[:]...)
		}
	}
	return buf
}

func unpackFieldTypeTab(b []byte) []fieldTypeEntry {
	if len(b) < 4 {
		return nil
	}
	n := int(binary.LittleEndian.Uint32(b[:4]))
	off := 4
	out := make([]fieldTypeEntry, 0, n)
	for i := 0; i < n; i++ {
		if off+8 > len(b) {
			return nil
		}
		id := int32(binary.LittleEndian.Uint32(b[off : off+4]))
		nf := int(binary.LittleEndian.Uint32(b[off+4 : off+8]))
		off += 8
		if nf < 0 || off+4*nf > len(b) {
			return nil
		}
		ids := make([]int32, nf)
		for j := 0; j < nf; j++ {
			ids[j] = int32(binary.LittleEndian.Uint32(b[off : off+4]))
			off += 4
		}
		out = append(out, fieldTypeEntry{id: id, fieldIDs: ids})
	}
	return out
}

func installData(m *ir.Module, name string, blob []byte) {
	if d := m.LookupData(name); d != nil {
		d.Bytes = blob
		return
	}
	m.Data = append(m.Data, &ir.Data{Name: name, Bytes: blob})
}

func sortFieldStringEntries(entries []fieldStringEntry) {
	sort.Slice(entries, func(i, j int) bool { return entries[i].id < entries[j].id })
}

func sortFieldTypeEntries(entries []fieldTypeEntry) {
	sort.Slice(entries, func(i, j int) bool { return entries[i].id < entries[j].id })
}

// installFieldMetaTables packs accumulated field metadata into passive data
// segments and emits shared (typeID, i) → value helpers used by ReflectStructField*.
func (g *gen) installFieldMetaTables() {
	if len(g.fieldNameEntries) > 0 {
		sortFieldStringEntries(g.fieldNameEntries)
		installData(g.mod, fieldNameTab, packFieldStringTab(g.fieldNameEntries))
		g.emitFieldStringAt(fieldNameAtFn, fieldNameTab)
	}
	if len(g.fieldTagEntries) > 0 {
		sortFieldStringEntries(g.fieldTagEntries)
		installData(g.mod, fieldTagTab, packFieldStringTab(g.fieldTagEntries))
		g.emitFieldStringAt(fieldTagAtFn, fieldTagTab)
	}
	if len(g.fieldTypeEntries) > 0 {
		sortFieldTypeEntries(g.fieldTypeEntries)
		installData(g.mod, fieldTypeTab, packFieldTypeTab(g.fieldTypeEntries))
		// Stub only: CompactReflectTables rewrites this to use dense
		// ReflectTypeAt indices. Avoids a giant $go.initTypeById.
		g.emitFieldTypeAtStub()
	}
}

// emitFieldTypeAtStub installs a placeholder $go.fieldType.at that returns a
// fallback descriptor. finalizeFieldTypeTab replaces it after typeTable exists.
// The stub must array.new_data the tab so PruneUnusedData does not delete it
// before CompactReflectTables runs.
func (g *gen) emitFieldTypeAtStub() {
	fallback := "$go.type.int"
	if g.mod.LookupGlobal(fallback) == nil {
		fallback = "$go.type.struct{}"
	}
	if g.mod.LookupGlobal(fallback) == nil {
		keys := make([]string, 0, len(g.types))
		for k := range g.types {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			tr := g.types[k]
			if tr != nil && tr.descOK && tr.global != "" {
				fallback = tr.global
				break
			}
		}
	}
	tid := &ir.Var{Name: "tid", Typ: ir.TypeI32}
	idx := &ir.Var{Name: "i", Typ: ir.TypeI32}
	bytesTy := &ir.Ref{Named: "$go.bytes"}
	keep := &ir.Var{Name: "keep", Typ: bytesTy}
	body := &ir.Seq{Stmts: []ir.Stmt{
		&ir.VarDef{Var: keep},
		// Keep $go.fieldType.tab live across pre-CompactReflectTables DCE.
		assignVar(keep, &ir.Instr{Op: ir.OpArrayNewData, Type: bytesTy, Data: fieldTypeTab}),
		&ir.Return{Results: []ir.Expr{&ir.Instr{Op: ir.OpGlobalGet, Global: fallback}}},
	}}
	if existing := g.mod.LookupFunc(fieldTypeAtFn); existing != nil {
		existing.Params = []*ir.Var{tid, idx}
		existing.Results = []ir.Type{&ir.Ref{Named: "$go.type"}}
		existing.Body = body
		existing.Locals = nil
		return
	}
	g.mod.Funcs = append(g.mod.Funcs, &ir.Func{
		Name:    fieldTypeAtFn,
		Params:  []*ir.Var{tid, idx},
		Results: []ir.Type{&ir.Ref{Named: "$go.type"}},
		Body:    body,
	})
}

// emitFieldStringAt emits (tid, i) → string scanning a fieldName/Tag table.
// On match it walks the entry's packFieldStringBlob in-place (string shares
// the table blob as backing store — same pattern as ReflectTypeName).
func (g *gen) emitFieldStringAt(fnName, tabName string) {
	if g.mod.LookupFunc(fnName) != nil {
		return
	}
	g.emitTypeNameLoad32()
	bytesTy := &ir.Ref{Named: "$go.bytes"}
	strTy := &ir.Ref{Named: "$go.string"}
	tid := &ir.Var{Name: "tid", Typ: ir.TypeI32}
	idx := &ir.Var{Name: "i", Typ: ir.TypeI32}
	blob := &ir.Var{Name: "blob", Typ: bytesTy}
	off := &ir.Var{Name: "off", Typ: ir.TypeI32}
	nEnt := &ir.Var{Name: "nEnt", Typ: ir.TypeI32}
	j := &ir.Var{Name: "j", Typ: ir.TypeI32}
	rid := &ir.Var{Name: "rid", Typ: ir.TypeI32}
	blen := &ir.Var{Name: "blen", Typ: ir.TypeI32}
	end := &ir.Var{Name: "end", Typ: ir.TypeI32}
	k := &ir.Var{Name: "k", Typ: ir.TypeI32}
	n := &ir.Var{Name: "n", Typ: ir.TypeI32}
	empty := g.stringConstExpr("")
	use := func(v *ir.Var) ir.Expr { return &ir.Name{Raw: v.Name, Var: v} }
	loadU32 := func(at ir.Expr) ir.Expr {
		return &ir.Instr{Op: ir.OpCall, Func: typeNameLoad32, Args: []ir.Expr{use(blob), at}}
	}
	// Walk field records at [off, end) until k==idx; return string or "".
	walkFields := &ir.Seq{Stmts: []ir.Stmt{
		assignVar(k, &ir.Const{Op: ir.OpI32Const, I64: 0}),
		&ir.Block{Name: "$fw.break", Body: &ir.Seq{Stmts: []ir.Stmt{
			&ir.Loop{Name: "$fw.loop", Body: &ir.Seq{Stmts: []ir.Stmt{
				&ir.Br{Label: "$fw.break", Cond: &ir.Instr{Op: ir.OpI32GeU, Args: []ir.Expr{use(k), use(idx)}}},
				// Need 4 bytes for length at off.
				&ir.If{
					Cond: &ir.Instr{Op: ir.OpI32GtU, Args: []ir.Expr{
						&ir.Instr{Op: ir.OpI32Add, Args: []ir.Expr{use(off), &ir.Const{Op: ir.OpI32Const, I64: 4}}},
						use(end),
					}},
					Then: &ir.Seq{Stmts: []ir.Stmt{&ir.Return{Results: []ir.Expr{empty}}}},
				},
				assignVar(n, loadU32(use(off))),
				assignVar(off, &ir.Instr{Op: ir.OpI32Add, Args: []ir.Expr{
					use(off),
					&ir.Instr{Op: ir.OpI32Add, Args: []ir.Expr{
						&ir.Const{Op: ir.OpI32Const, I64: 4},
						use(n),
					}},
				}}),
				&ir.If{
					Cond: &ir.Instr{Op: ir.OpI32GtU, Args: []ir.Expr{use(off), use(end)}},
					Then: &ir.Seq{Stmts: []ir.Stmt{&ir.Return{Results: []ir.Expr{empty}}}},
				},
				assignVar(k, &ir.Instr{Op: ir.OpI32Add, Args: []ir.Expr{use(k), &ir.Const{Op: ir.OpI32Const, I64: 1}}}),
				&ir.Br{Label: "$fw.loop"},
			}}},
		}}},
		&ir.If{
			Cond: &ir.Instr{Op: ir.OpI32GtU, Args: []ir.Expr{
				&ir.Instr{Op: ir.OpI32Add, Args: []ir.Expr{use(off), &ir.Const{Op: ir.OpI32Const, I64: 4}}},
				use(end),
			}},
			Then: &ir.Seq{Stmts: []ir.Stmt{&ir.Return{Results: []ir.Expr{empty}}}},
		},
		assignVar(n, loadU32(use(off))),
		&ir.If{
			Cond: &ir.Instr{Op: ir.OpI32GtU, Args: []ir.Expr{
				&ir.Instr{Op: ir.OpI32Add, Args: []ir.Expr{
					&ir.Instr{Op: ir.OpI32Add, Args: []ir.Expr{use(off), &ir.Const{Op: ir.OpI32Const, I64: 4}}},
					use(n),
				}},
				use(end),
			}},
			Then: &ir.Seq{Stmts: []ir.Stmt{&ir.Return{Results: []ir.Expr{empty}}}},
		},
		&ir.Return{Results: []ir.Expr{&ir.Instr{
			Op:   ir.OpStructNew,
			Type: strTy,
			Args: []ir.Expr{
				use(blob),
				&ir.Instr{Op: ir.OpI32Add, Args: []ir.Expr{use(off), &ir.Const{Op: ir.OpI32Const, I64: 4}}},
				use(n),
			},
		}}},
	}}
	scanLoop := &ir.Seq{Stmts: []ir.Stmt{
		&ir.Br{Label: "$fs.break", Cond: &ir.Instr{Op: ir.OpI32GeU, Args: []ir.Expr{use(j), use(nEnt)}}},
		assignVar(rid, loadU32(use(off))),
		assignVar(off, &ir.Instr{Op: ir.OpI32Add, Args: []ir.Expr{use(off), &ir.Const{Op: ir.OpI32Const, I64: 4}}}),
		assignVar(blen, loadU32(use(off))),
		assignVar(off, &ir.Instr{Op: ir.OpI32Add, Args: []ir.Expr{use(off), &ir.Const{Op: ir.OpI32Const, I64: 4}}}),
		&ir.If{
			Cond: &ir.Instr{Op: ir.OpI32Eq, Args: []ir.Expr{use(rid), use(tid)}},
			Then: &ir.Seq{Stmts: []ir.Stmt{
				assignVar(end, &ir.Instr{Op: ir.OpI32Add, Args: []ir.Expr{use(off), use(blen)}}),
				walkFields,
			}},
		},
		assignVar(off, &ir.Instr{Op: ir.OpI32Add, Args: []ir.Expr{use(off), use(blen)}}),
		assignVar(j, &ir.Instr{Op: ir.OpI32Add, Args: []ir.Expr{use(j), &ir.Const{Op: ir.OpI32Const, I64: 1}}}),
		&ir.Br{Label: "$fs.loop"},
	}}
	body := &ir.Seq{Stmts: []ir.Stmt{
		&ir.VarDef{Var: blob}, &ir.VarDef{Var: off}, &ir.VarDef{Var: nEnt},
		&ir.VarDef{Var: j}, &ir.VarDef{Var: rid}, &ir.VarDef{Var: blen},
		&ir.VarDef{Var: end}, &ir.VarDef{Var: k}, &ir.VarDef{Var: n},
		assignVar(blob, &ir.Instr{Op: ir.OpArrayNewData, Type: bytesTy, Data: tabName}),
		assignVar(nEnt, loadU32(&ir.Const{Op: ir.OpI32Const, I64: 0})),
		assignVar(off, &ir.Const{Op: ir.OpI32Const, I64: 4}),
		assignVar(j, &ir.Const{Op: ir.OpI32Const, I64: 0}),
		&ir.Block{Name: "$fs.break", Body: &ir.Seq{Stmts: []ir.Stmt{
			&ir.Loop{Name: "$fs.loop", Body: scanLoop},
		}}},
		&ir.Return{Results: []ir.Expr{empty}},
	}}
	g.mod.Funcs = append(g.mod.Funcs, &ir.Func{
		Name:    fnName,
		Params:  []*ir.Var{tid, idx},
		Results: []ir.Type{strTy},
		Body:    body,
	})
}

// finalizeFieldTypeTab rewrites $go.fieldType.tab from type-id payload to
// dense ReflectTypeAt indices and replaces $go.fieldType.at accordingly.
// Called from CompactReflectTables after the dense type table exists.
func finalizeFieldTypeTab(m *ir.Module) {
	d := m.LookupData(fieldTypeTab)
	f := m.LookupFunc(fieldTypeAtFn)
	if d == nil || f == nil {
		return
	}
	ents := unpackFieldTypeTab(d.Bytes)
	if ents == nil {
		return
	}
	fallback := "$go.type.int"
	if m.LookupGlobal(fallback) == nil {
		fallback = "$go.type.struct{}"
	}
	if m.LookupGlobal(fallback) == nil {
		recs := liveTypeGlobals(m)
		if len(recs) == 0 {
			return
		}
		fallback = recs[0].Name
	}

	useDense := m.LookupFunc("runtime.ReflectTypeAt") != nil && m.LookupGlobal(typeTableGlobal) != nil
	idToGlobal := map[int32]string{}
	denseOf := map[int32]int32{}
	for i, g := range liveTypeGlobals(m) {
		id, ok := typeGlobalID(g)
		if !ok {
			continue
		}
		idToGlobal[id] = g.Name
		denseOf[id] = int32(i)
	}
	if useDense {
		for i := range ents {
			if _, live := idToGlobal[ents[i].id]; !live {
				continue
			}
			for j, fid := range ents[i].fieldIDs {
				di, ok := denseOf[fid]
				if !ok {
					panic(fmt.Sprintf("desc: field type id %d missing for live struct type id %d", fid, ents[i].id))
				}
				ents[i].fieldIDs[j] = di
			}
		}
		d.Bytes = packFieldTypeTab(ents)
		replaceFieldTypeAtDense(m, fallback)
		return
	}
	// No dense table: resolve field type ids via global.get dispatch.
	for _, e := range ents {
		if _, live := idToGlobal[e.id]; !live {
			continue
		}
		for _, fid := range e.fieldIDs {
			if idToGlobal[fid] == "" {
				panic(fmt.Sprintf("desc: field type id %d missing for live struct type id %d", fid, e.id))
			}
		}
	}
	replaceFieldTypeAtDispatch(m, ents, idToGlobal, fallback)
}

func replaceFieldTypeAtDense(m *ir.Module, fallback string) {
	(&gen{mod: m}).emitTypeNameLoad32()
	bytesTy := &ir.Ref{Named: "$go.bytes"}
	typeTy := &ir.Ref{Named: "$go.type"}
	typeTyNull := &ir.Ref{Null: true, Named: "$go.type"}
	fb := &ir.Instr{Op: ir.OpGlobalGet, Global: fallback}
	tid := &ir.Var{Name: "tid", Typ: ir.TypeI32}
	idx := &ir.Var{Name: "i", Typ: ir.TypeI32}
	blob := &ir.Var{Name: "blob", Typ: bytesTy}
	off := &ir.Var{Name: "off", Typ: ir.TypeI32}
	nEnt := &ir.Var{Name: "nEnt", Typ: ir.TypeI32}
	j := &ir.Var{Name: "j", Typ: ir.TypeI32}
	rid := &ir.Var{Name: "rid", Typ: ir.TypeI32}
	nf := &ir.Var{Name: "nf", Typ: ir.TypeI32}
	dense := &ir.Var{Name: "dense", Typ: ir.TypeI32}
	got := &ir.Var{Name: "got", Typ: typeTyNull}
	use := func(v *ir.Var) ir.Expr { return &ir.Name{Raw: v.Name, Var: v} }
	loadU32 := func(at ir.Expr) ir.Expr {
		return &ir.Instr{Op: ir.OpCall, Func: typeNameLoad32, Args: []ir.Expr{use(blob), at}}
	}
	returnGot := []ir.Stmt{
		&ir.If{
			Cond: &ir.Instr{Op: ir.OpRefIsNull, Args: []ir.Expr{use(got)}},
			Then: &ir.Seq{Stmts: []ir.Stmt{&ir.Return{Results: []ir.Expr{fb}}}},
			Else: &ir.Seq{Stmts: []ir.Stmt{&ir.Return{Results: []ir.Expr{
				&ir.Instr{Op: ir.OpRefAsNonNull, Args: []ir.Expr{use(got)}},
			}}}},
		},
	}
	scanLoop := &ir.Seq{Stmts: []ir.Stmt{
		&ir.Br{Label: "$ft.break", Cond: &ir.Instr{Op: ir.OpI32GeU, Args: []ir.Expr{use(j), use(nEnt)}}},
		assignVar(rid, loadU32(use(off))),
		assignVar(off, &ir.Instr{Op: ir.OpI32Add, Args: []ir.Expr{use(off), &ir.Const{Op: ir.OpI32Const, I64: 4}}}),
		assignVar(nf, loadU32(use(off))),
		assignVar(off, &ir.Instr{Op: ir.OpI32Add, Args: []ir.Expr{use(off), &ir.Const{Op: ir.OpI32Const, I64: 4}}}),
		&ir.If{
			Cond: &ir.Instr{Op: ir.OpI32Eq, Args: []ir.Expr{use(rid), use(tid)}},
			Then: &ir.Seq{Stmts: append([]ir.Stmt{
				&ir.If{
					Cond: &ir.Instr{Op: ir.OpI32GeU, Args: []ir.Expr{use(idx), use(nf)}},
					Then: &ir.Seq{Stmts: []ir.Stmt{&ir.Return{Results: []ir.Expr{fb}}}},
				},
				assignVar(dense, loadU32(&ir.Instr{Op: ir.OpI32Add, Args: []ir.Expr{
					use(off),
					&ir.Instr{Op: ir.OpI32Mul, Args: []ir.Expr{use(idx), &ir.Const{Op: ir.OpI32Const, I64: 4}}},
				}})),
				&ir.If{
					Cond: &ir.Instr{Op: ir.OpI32Eq, Args: []ir.Expr{use(dense), &ir.Const{Op: ir.OpI32Const, I64: -1}}},
					Then: &ir.Seq{Stmts: []ir.Stmt{&ir.Return{Results: []ir.Expr{fb}}}},
				},
				assignVar(got, &ir.Instr{
					Op:   ir.OpCall,
					Func: "runtime.ReflectTypeAt",
					Type: typeTyNull,
					Args: []ir.Expr{use(dense)},
				}),
			}, returnGot...)},
		},
		assignVar(off, &ir.Instr{Op: ir.OpI32Add, Args: []ir.Expr{
			use(off),
			&ir.Instr{Op: ir.OpI32Mul, Args: []ir.Expr{use(nf), &ir.Const{Op: ir.OpI32Const, I64: 4}}},
		}}),
		assignVar(j, &ir.Instr{Op: ir.OpI32Add, Args: []ir.Expr{use(j), &ir.Const{Op: ir.OpI32Const, I64: 1}}}),
		&ir.Br{Label: "$ft.loop"},
	}}
	body := &ir.Seq{Stmts: []ir.Stmt{
		&ir.VarDef{Var: blob}, &ir.VarDef{Var: off}, &ir.VarDef{Var: nEnt},
		&ir.VarDef{Var: j}, &ir.VarDef{Var: rid}, &ir.VarDef{Var: nf},
		&ir.VarDef{Var: dense}, &ir.VarDef{Var: got},
		assignVar(blob, &ir.Instr{Op: ir.OpArrayNewData, Type: bytesTy, Data: fieldTypeTab}),
		assignVar(nEnt, loadU32(&ir.Const{Op: ir.OpI32Const, I64: 0})),
		assignVar(off, &ir.Const{Op: ir.OpI32Const, I64: 4}),
		assignVar(j, &ir.Const{Op: ir.OpI32Const, I64: 0}),
		&ir.Block{Name: "$ft.break", Body: &ir.Seq{Stmts: []ir.Stmt{
			&ir.Loop{Name: "$ft.loop", Body: scanLoop},
		}}},
		&ir.Return{Results: []ir.Expr{fb}},
	}}
	replaceFuncBody(m, fieldTypeAtFn, []*ir.Var{tid, idx}, []ir.Type{typeTy}, body)
}

func replaceFieldTypeAtDispatch(m *ir.Module, ents []fieldTypeEntry, idToGlobal map[int32]string, fallback string) {
	(&gen{mod: m}).emitTypeNameLoad32()
	bytesTy := &ir.Ref{Named: "$go.bytes"}
	typeTy := &ir.Ref{Named: "$go.type"}
	fb := &ir.Instr{Op: ir.OpGlobalGet, Global: fallback}
	tid := &ir.Var{Name: "tid", Typ: ir.TypeI32}
	idx := &ir.Var{Name: "i", Typ: ir.TypeI32}
	blob := &ir.Var{Name: "blob", Typ: bytesTy}
	off := &ir.Var{Name: "off", Typ: ir.TypeI32}
	nEnt := &ir.Var{Name: "nEnt", Typ: ir.TypeI32}
	j := &ir.Var{Name: "j", Typ: ir.TypeI32}
	rid := &ir.Var{Name: "rid", Typ: ir.TypeI32}
	nf := &ir.Var{Name: "nf", Typ: ir.TypeI32}
	fid := &ir.Var{Name: "fid", Typ: ir.TypeI32}
	use := func(v *ir.Var) ir.Expr { return &ir.Name{Raw: v.Name, Var: v} }
	loadU32 := func(at ir.Expr) ir.Expr {
		return &ir.Instr{Op: ir.OpCall, Func: typeNameLoad32, Args: []ir.Expr{use(blob), at}}
	}
	ids := make([]int32, 0, len(idToGlobal))
	for id := range idToGlobal {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	dispatch := buildIDDispatch(fid, ids, func(id int32) ir.Stmt {
		gname := idToGlobal[id]
		if gname == "" {
			return &ir.Return{Results: []ir.Expr{fb}}
		}
		return &ir.Return{Results: []ir.Expr{&ir.Instr{Op: ir.OpGlobalGet, Global: gname}}}
	}, &ir.Return{Results: []ir.Expr{fb}})
	_ = ents // table still holds type ids
	scanLoop := &ir.Seq{Stmts: []ir.Stmt{
		&ir.Br{Label: "$ft.break", Cond: &ir.Instr{Op: ir.OpI32GeU, Args: []ir.Expr{use(j), use(nEnt)}}},
		assignVar(rid, loadU32(use(off))),
		assignVar(off, &ir.Instr{Op: ir.OpI32Add, Args: []ir.Expr{use(off), &ir.Const{Op: ir.OpI32Const, I64: 4}}}),
		assignVar(nf, loadU32(use(off))),
		assignVar(off, &ir.Instr{Op: ir.OpI32Add, Args: []ir.Expr{use(off), &ir.Const{Op: ir.OpI32Const, I64: 4}}}),
		&ir.If{
			Cond: &ir.Instr{Op: ir.OpI32Eq, Args: []ir.Expr{use(rid), use(tid)}},
			Then: &ir.Seq{Stmts: []ir.Stmt{
				&ir.If{
					Cond: &ir.Instr{Op: ir.OpI32GeU, Args: []ir.Expr{use(idx), use(nf)}},
					Then: &ir.Seq{Stmts: []ir.Stmt{&ir.Return{Results: []ir.Expr{fb}}}},
				},
				assignVar(fid, loadU32(&ir.Instr{Op: ir.OpI32Add, Args: []ir.Expr{
					use(off),
					&ir.Instr{Op: ir.OpI32Mul, Args: []ir.Expr{use(idx), &ir.Const{Op: ir.OpI32Const, I64: 4}}},
				}})),
				dispatch,
			}},
		},
		assignVar(off, &ir.Instr{Op: ir.OpI32Add, Args: []ir.Expr{
			use(off),
			&ir.Instr{Op: ir.OpI32Mul, Args: []ir.Expr{use(nf), &ir.Const{Op: ir.OpI32Const, I64: 4}}},
		}}),
		assignVar(j, &ir.Instr{Op: ir.OpI32Add, Args: []ir.Expr{use(j), &ir.Const{Op: ir.OpI32Const, I64: 1}}}),
		&ir.Br{Label: "$ft.loop"},
	}}
	body := &ir.Seq{Stmts: []ir.Stmt{
		&ir.VarDef{Var: blob}, &ir.VarDef{Var: off}, &ir.VarDef{Var: nEnt},
		&ir.VarDef{Var: j}, &ir.VarDef{Var: rid}, &ir.VarDef{Var: nf}, &ir.VarDef{Var: fid},
		assignVar(blob, &ir.Instr{Op: ir.OpArrayNewData, Type: bytesTy, Data: fieldTypeTab}),
		assignVar(nEnt, loadU32(&ir.Const{Op: ir.OpI32Const, I64: 0})),
		assignVar(off, &ir.Const{Op: ir.OpI32Const, I64: 4}),
		assignVar(j, &ir.Const{Op: ir.OpI32Const, I64: 0}),
		&ir.Block{Name: "$ft.break", Body: &ir.Seq{Stmts: []ir.Stmt{
			&ir.Loop{Name: "$ft.loop", Body: scanLoop},
		}}},
		&ir.Return{Results: []ir.Expr{fb}},
	}}
	replaceFuncBody(m, fieldTypeAtFn, []*ir.Var{tid, idx}, []ir.Type{typeTy}, body)
}

// PruneDeadFieldMetaTables drops table rows whose type descriptor is gone.
func PruneDeadFieldMetaTables(m *ir.Module) {
	if m == nil {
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
	if d := m.LookupData(fieldNameTab); d != nil {
		ents := unpackFieldStringTab(d.Bytes)
		kept := ents[:0]
		for _, e := range ents {
			if live[e.id] {
				kept = append(kept, e)
			}
		}
		d.Bytes = packFieldStringTab(kept)
	}
	if d := m.LookupData(fieldTagTab); d != nil {
		ents := unpackFieldStringTab(d.Bytes)
		kept := ents[:0]
		for _, e := range ents {
			if live[e.id] {
				kept = append(kept, e)
			}
		}
		d.Bytes = packFieldStringTab(kept)
	}
	if d := m.LookupData(fieldTypeTab); d != nil {
		// Only rewrite if this is the type-id table (Populate format).
		// Legacy dense-index tables from packFieldTypeStubs are left alone
		// when `$go.fieldType.shared` still owns them; unpack failure → skip.
		ents := unpackFieldTypeTab(d.Bytes)
		if ents == nil && len(d.Bytes) > 0 {
			return
		}
		kept := ents[:0]
		for _, e := range ents {
			if live[e.id] {
				kept = append(kept, e)
			}
		}
		d.Bytes = packFieldTypeTab(kept)
	}
}
