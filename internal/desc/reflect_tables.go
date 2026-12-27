package desc

import (
	"sort"
	"strings"

	"github.com/achille-roussel/wasmgc-go/internal/ir"
)

const (
	typeArrName     = "$go.typeArr"
	typeTableGlobal = "$go.typeTable"
	typeTableInit   = "$go.initTypeTable"
	ptrToGlobal     = "$go.ptrToTable"
	ptrToInit       = "$go.initPtrToTable"
)

// CompactReflectTables rebuilds ReflectTypeAt and ReflectPointerTo as dense
// array lookups after Instantiated-arm pruning (Round 10). Replaces giant
// br_table bodies with bounds-check + array.get.
// Field-type packing depends on the dense ReflectTypeAt rewrite; skip it when
// that rewrite was aborted (no entry hook / too few types).
func CompactReflectTables(m *ir.Module) {
	if m == nil {
		return
	}
	typeAtOK := compactReflectTypeAt(m)
	compactReflectPointerTo(m)
	// Field-name/tag tables are already installed during Populate.
	// Field-type tables need ReflectTypeAt densification when available,
	// otherwise a global.get dispatch fallback.
	packFieldMetaTables(m)
	_ = typeAtOK
}

func ensureTypeArr(m *ir.Module) {
	if m.LookupType(typeArrName) != nil {
		return
	}
	m.InternType(&ir.TypeDef{
		Name:    typeArrName,
		Kind:    ir.TypeArray,
		Elem:    &ir.Ref{Null: true, Named: "$go.type"},
		ElemMut: true,
	})
}

func findEntryFunc(m *ir.Module) *ir.Func {
	for _, f := range m.Funcs {
		if f == nil || f.Body == nil {
			continue
		}
		if f.Name == "main.run" || f.Export == "run" {
			return f
		}
	}
	return nil
}

// hookInitBeforeEntry prepends a call to initName in the program entry
// (main.run / Export=="run"). Returns false when no entry function exists so
// callers can abort rewrites that would leave table globals permanently null.
func hookInitBeforeEntry(m *ir.Module, initName string) bool {
	entry := findEntryFunc(m)
	if entry == nil {
		return false
	}
	seq, ok := entry.Body.(*ir.Seq)
	if !ok {
		seq = &ir.Seq{Stmts: []ir.Stmt{entry.Body}}
		entry.Body = seq
	}
	for _, st := range seq.Stmts {
		es, ok := st.(*ir.ExprStmt)
		if !ok {
			continue
		}
		in, ok := es.X.(*ir.Instr)
		if ok && in.Op == ir.OpCall && in.Func == initName {
			return true
		}
	}
	call := &ir.ExprStmt{X: &ir.Instr{Op: ir.OpCall, Func: initName}}
	if len(seq.Stmts) > 0 {
		if es, ok := seq.Stmts[0].(*ir.ExprStmt); ok {
			if in, ok := es.X.(*ir.Instr); ok && in.Op == ir.OpCall && in.Func == "$go.initStrLits" {
				seq.Stmts = append([]ir.Stmt{seq.Stmts[0], call}, seq.Stmts[1:]...)
				return true
			}
		}
	}
	seq.Stmts = append([]ir.Stmt{call}, seq.Stmts...)
	return true
}

func liveTypeGlobals(m *ir.Module) []*ir.Global {
	var out []*ir.Global
	for _, g := range m.Globals {
		if g == nil || !strings.HasPrefix(g.Name, "$go.type.") {
			continue
		}
		out = append(out, g)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

func replaceFuncBody(m *ir.Module, name string, params []*ir.Var, results []ir.Type, body *ir.Seq) {
	f := m.LookupFunc(name)
	if f == nil {
		return
	}
	f.Params = params
	f.Results = results
	f.Body = body
	f.Locals = nil
}

func assignVar(v *ir.Var, rhs ir.Expr) *ir.Assign {
	return &ir.Assign{Lhs: []ir.Dest{{Name: v.Name, Var: v}}, Rhs: rhs}
}

// compactReflectTypeAt rewrites ReflectTypeAt to a dense array lookup.
// Returns true only when the dense rewrite (and its entry init hook) succeeded;
// callers use that to gate packFieldTypeStubs, which indexes via ReflectTypeAt.
func compactReflectTypeAt(m *ir.Module) bool {
	atName := "runtime.ReflectTypeAt"
	f := m.LookupFunc(atName)
	if f == nil || f.Body == nil {
		return false
	}
	if m.LookupFunc("runtime.ReflectTypeCount") == nil {
		return false
	}
	recs := liveTypeGlobals(m)
	n := len(recs)
	typeTy := &ir.Ref{Null: true, Named: "$go.type"}
	nullT := &ir.Instr{Op: ir.OpRefNull, Type: typeTy}
	iV := &ir.Var{Name: "i", Typ: ir.TypeI32}

	if n == 0 {
		replaceFuncBody(m, atName, []*ir.Var{iV}, []ir.Type{typeTy}, &ir.Seq{Stmts: []ir.Stmt{
			&ir.Return{Results: []ir.Expr{nullT}},
		}})
		replaceFuncBody(m, "runtime.ReflectTypeCount", nil, []ir.Type{ir.TypeI32}, &ir.Seq{Stmts: []ir.Stmt{
			&ir.Return{Results: []ir.Expr{&ir.Const{Op: ir.OpI32Const, I64: 0}}},
		}})
		return false
	}
	if n < 8 {
		return false
	}
	// Require an entry function before installing a null-initialized table
	// that ReflectTypeAt would otherwise read forever.
	if findEntryFunc(m) == nil {
		return false
	}

	ensureTypeArr(m)
	arrTy := &ir.Ref{Named: typeArrName}
	tableTy := &ir.Ref{Null: true, Named: typeArrName}

	if m.LookupGlobal(typeTableGlobal) == nil {
		m.Globals = append(m.Globals, &ir.Global{
			Name: typeTableGlobal,
			Typ:  tableTy,
			Mut:  true,
			Init: &ir.Instr{Op: ir.OpRefNull, Type: tableTy},
		})
	}

	elems := make([]ir.Expr, n)
	for i, g := range recs {
		elems[i] = &ir.Instr{Op: ir.OpGlobalGet, Global: g.Name}
	}
	initBody := []ir.Stmt{
		&ir.ExprStmt{X: &ir.Instr{
			Op:     ir.OpGlobalSet,
			Global: typeTableGlobal,
			Args: []ir.Expr{&ir.Instr{
				Op:   ir.OpArrayNewFixed,
				Type: arrTy,
				Args: elems,
			}},
		}},
		&ir.Return{},
	}
	if existing := m.LookupFunc(typeTableInit); existing != nil {
		existing.Body = &ir.Seq{Stmts: initBody}
		existing.Params = nil
		existing.Results = nil
		existing.Locals = nil
	} else {
		m.Funcs = append(m.Funcs, &ir.Func{
			Name: typeTableInit,
			Body: &ir.Seq{Stmts: initBody},
		})
	}
	if !hookInitBeforeEntry(m, typeTableInit) {
		// No entry to run init — leave ReflectTypeAt as the original body so
		// $go.typeTable is never relied upon while permanently null.
		return false
	}

	replaceFuncBody(m, "runtime.ReflectTypeCount", nil, []ir.Type{ir.TypeI32}, &ir.Seq{Stmts: []ir.Stmt{
		&ir.Return{Results: []ir.Expr{&ir.Const{Op: ir.OpI32Const, I64: int64(n)}}},
	}})

	tab := &ir.Var{Name: "tab", Typ: tableTy}
	body := &ir.Seq{Stmts: []ir.Stmt{
		&ir.VarDef{Var: tab},
		&ir.If{
			Cond: &ir.Instr{Op: ir.OpI32GeU, Args: []ir.Expr{
				&ir.Name{Raw: "i", Var: iV},
				&ir.Const{Op: ir.OpI32Const, I64: int64(n)},
			}},
			Then: &ir.Seq{Stmts: []ir.Stmt{&ir.Return{Results: []ir.Expr{nullT}}}},
		},
		assignVar(tab, &ir.Instr{Op: ir.OpGlobalGet, Global: typeTableGlobal, Type: tableTy}),
		&ir.If{
			Cond: &ir.Instr{Op: ir.OpRefIsNull, Args: []ir.Expr{&ir.Name{Raw: "tab", Var: tab}}},
			Then: &ir.Seq{Stmts: []ir.Stmt{&ir.Return{Results: []ir.Expr{nullT}}}},
		},
		&ir.Return{Results: []ir.Expr{&ir.Instr{
			Op:   ir.OpArrayGet,
			Type: arrTy,
			Args: []ir.Expr{
				&ir.Instr{Op: ir.OpRefAsNonNull, Args: []ir.Expr{&ir.Name{Raw: "tab", Var: tab}}},
				&ir.Name{Raw: "i", Var: iV},
			},
		}}},
	}}
	replaceFuncBody(m, atName, []*ir.Var{iV}, []ir.Type{typeTy}, body)
	return true
}

type ptrArm struct {
	id     int32
	global string
}

func compactReflectPointerTo(m *ir.Module) {
	name := "runtime.ReflectPointerTo"
	f := m.LookupFunc(name)
	if f == nil || f.Body == nil {
		return
	}
	arms := pointerToArmsFromModule(m)
	if len(arms) < 8 {
		return
	}
	if findEntryFunc(m) == nil {
		return
	}
	maxID := int32(0)
	for _, a := range arms {
		if a.id > maxID {
			maxID = a.id
		}
	}
	ensureTypeArr(m)
	arrTy := &ir.Ref{Named: typeArrName}
	tableTy := &ir.Ref{Null: true, Named: typeArrName}
	if m.LookupGlobal(ptrToGlobal) == nil {
		m.Globals = append(m.Globals, &ir.Global{
			Name: ptrToGlobal,
			Typ:  tableTy,
			Mut:  true,
			Init: &ir.Instr{Op: ir.OpRefNull, Type: tableTy},
		})
	}

	size := int(maxID) + 1
	arrV := &ir.Var{Name: "arr", Typ: &ir.Ref{Named: typeArrName}}
	initStmts := []ir.Stmt{
		&ir.VarDef{Var: arrV},
		assignVar(arrV, &ir.Instr{
			Op:   ir.OpArrayNewDefault,
			Type: arrTy,
			Args: []ir.Expr{&ir.Const{Op: ir.OpI32Const, I64: int64(size)}},
		}),
	}
	sort.Slice(arms, func(i, j int) bool { return arms[i].id < arms[j].id })
	for _, a := range arms {
		initStmts = append(initStmts, &ir.ExprStmt{X: &ir.Instr{
			Op:   ir.OpArraySet,
			Type: arrTy,
			Args: []ir.Expr{
				&ir.Name{Raw: "arr", Var: arrV},
				&ir.Const{Op: ir.OpI32Const, I64: int64(a.id)},
				&ir.Instr{Op: ir.OpGlobalGet, Global: a.global},
			},
		}})
	}
	initStmts = append(initStmts,
		&ir.ExprStmt{X: &ir.Instr{
			Op:     ir.OpGlobalSet,
			Global: ptrToGlobal,
			Args:   []ir.Expr{&ir.Name{Raw: "arr", Var: arrV}},
		}},
		&ir.Return{},
	)
	if existing := m.LookupFunc(ptrToInit); existing != nil {
		existing.Body = &ir.Seq{Stmts: initStmts}
		existing.Params = nil
		existing.Results = nil
		existing.Locals = nil
	} else {
		m.Funcs = append(m.Funcs, &ir.Func{
			Name: ptrToInit,
			Body: &ir.Seq{Stmts: initStmts},
		})
	}
	if !hookInitBeforeEntry(m, ptrToInit) {
		// No entry to run init — leave ReflectPointerTo as the original body.
		return
	}

	typeTy := &ir.Ref{Null: true, Named: "$go.type"}
	t := &ir.Var{Name: "t", Typ: typeTy}
	nullT := &ir.Instr{Op: ir.OpRefNull, Type: typeTy}
	idV := &ir.Var{Name: "id", Typ: ir.TypeI32}
	tab := &ir.Var{Name: "tab", Typ: tableTy}
	body := &ir.Seq{Stmts: []ir.Stmt{
		&ir.VarDef{Var: idV}, &ir.VarDef{Var: tab},
		&ir.If{
			Cond: &ir.Instr{Op: ir.OpRefIsNull, Args: []ir.Expr{&ir.Name{Raw: "t", Var: t}}},
			Then: &ir.Seq{Stmts: []ir.Stmt{&ir.Return{Results: []ir.Expr{nullT}}}},
		},
		assignVar(idV, &ir.Instr{
			Op: ir.OpStructGet, Type: &ir.Ref{Named: "$go.type"}, Field: "id",
			Args: []ir.Expr{&ir.Name{Raw: "t", Var: t}},
		}),
		&ir.If{
			Cond: &ir.Instr{Op: ir.OpI32GeU, Args: []ir.Expr{
				&ir.Name{Raw: "id", Var: idV},
				&ir.Const{Op: ir.OpI32Const, I64: int64(size)},
			}},
			Then: &ir.Seq{Stmts: []ir.Stmt{&ir.Return{Results: []ir.Expr{nullT}}}},
		},
		assignVar(tab, &ir.Instr{Op: ir.OpGlobalGet, Global: ptrToGlobal, Type: tableTy}),
		&ir.If{
			Cond: &ir.Instr{Op: ir.OpRefIsNull, Args: []ir.Expr{&ir.Name{Raw: "tab", Var: tab}}},
			Then: &ir.Seq{Stmts: []ir.Stmt{&ir.Return{Results: []ir.Expr{nullT}}}},
		},
		&ir.Return{Results: []ir.Expr{&ir.Instr{
			Op:   ir.OpArrayGet,
			Type: arrTy,
			Args: []ir.Expr{
				&ir.Instr{Op: ir.OpRefAsNonNull, Args: []ir.Expr{&ir.Name{Raw: "tab", Var: tab}}},
				&ir.Name{Raw: "id", Var: idV},
			},
		}}},
	}}
	replaceFuncBody(m, name, []*ir.Var{t}, []ir.Type{typeTy}, body)
}

func pointerToArmsFromModule(m *ir.Module) []ptrArm {
	byName := map[string]*ir.Global{}
	for _, g := range m.Globals {
		if g != nil && strings.HasPrefix(g.Name, "$go.type.") {
			byName[g.Name] = g
		}
	}
	var arms []ptrArm
	seen := map[int32]bool{}
	for name, g := range byName {
		key := strings.TrimPrefix(name, "$go.type.")
		ptrName := "$go.type.*" + key
		pg := byName[ptrName]
		if pg == nil {
			continue
		}
		id, ok := typeGlobalID(g)
		if !ok || id < 0 || seen[id] {
			continue
		}
		seen[id] = true
		arms = append(arms, ptrArm{id: id, global: pg.Name})
	}
	sort.Slice(arms, func(i, j int) bool {
		if arms[i].id != arms[j].id {
			return arms[i].id < arms[j].id
		}
		return arms[i].global < arms[j].global
	})
	return arms
}

// packFieldMetaTables used to collapse per-type $go.fieldType.* if-chains.
// Field metadata is now emitted as type-id tables during Populate
// ($go.fieldType.tab / $go.fieldName.tab / $go.fieldTag.tab); only legacy
// stub funcs (if any remain) are packed here.
func packFieldMetaTables(m *ir.Module) {
	packFieldTypeStubs(m)
	// Drop rows for descriptors DCE already removed so finalize only
	// resolves field types of structs that are still live.
	PruneDeadFieldMetaTables(m)
	finalizeFieldTypeTab(m)
	PruneDeadFieldMetaTables(m)
}

const fieldTypeShared = "$go.fieldType.shared"
const fieldTypeTab = "$go.fieldType.tab"

func packFieldTypeStubs(m *ir.Module) {
	// Populate already installed type-id tables + $go.fieldType.at.
	if m.LookupFunc(fieldTypeAtFn) != nil {
		return
	}
	// Shared walker resolves field types via ReflectTypeAt dense indices.
	// Requires the compacted array-backed ReflectTypeAt (gated by caller).
	if m.LookupFunc("runtime.ReflectTypeAt") == nil || m.LookupGlobal(typeTableGlobal) == nil {
		return
	}
	type entry struct {
		fnName       string
		typeID       int32
		fieldGlobals []string
	}
	var entries []entry
	typeBySanitized := map[string]*ir.Global{}
	for _, g := range m.Globals {
		if g == nil || !strings.HasPrefix(g.Name, "$go.type.") {
			continue
		}
		key := strings.TrimPrefix(g.Name, "$go.type.")
		typeBySanitized[Sanitize(key)] = g
	}
	for _, f := range m.Funcs {
		if f == nil || f.Body == nil || !strings.HasPrefix(f.Name, "$go.fieldType.") {
			continue
		}
		if f.Name == fieldTypeShared {
			continue
		}
		suf := strings.TrimPrefix(f.Name, "$go.fieldType.")
		tg := typeBySanitized[suf]
		if tg == nil {
			continue
		}
		id, ok := typeGlobalID(tg)
		if !ok || id < 0 {
			continue
		}
		globals := extractFieldTypeGlobalsFromFunc(f)
		if len(globals) < 2 {
			continue // tiny if-chains not worth packing
		}
		entries = append(entries, entry{fnName: f.Name, typeID: id, fieldGlobals: globals})
	}
	if len(entries) < 2 {
		return
	}
	sort.Slice(entries, func(i, j int) bool {
		if entries[i].typeID != entries[j].typeID {
			return entries[i].typeID < entries[j].typeID
		}
		return entries[i].fnName < entries[j].fnName
	})

	denseIdx := map[string]int32{}
	for i, g := range liveTypeGlobals(m) {
		denseIdx[g.Name] = int32(i)
	}

	var blob []byte
	putU32 := func(v uint32) {
		blob = append(blob, byte(v), byte(v>>8), byte(v>>16), byte(v>>24))
	}
	putU32(uint32(len(entries)))
	for _, e := range entries {
		putU32(uint32(e.typeID))
		putU32(uint32(len(e.fieldGlobals)))
		for _, gname := range e.fieldGlobals {
			di, ok := denseIdx[gname]
			if !ok {
				putU32(0xffffffff)
				continue
			}
			putU32(uint32(di))
		}
	}
	if d := m.LookupData(fieldTypeTab); d != nil {
		d.Bytes = blob
	} else {
		m.Data = append(m.Data, &ir.Data{Name: fieldTypeTab, Bytes: blob})
	}
	emitSharedFieldTypeFunc(m)
	for _, e := range entries {
		f := m.LookupFunc(e.fnName)
		if f == nil {
			continue
		}
		idx := &ir.Var{Name: "i", Typ: ir.TypeI32}
		if len(f.Params) > 0 {
			idx = f.Params[0]
		}
		f.Results = []ir.Type{&ir.Ref{Named: "$go.type"}}
		f.Body = &ir.Seq{Stmts: []ir.Stmt{
			&ir.Return{Results: []ir.Expr{&ir.Instr{
				Op:   ir.OpCall,
				Func: fieldTypeShared,
				Type: &ir.Ref{Named: "$go.type"},
				Args: []ir.Expr{
					&ir.Const{Op: ir.OpI32Const, I64: int64(e.typeID)},
					&ir.Name{Raw: idx.Name, Var: idx},
				},
			}}},
		}}
		f.Locals = nil
	}
}

func emitSharedFieldTypeFunc(m *ir.Module) {
	if m.LookupFunc(fieldTypeShared) != nil {
		return
	}
	// Per-type $go.fieldType.* return non-null ref $go.type (fallback was the
	// owning struct's descriptor). Shared helper must match that result type.
	bytesTy := &ir.Ref{Named: "$go.bytes"}
	typeTy := &ir.Ref{Named: "$go.type"}
	typeTyNull := &ir.Ref{Null: true, Named: "$go.type"}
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
	(&gen{mod: m}).emitTypeNameLoad32()

	returnGotOrFB := func() []ir.Stmt {
		return []ir.Stmt{
			&ir.If{
				Cond: &ir.Instr{Op: ir.OpRefIsNull, Args: []ir.Expr{use(got)}},
				Then: &ir.Seq{Stmts: []ir.Stmt{&ir.Return{Results: []ir.Expr{fb}}}},
				Else: &ir.Seq{Stmts: []ir.Stmt{&ir.Return{Results: []ir.Expr{
					&ir.Instr{Op: ir.OpRefAsNonNull, Args: []ir.Expr{use(got)}},
				}}}},
			},
		}
	}

	scanLoop := &ir.Seq{Stmts: []ir.Stmt{
		&ir.Br{Label: "$ft.scan.break", Cond: &ir.Instr{Op: ir.OpI32GeU, Args: []ir.Expr{use(j), use(nEnt)}}},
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
			}, returnGotOrFB()...)},
		},
		assignVar(off, &ir.Instr{Op: ir.OpI32Add, Args: []ir.Expr{
			use(off),
			&ir.Instr{Op: ir.OpI32Mul, Args: []ir.Expr{use(nf), &ir.Const{Op: ir.OpI32Const, I64: 4}}},
		}}),
		assignVar(j, &ir.Instr{Op: ir.OpI32Add, Args: []ir.Expr{use(j), &ir.Const{Op: ir.OpI32Const, I64: 1}}}),
		&ir.Br{Label: "$ft.scan.loop"},
	}}

	body := &ir.Seq{Stmts: []ir.Stmt{
		&ir.VarDef{Var: blob}, &ir.VarDef{Var: off}, &ir.VarDef{Var: nEnt},
		&ir.VarDef{Var: j}, &ir.VarDef{Var: rid}, &ir.VarDef{Var: nf},
		&ir.VarDef{Var: dense}, &ir.VarDef{Var: got},
		assignVar(blob, &ir.Instr{Op: ir.OpArrayNewData, Type: bytesTy, Data: fieldTypeTab}),
		assignVar(nEnt, loadU32(&ir.Const{Op: ir.OpI32Const, I64: 0})),
		assignVar(off, &ir.Const{Op: ir.OpI32Const, I64: 4}),
		assignVar(j, &ir.Const{Op: ir.OpI32Const, I64: 0}),
		&ir.Block{Name: "$ft.scan.break", Body: &ir.Seq{Stmts: []ir.Stmt{
			&ir.Loop{Name: "$ft.scan.loop", Body: scanLoop},
		}}},
		&ir.Return{Results: []ir.Expr{fb}},
	}}
	m.Funcs = append(m.Funcs, &ir.Func{
		Name:    fieldTypeShared,
		Params:  []*ir.Var{tid, idx},
		Results: []ir.Type{typeTy},
		Body:    body,
	})
}

func extractFieldTypeGlobalsFromFunc(f *ir.Func) []string {
	if f == nil || f.Body == nil {
		return nil
	}
	type pair struct {
		idx    int64
		global string
	}
	var pairs []pair
	var walk func(ir.Region)
	walk = func(r ir.Region) {
		if r == nil {
			return
		}
		switch s := r.(type) {
		case *ir.Seq:
			for _, st := range s.Stmts {
				if reg, ok := st.(ir.Region); ok {
					walk(reg)
				}
			}
		case *ir.If:
			var idx int64 = -1
			if in, ok := s.Cond.(*ir.Instr); ok && in.Op == ir.OpI32Eq && len(in.Args) == 2 {
				if c, ok := in.Args[1].(*ir.Const); ok {
					idx = c.I64
				}
			}
			if idx >= 0 {
				if g, ok := globalFromReturn(s.Then); ok {
					pairs = append(pairs, pair{idx: idx, global: g})
				}
			}
			walk(s.Then)
			walk(s.Else)
		case *ir.Block:
			walk(s.Body)
		case *ir.Loop:
			walk(s.Body)
		}
	}
	walk(f.Body)
	if len(pairs) == 0 {
		return nil
	}
	sort.Slice(pairs, func(i, j int) bool { return pairs[i].idx < pairs[j].idx })
	out := make([]string, int(pairs[len(pairs)-1].idx)+1)
	for _, p := range pairs {
		out[p.idx] = p.global
	}
	return out
}

func globalFromReturn(r ir.Region) (string, bool) {
	seq, ok := r.(*ir.Seq)
	if !ok || len(seq.Stmts) == 0 {
		return "", false
	}
	ret, ok := seq.Stmts[0].(*ir.Return)
	if !ok || len(ret.Results) != 1 {
		return "", false
	}
	in, ok := ret.Results[0].(*ir.Instr)
	if !ok || in.Op != ir.OpGlobalGet {
		return "", false
	}
	return in.Global, true
}
