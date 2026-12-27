package desc

import (
	"fmt"
	"go/types"
	"strings"

	"github.com/achille-roussel/wasmgc-go/internal/ir"
)

func isJSValueType(t types.Type) bool {
	if t == nil {
		return false
	}
	t = types.Unalias(t)
	n, ok := t.(*types.Named)
	return ok && n.Obj() != nil && n.Obj().Pkg() != nil &&
		n.Obj().Pkg().Path() == "syscall/js" && n.Obj().Name() == "Value"
}

// isJSFuncType reports syscall/js.Func (struct embedding externref Value).
func isJSFuncType(t types.Type) bool {
	if t == nil {
		return false
	}
	t = types.Unalias(t)
	n, ok := t.(*types.Named)
	return ok && n.Obj() != nil && n.Obj().Pkg() != nil &&
		n.Obj().Pkg().Path() == "syscall/js" && n.Obj().Name() == "Func"
}

// containsJSExtern reports types that embed or are js.Value/Func. They cannot
// participate in anyref itabs / Stringer wrappers (externref hierarchy).
func containsJSExtern(t types.Type) bool {
	if t == nil {
		return false
	}
	t = types.Unalias(t)
	if isJSValueType(t) || isJSFuncType(t) {
		return true
	}
	if n, ok := t.(*types.Named); ok {
		t = n.Underlying()
	}
	if st, ok := t.(*types.Struct); ok {
		for i := 0; i < st.NumFields(); i++ {
			if containsJSExtern(st.Field(i).Type()) {
				return true
			}
		}
	}
	return false
}

// Kind-specific $extra shapes (docs/design/03, 05). Interned only when a
// reachable type needs them so empty_main / println type sections stay small.

func (g *gen) ensureExtraShapes() {
	anyT := &ir.Ref{Null: true, Heap: ir.HeapAny}
	g.mod.InternType(&ir.TypeDef{
		Name:    "$go.fn.getField",
		Kind:    ir.TypeFunc,
		Params:  []ir.Type{anyT, ir.TypeI32},
		Results: []ir.Type{anyT},
	})
	g.mod.InternType(&ir.TypeDef{
		Name:   "$go.fn.setField",
		Kind:   ir.TypeFunc,
		Params: []ir.Type{anyT, ir.TypeI32, anyT},
	})
	if g.needsAddrField() {
		g.mod.InternType(&ir.TypeDef{
			Name:    "$go.fn.addrField",
			Kind:    ir.TypeFunc,
			Params:  []ir.Type{anyT, ir.TypeI32},
			Results: []ir.Type{anyT},
		})
	}
	g.mod.InternType(&ir.TypeDef{
		Name:    "$go.fn.index",
		Kind:    ir.TypeFunc,
		Params:  []ir.Type{anyT, ir.TypeI32},
		Results: []ir.Type{anyT},
	})
	g.mod.InternType(&ir.TypeDef{
		Name:   "$go.fn.setIndex",
		Kind:   ir.TypeFunc,
		Params: []ir.Type{anyT, ir.TypeI32, anyT},
	})
	g.mod.InternType(&ir.TypeDef{
		Name:    "$go.fn.len",
		Kind:    ir.TypeFunc,
		Params:  []ir.Type{anyT},
		Results: []ir.Type{ir.TypeI32},
	})
	// Cap shares $go.fn.len's signature (any)→i32 so arrays can reuse lenFn.
	// setLen / slice.cap+setLen only when Cap/SetLen are live — keeps
	// println's type section at the 1394 golden (no ReflectCallCap).
	if g.needsSliceCapSetLen() {
		g.mod.InternType(&ir.TypeDef{
			Name:   "$go.fn.setLen",
			Kind:   ir.TypeFunc,
			Params: []ir.Type{anyT, ir.TypeI32},
		})
	}
	// sliceData only when json cycle detection is live (see needsSliceData).
	if g.needsSliceData() {
		g.mod.InternType(&ir.TypeDef{
			Name:    "$go.fn.sliceData",
			Kind:    ir.TypeFunc,
			Params:  []ir.Type{anyT},
			Results: []ir.Type{anyT},
		})
	}
	// fieldType/Name/Tag are funcrefs: Wasm constant initializers forbid
	// array.new_data, and embedding field-type global.gets in type inits
	// creates cycles (A↔*B) that break global ordering. Name/tag stubs are
	// thin loaders into a shared u32-len walker; fieldType stays a compact
	// if-chain (CompactReflectTables packs large ones later).
	g.mod.InternType(&ir.TypeDef{
		Name:    "$go.fn.fieldType",
		Kind:    ir.TypeFunc,
		Params:  []ir.Type{ir.TypeI32},
		Results: []ir.Type{&ir.Ref{Named: "$go.type"}},
	})
	g.mod.InternType(&ir.TypeDef{
		Name:    "$go.fn.fieldName",
		Kind:    ir.TypeFunc,
		Params:  []ir.Type{ir.TypeI32},
		Results: []ir.Type{&ir.Ref{Named: "$go.string"}},
	})
	g.mod.InternType(&ir.TypeDef{
		Name:    "$go.fn.fieldTag",
		Kind:    ir.TypeFunc,
		Params:  []ir.Type{ir.TypeI32},
		Results: []ir.Type{&ir.Ref{Named: "$go.string"}},
	})
	// anonBits: bit i set ⇒ field i is embedded (go/types Var.Embedded).
	// Only when ReflectStructFieldAnonymous is live (json AnonymousFields);
	// omitting the i32 keeps println / empty_main type sections small.
	structExtraFields := []ir.Field{
		{Name: "numField", Type: ir.TypeI32},
	}
	if g.needsAnonBits() {
		structExtraFields = append(structExtraFields, ir.Field{Name: "anonBits", Type: ir.TypeI32})
	}
	structExtraFields = append(structExtraFields,
		ir.Field{Name: "getField", Type: &ir.Ref{Named: "$go.fn.getField"}},
		ir.Field{Name: "setField", Type: &ir.Ref{Named: "$go.fn.setField"}},
	)
	// addrField only when Value.Addr / ReflectCallAddrField is live — keeps
	// fmt float under budget (one ref.func per struct type otherwise).
	if g.needsAddrField() {
		structExtraFields = append(structExtraFields, ir.Field{
			Name: "addrField", Type: &ir.Ref{Named: "$go.fn.addrField"},
		})
	}
	structExtraFields = append(structExtraFields,
		ir.Field{Name: "fieldType", Type: &ir.Ref{Named: "$go.fn.fieldType"}},
		ir.Field{Name: "fieldName", Type: &ir.Ref{Named: "$go.fn.fieldName"}},
		ir.Field{Name: "fieldTag", Type: &ir.Ref{Named: "$go.fn.fieldTag"}},
	)
	// Freeze shape once interned: Populate runs twice, and callsFunc can flip
	// after wrappers/helpers grow reachability. Rewriting Fields then left
	// already-emitted struct.new args short → wasm validate
	// "struct.new[0] expected type i32, found ref.null".
	if td := g.mod.LookupType("$go.extra.struct"); td != nil {
		if len(td.Fields) == 0 {
			td.Fields = structExtraFields
		}
	} else {
		g.mod.InternType(&ir.TypeDef{
			Name: "$go.extra.struct", Kind: ir.TypeStruct, Super: "$go.object",
			Fields: structExtraFields,
		})
	}
	// addrIndex shares addrField's signature (any,i32)→any.
	if g.needsAddrField() {
		// $go.fn.addrField already interned above when needsAddrField.
	}
	sliceExtraFields := []ir.Field{
		{Name: "elem", Type: &ir.Ref{Named: "$go.type"}},
		{Name: "index", Type: &ir.Ref{Named: "$go.fn.index"}},
		{Name: "setIndex", Type: &ir.Ref{Named: "$go.fn.setIndex"}},
		{Name: "len", Type: &ir.Ref{Named: "$go.fn.len"}},
	}
	if g.needsSliceCapSetLen() {
		sliceExtraFields = append(sliceExtraFields,
			ir.Field{Name: "cap", Type: &ir.Ref{Named: "$go.fn.len"}}, // same sig as len
			ir.Field{Name: "setLen", Type: &ir.Ref{Named: "$go.fn.setLen"}},
		)
	}
	// addrIndex only when Value.Addr is live — same gate as struct addrField
	// (json *CallCheck via slice Index().Addr(); keeps println at 1394).
	if g.needsAddrField() {
		sliceExtraFields = append(sliceExtraFields, ir.Field{
			Name: "addrIndex", Type: &ir.Ref{Named: "$go.fn.addrField"},
		})
	}
	if g.needsSliceData() {
		sliceExtraFields = append(sliceExtraFields, ir.Field{
			Name: "data", Type: &ir.Ref{Named: "$go.fn.sliceData"},
		})
	}
	sliceExtraFields = append(sliceExtraFields,
		// Fixed length for KindArray (0 for slices). Used by reflect.Type.Len
		// / Type.String so fmt %#v can print [N]T instead of bare "array".
		ir.Field{Name: "n", Type: ir.TypeI32},
	)
	if td := g.mod.LookupType("$go.extra.slice"); td != nil {
		if len(td.Fields) == 0 {
			td.Fields = sliceExtraFields
		}
	} else {
		g.mod.InternType(&ir.TypeDef{
			Name: "$go.extra.slice", Kind: ir.TypeStruct, Super: "$go.object",
			Fields: sliceExtraFields,
		})
	}
	g.mod.InternType(&ir.TypeDef{
		Name:  "$go.extra.ptr",
		Kind:  ir.TypeStruct,
		Super: "$go.object",
		Fields: []ir.Field{
			{Name: "elem", Type: &ir.Ref{Named: "$go.type"}},
		},
	})
	g.mod.InternType(&ir.TypeDef{
		Name:  "$go.extra.map",
		Kind:  ir.TypeStruct,
		Super: "$go.object",
		Fields: []ir.Field{
			{Name: "key", Type: &ir.Ref{Named: "$go.type"}},
			{Name: "elem", Type: &ir.Ref{Named: "$go.type"}},
		},
	})
	// $go.extra.func / $go.fn.paramType are interned only when emitFuncExtra
	// runs (needsFuncParamAPI) so println / fmt.Println type sections stay
	// small — same idea as skipping Call itab edges in DCE.
	// Reflect Set* on New().Elem() scalars mutates the interface box in place.
	g.ensureMutableBoxes()
}

func (g *gen) ensureFuncExtraShapes() {
	g.mod.InternType(&ir.TypeDef{
		Name:    "$go.fn.paramType",
		Kind:    ir.TypeFunc,
		Params:  []ir.Type{ir.TypeI32},
		Results: []ir.Type{&ir.Ref{Null: true, Named: "$go.type"}},
	})
	g.mod.InternType(&ir.TypeDef{
		Name:  "$go.extra.func",
		Kind:  ir.TypeStruct,
		Super: "$go.object",
		Fields: []ir.Field{
			{Name: "numIn", Type: ir.TypeI32},
			{Name: "numOut", Type: ir.TypeI32},
			{Name: "inType", Type: &ir.Ref{Named: "$go.fn.paramType"}},
			{Name: "outType", Type: &ir.Ref{Named: "$go.fn.paramType"}},
		},
	})
}

// needsFieldByIndex reports whether Type.FieldByIndex is reached by a real
// call. FieldByIndex is last on reflect.Type so its itab slot can be omitted
// when unused (fmt hello/float size); issue48318 needs the slot.
// Cached: filterIfaceMethods calls this once per emitItab; re-walking every
// reachable body each time is O(itabs×IR) and hung Stage-1 Populate.
func (g *gen) needsFieldByIndex() bool {
	if g.fieldByIndexSet {
		return g.fieldByIndex
	}
	g.fieldByIndexSet = true
	live := g.reachableFuncs()
	for name := range live {
		if name == "reflect.(*rtype).FieldByIndex" ||
			strings.HasSuffix(name, ".FieldByIndex") && strings.Contains(name, "rtype") {
			g.fieldByIndex = true
			return true
		}
		f := g.mod.LookupFunc(name)
		if f == nil || f.Body == nil {
			continue
		}
		found := false
		walkRegion(f.Body, func(e ir.Expr) {
			in, ok := e.(*ir.Instr)
			if !ok {
				return
			}
			if in.Op == ir.OpIfaceCall && in.Func == "FieldByIndex" {
				found = true
			}
			if in.Op == ir.OpCall && in.Func == "reflect.(*rtype).FieldByIndex" {
				found = true
			}
		})
		if found {
			g.fieldByIndex = true
			return true
		}
	}
	return false
}

// filterIfaceMethods drops Type.FieldByIndex when unused. FieldByIndex is last
// on reflect.Type so omitting it does not shift other method indices.
func (g *gen) filterIfaceMethods(ms []*types.Func) []*types.Func {
	if len(ms) == 0 || g.needsFieldByIndex() {
		return ms
	}
	last := ms[len(ms)-1]
	if last == nil || last.Name() != "FieldByIndex" {
		return ms
	}
	return ms[:len(ms)-1]
}

// needsFuncParamAPI reports whether Type.NumIn/In/NumOut/Out (or the
// runtime.ReflectFunc* helpers) are reached by a real call — not merely
// listed on reflect.Type's itab (fmt.Println).
func (g *gen) needsFuncParamAPI() bool {
	if g.funcParamAPISet {
		return g.funcParamAPI
	}
	g.funcParamAPISet = true
	live := g.reachableFuncsRefFuncSkipFuncParamAPI()
	for name := range live {
		if isReflectFuncParamAPI(name) {
			g.funcParamAPI = true
			return true
		}
		f := g.mod.LookupFunc(name)
		if f == nil || f.Body == nil {
			continue
		}
		found := false
		walkRegion(f.Body, func(e ir.Expr) {
			in, ok := e.(*ir.Instr)
			if !ok {
				return
			}
			if in.Op == ir.OpIfaceCall && isReflectFuncParamSelector(in.Func) {
				found = true
			}
			if in.Op == ir.OpCallRef && callRefIsReflectFuncParam(in) {
				found = true
			}
			if in.Op == ir.OpCall && isReflectFuncParamAPI(in.Func) {
				found = true
			}
		})
		if found {
			g.funcParamAPI = true
			return true
		}
	}
	return false
}

func isReflectFuncParamSelector(name string) bool {
	switch name {
	case "NumIn", "NumOut", "In", "Out":
		return true
	}
	return false
}

func isReflectFuncParamAPI(name string) bool {
	switch name {
	case "reflect.(*rtype).NumIn", "reflect.(*rtype).NumOut",
		"reflect.(*rtype).In", "reflect.(*rtype).Out",
		"runtime.ReflectFuncNumIn", "runtime.ReflectFuncNumOut",
		"runtime.ReflectFuncIn", "runtime.ReflectFuncOut":
		return true
	}
	if strings.Contains(name, "reflect_rtype") || strings.Contains(name, "reflect.rtype") {
		return strings.HasSuffix(name, ".NumIn") || strings.HasSuffix(name, ".NumOut") ||
			strings.HasSuffix(name, ".In") || strings.HasSuffix(name, ".Out")
	}
	return false
}

func callRefIsReflectFuncParam(in *ir.Instr) bool {
	n := ifaceFnName(in.Type)
	if n == "" {
		return false
	}
	if !strings.Contains(n, "ifacefn.reflect_Type.") {
		return false
	}
	return strings.HasSuffix(n, ".NumIn") || strings.HasSuffix(n, ".NumOut") ||
		strings.HasSuffix(n, ".In") || strings.HasSuffix(n, ".Out")
}

func (g *gen) reachableFuncsRefFuncSkipFuncParamAPI() map[string]bool {
	live := map[string]bool{}
	var q []string
	mark := func(name string) {
		if name == "" || live[name] {
			return
		}
		if g.mod.LookupFunc(name) == nil {
			return
		}
		live[name] = true
		q = append(q, name)
	}
	for _, seed := range []string{"main.run", "main.main", "runtime.init", "main.init"} {
		mark(seed)
	}
	for _, f := range g.mod.Funcs {
		if strings.Contains(f.Name, ".init") || strings.HasSuffix(f.Name, ".init.0") {
			mark(f.Name)
		}
		if f.Export != "" {
			mark(f.Name)
		}
	}
	for len(q) > 0 {
		fn := q[0]
		q = q[1:]
		f := g.mod.LookupFunc(fn)
		if f == nil || f.Body == nil {
			continue
		}
		walkRegion(f.Body, func(e ir.Expr) {
			in, ok := e.(*ir.Instr)
			if !ok {
				return
			}
			if in.Op == ir.OpCall && in.Func != "" {
				mark(in.Func)
			}
			if in.Op == ir.OpRefFunc && in.Func != "" {
				if isReflectFuncParamAPI(in.Func) {
					return
				}
				mark(in.Func)
			}
		})
	}
	return live
}

// emitTypeExtra builds $extra for tr and returns an IR expr for the extra
// field (possibly ref.null). May register dependent type keys.
func (g *gen) emitTypeExtra(tr *typeRec) ir.Expr {
	nullObj := &ir.Instr{Op: ir.OpRefNull, Type: &ir.Ref{Null: true, Named: "$go.object"}}
	if tr.goType == nil && tr.kind != KindStruct && tr.kind != KindSlice &&
		tr.kind != KindArray && tr.kind != KindMap && tr.kind != KindPointer {
		return nullObj
	}
	switch tr.kind {
	case KindStruct:
		return g.emitStructExtra(tr)
	case KindSlice, KindArray:
		return g.emitSliceExtra(tr)
	case KindPointer:
		return g.emitPtrExtra(tr)
	case KindMap:
		return g.emitMapExtra(tr)
	case KindFunc:
		return g.emitFuncExtra(tr)
	default:
		return nullObj
	}
}

func (g *gen) emitStructExtra(tr *typeRec) ir.Expr {
	st, wasmName := g.structShape(tr)
	if st == nil || wasmName == "" {
		return &ir.Instr{Op: ir.OpRefNull, Type: &ir.Ref{Null: true, Named: "$go.object"}}
	}
	g.ensureExtraShapes()
	// Reflect NumField/Field must include zero-size fields ([0]T, struct{}) so
	// fmt prints `{[] -1.25}` (abi/convF_criteria). Wasm layout still omits them.
	var fields []*types.Var
	for i := 0; i < st.NumFields(); i++ {
		f := st.Field(i)
		fields = append(fields, f)
		fk := TypeKey(f.Type())
		g.needTypeKey(fk)
		if t := g.types[fk]; t != nil && t.goType == nil {
			t.goType = f.Type()
		}
	}
	getFn := g.emitGetFieldFunc(tr, st, wasmName)
	// Per-type setField is only needed when reflect mutation is reachable
	// (json Unmarshal). fmt.Println only needs getField — shared stub keeps
	// m8_fmt_hello smaller.
	setFn := g.sharedSetFieldStub()
	if g.needsPerTypeSetField() {
		setFn = g.emitSetFieldFunc(tr, st, wasmName)
	}
	ftFn := g.emitFieldTypeFunc(tr, fields)
	fnFn := g.emitFieldNameStub(tr, fields)
	tagFn := g.emitFieldTagStub(tr, st, fields)
	if !structHasTags(st, fields) {
		tagFn = g.sharedEmptyFieldTagStub()
	}
	// Match frozen $go.extra.struct fields (not live needs*) so args stay
	// aligned with the type section across Populate passes.
	exTd := g.mod.LookupType("$go.extra.struct")
	args := []ir.Expr{
		&ir.Const{Op: ir.OpI32Const, I64: int64(len(fields))},
	}
	if extraHasField(exTd, "anonBits") {
		var anonBits int64
		for i, f := range fields {
			if i < 32 && f.Embedded() {
				anonBits |= 1 << uint(i)
			}
		}
		args = append(args, &ir.Const{Op: ir.OpI32Const, I64: anonBits})
	}
	args = append(args,
		&ir.Instr{Op: ir.OpRefFunc, Func: getFn},
		&ir.Instr{Op: ir.OpRefFunc, Func: setFn},
	)
	if extraHasField(exTd, "addrField") {
		addrFn := g.sharedAddrFieldStub()
		if g.callsFunc("runtime.ReflectCallAddrField") {
			addrFn = g.emitAddrFieldFunc(tr, st, wasmName)
		}
		args = append(args, &ir.Instr{Op: ir.OpRefFunc, Func: addrFn})
	}
	args = append(args,
		&ir.Instr{Op: ir.OpRefFunc, Func: ftFn},
		&ir.Instr{Op: ir.OpRefFunc, Func: fnFn},
		&ir.Instr{Op: ir.OpRefFunc, Func: tagFn},
	)
	return &ir.Instr{
		Op:   ir.OpStructNew,
		Type: &ir.Ref{Named: "$go.extra.struct"},
		Args: args,
	}
}

// emitFieldTypeFunc emits $go.fieldType.<key>(i) → ref $go.type. Bodies live
// in functions (not type global inits) so cyclic structs stay valid Wasm and
// Instantiated fold can stub non-ReflectReachable helpers.
func (g *gen) emitFieldTypeFunc(tr *typeRec, fields []*types.Var) string {
	name := "$go.fieldType." + sanitize(tr.key)
	if g.mod.LookupFunc(name) != nil {
		return name
	}
	idx := &ir.Var{Name: "i", Typ: ir.TypeI32}
	typeTy := &ir.Ref{Named: "$go.type"}
	var chain ir.Stmt = &ir.Return{Results: []ir.Expr{
		&ir.Instr{Op: ir.OpGlobalGet, Global: tr.global}, // fallback
	}}
	for li := len(fields) - 1; li >= 0; li-- {
		fk := TypeKey(fields[li].Type())
		g.needTypeKey(fk)
		chain = &ir.If{
			Cond: &ir.Instr{Op: ir.OpI32Eq, Args: []ir.Expr{
				&ir.Name{Raw: "i", Var: idx},
				&ir.Const{Op: ir.OpI32Const, I64: int64(li)},
			}},
			Then: &ir.Seq{Stmts: []ir.Stmt{&ir.Return{Results: []ir.Expr{
				&ir.Instr{Op: ir.OpGlobalGet, Global: "$go.type." + fk},
			}}}},
			Else: &ir.Seq{Stmts: []ir.Stmt{chain}},
		}
	}
	g.mod.Funcs = append(g.mod.Funcs, &ir.Func{
		Name:    name,
		Params:  []*ir.Var{idx},
		Results: []ir.Type{typeTy},
		Body:    &ir.Seq{Stmts: []ir.Stmt{chain, &ir.Unreachable{}}},
	})
	return name
}

const fieldNameShared = "$go.fieldName.shared"
const fieldTagShared = "$go.fieldTag.shared"

// emitFieldNameStub emits a thin (i)→string stub that loads the packed name
// blob and calls the shared u32-len walker.
func (g *gen) emitFieldNameStub(tr *typeRec, fields []*types.Var) string {
	name := "$go.fieldName." + sanitize(tr.key)
	if g.mod.LookupFunc(name) != nil {
		return name
	}
	names := make([]string, len(fields))
	for i, f := range fields {
		names[i] = f.Name()
	}
	dataName := g.ensureFieldStringBlob("$go.fieldNameData."+sanitize(tr.key), names)
	g.emitSharedFieldStringWalker(fieldNameShared)
	g.emitFieldStringStub(name, dataName, fieldNameShared)
	return name
}

// emitFieldTagStub is the tag counterpart of emitFieldNameStub.
func (g *gen) emitFieldTagStub(tr *typeRec, st *types.Struct, fields []*types.Var) string {
	name := "$go.fieldTag." + sanitize(tr.key)
	if g.mod.LookupFunc(name) != nil {
		return name
	}
	tags := make([]string, len(fields))
	for i := range fields {
		if i < st.NumFields() {
			tags[i] = st.Tag(i)
		}
	}
	dataName := g.ensureFieldStringBlob("$go.fieldTagData."+sanitize(tr.key), tags)
	g.emitSharedFieldStringWalker(fieldTagShared)
	g.emitFieldStringStub(name, dataName, fieldTagShared)
	return name
}

func (g *gen) sharedEmptyFieldTagStub() string {
	const name = "$go.fieldTag.empty"
	if g.mod.LookupFunc(name) != nil {
		return name
	}
	idx := &ir.Var{Name: "i", Typ: ir.TypeI32}
	strTy := &ir.Ref{Named: "$go.string"}
	g.mod.Funcs = append(g.mod.Funcs, &ir.Func{
		Name:    name,
		Params:  []*ir.Var{idx},
		Results: []ir.Type{strTy},
		Body: &ir.Seq{Stmts: []ir.Stmt{
			&ir.Return{Results: []ir.Expr{g.stringConstExpr("")}},
		}},
	})
	return name
}

func (g *gen) ensureFieldStringBlob(dataName string, strs []string) string {
	blob := packFieldStringBlob(strs)
	if d := g.mod.LookupData(dataName); d != nil {
		d.Bytes = blob
		return dataName
	}
	g.mod.Data = append(g.mod.Data, &ir.Data{Name: dataName, Bytes: blob})
	return dataName
}

func (g *gen) emitFieldStringStub(fnName, dataName, shared string) {
	if g.mod.LookupFunc(fnName) != nil {
		return
	}
	idx := &ir.Var{Name: "i", Typ: ir.TypeI32}
	strTy := &ir.Ref{Named: "$go.string"}
	bytesTy := &ir.Ref{Named: "$go.bytes"}
	g.mod.Funcs = append(g.mod.Funcs, &ir.Func{
		Name:    fnName,
		Params:  []*ir.Var{idx},
		Results: []ir.Type{strTy},
		Body: &ir.Seq{Stmts: []ir.Stmt{
			&ir.Return{Results: []ir.Expr{&ir.Instr{
				Op:   ir.OpCall,
				Func: shared,
				Type: strTy,
				Args: []ir.Expr{
					&ir.Instr{Op: ir.OpArrayNewData, Type: bytesTy, Data: dataName},
					&ir.Name{Raw: "i", Var: idx},
				},
			}}},
		}},
	})
}

// emitSharedFieldStringWalker emits (blob, i)→string walking u32-len records.
func (g *gen) emitSharedFieldStringWalker(name string) {
	if g.mod.LookupFunc(name) != nil {
		return
	}
	bytesTy := &ir.Ref{Named: "$go.bytes"}
	strTy := &ir.Ref{Named: "$go.string"}
	blob := &ir.Var{Name: "blob", Typ: bytesTy}
	idx := &ir.Var{Name: "i", Typ: ir.TypeI32}
	off := &ir.Var{Name: "off", Typ: ir.TypeI32}
	j := &ir.Var{Name: "j", Typ: ir.TypeI32}
	n := &ir.Var{Name: "n", Typ: ir.TypeI32}
	empty := g.stringConstExpr("")
	loadU8 := func(at ir.Expr) ir.Expr {
		return &ir.Instr{Op: ir.OpArrayGetU, Type: bytesTy, Args: []ir.Expr{
			&ir.Name{Raw: "blob", Var: blob}, at,
		}}
	}
	loadU32 := &ir.Instr{Op: ir.OpI32Or, Args: []ir.Expr{
		loadU8(&ir.Name{Raw: "off", Var: off}),
		&ir.Instr{Op: ir.OpI32Or, Args: []ir.Expr{
			&ir.Instr{Op: ir.OpI32Shl, Args: []ir.Expr{
				loadU8(&ir.Instr{Op: ir.OpI32Add, Args: []ir.Expr{
					&ir.Name{Raw: "off", Var: off}, &ir.Const{Op: ir.OpI32Const, I64: 1},
				}}),
				&ir.Const{Op: ir.OpI32Const, I64: 8},
			}},
			&ir.Instr{Op: ir.OpI32Or, Args: []ir.Expr{
				&ir.Instr{Op: ir.OpI32Shl, Args: []ir.Expr{
					loadU8(&ir.Instr{Op: ir.OpI32Add, Args: []ir.Expr{
						&ir.Name{Raw: "off", Var: off}, &ir.Const{Op: ir.OpI32Const, I64: 2},
					}}),
					&ir.Const{Op: ir.OpI32Const, I64: 16},
				}},
				&ir.Instr{Op: ir.OpI32Shl, Args: []ir.Expr{
					loadU8(&ir.Instr{Op: ir.OpI32Add, Args: []ir.Expr{
						&ir.Name{Raw: "off", Var: off}, &ir.Const{Op: ir.OpI32Const, I64: 3},
					}}),
					&ir.Const{Op: ir.OpI32Const, I64: 24},
				}},
			}},
		}},
	}}
	loopBody := &ir.Seq{Stmts: []ir.Stmt{
		&ir.Br{Label: "$fn.break", Cond: &ir.Instr{Op: ir.OpI32GeU, Args: []ir.Expr{
			&ir.Name{Raw: "j", Var: j},
			&ir.Name{Raw: "i", Var: idx},
		}}},
		&ir.Assign{Lhs: []ir.Dest{{Name: "n", Var: n}}, Rhs: loadU32},
		&ir.Assign{Lhs: []ir.Dest{{Name: "off", Var: off}}, Rhs: &ir.Instr{Op: ir.OpI32Add, Args: []ir.Expr{
			&ir.Name{Raw: "off", Var: off},
			&ir.Instr{Op: ir.OpI32Add, Args: []ir.Expr{
				&ir.Const{Op: ir.OpI32Const, I64: 4},
				&ir.Name{Raw: "n", Var: n},
			}},
		}}},
		&ir.Assign{Lhs: []ir.Dest{{Name: "j", Var: j}}, Rhs: &ir.Instr{Op: ir.OpI32Add, Args: []ir.Expr{
			&ir.Name{Raw: "j", Var: j},
			&ir.Const{Op: ir.OpI32Const, I64: 1},
		}}},
		&ir.Br{Label: "$fn.loop"},
	}}
	body := &ir.Seq{Stmts: []ir.Stmt{
		&ir.VarDef{Var: off}, &ir.VarDef{Var: j}, &ir.VarDef{Var: n},
		&ir.If{
			Cond: &ir.Instr{Op: ir.OpRefIsNull, Args: []ir.Expr{&ir.Name{Raw: "blob", Var: blob}}},
			Then: &ir.Seq{Stmts: []ir.Stmt{&ir.Return{Results: []ir.Expr{empty}}}},
		},
		&ir.If{
			Cond: &ir.Instr{Op: ir.OpI32Eq, Args: []ir.Expr{
				&ir.Instr{Op: ir.OpArrayLen, Type: bytesTy, Args: []ir.Expr{&ir.Name{Raw: "blob", Var: blob}}},
				&ir.Const{Op: ir.OpI32Const, I64: 0},
			}},
			Then: &ir.Seq{Stmts: []ir.Stmt{&ir.Return{Results: []ir.Expr{empty}}}},
		},
		&ir.Assign{Lhs: []ir.Dest{{Name: "off", Var: off}}, Rhs: &ir.Const{Op: ir.OpI32Const, I64: 0}},
		&ir.Assign{Lhs: []ir.Dest{{Name: "j", Var: j}}, Rhs: &ir.Const{Op: ir.OpI32Const, I64: 0}},
		&ir.Block{Name: "$fn.break", Body: &ir.Seq{Stmts: []ir.Stmt{
			&ir.Loop{Name: "$fn.loop", Body: loopBody},
		}}},
		&ir.Assign{Lhs: []ir.Dest{{Name: "n", Var: n}}, Rhs: loadU32},
		&ir.Return{Results: []ir.Expr{&ir.Instr{
			Op:   ir.OpStructNew,
			Type: strTy,
			Args: []ir.Expr{
				&ir.Name{Raw: "blob", Var: blob},
				&ir.Instr{Op: ir.OpI32Add, Args: []ir.Expr{
					&ir.Name{Raw: "off", Var: off},
					&ir.Const{Op: ir.OpI32Const, I64: 4},
				}},
				&ir.Name{Raw: "n", Var: n},
			},
		}}},
	}}
	g.mod.Funcs = append(g.mod.Funcs, &ir.Func{
		Name:    name,
		Params:  []*ir.Var{blob, idx},
		Results: []ir.Type{strTy},
		Body:    body,
	})
}

// packFieldStringBlob encodes strings as u32le(len)+bytes each so names/tags
// longer than 255 bytes stay exact (fmt_long_field_name).
func packFieldStringBlob(strs []string) []byte {
	n := 0
	for _, s := range strs {
		n += 4 + len(s)
	}
	if n == 0 {
		return nil
	}
	blob := make([]byte, 0, n)
	var hdr [4]byte
	for _, s := range strs {
		hdr[0] = byte(len(s))
		hdr[1] = byte(len(s) >> 8)
		hdr[2] = byte(len(s) >> 16)
		hdr[3] = byte(len(s) >> 24)
		blob = append(blob, hdr[:]...)
		blob = append(blob, s...)
	}
	return blob
}

func extraHasField(td *ir.TypeDef, name string) bool {
	if td == nil {
		return false
	}
	for _, f := range td.Fields {
		if f.Name == name {
			return true
		}
	}
	return false
}

func (g *gen) needsPerTypeSetField() bool {
	return g.callsFunc("runtime.ReflectCallSetField")
}

func (g *gen) needsAddrField() bool {
	return g.callsFunc("runtime.ReflectCallAddrField") || g.callsFunc("reflect.Value.Addr")
}

// needsAnonBits reports whether $go.extra.struct.anonBits is required.
// Use LookupFunc (EnsureReflect linkage), not callsFunc: Field always calls
// ReflectStructFieldAnonymous once reflect is linked, but Field may not be
// reachable until a later Populate pass — callsFunc flipping rewrote the
// type shape after struct.new args were already emitted.
func (g *gen) needsAnonBits() bool {
	return g.mod.LookupFunc("runtime.ReflectStructFieldAnonymous") != nil
}

// needsSliceCapSetLen reports whether $go.extra.slice.cap/setLen (and
// $go.fn.setLen) are required. fmt hello/float / println never call Cap or
// SetLen — omitting the fields recovers the println 1394 golden.
func (g *gen) needsSliceCapSetLen() bool {
	return g.callsFunc("runtime.ReflectCallCap") || g.callsFunc("runtime.ReflectCallSetLen")
}

// needsSliceData: per-slice backing-array extract for json visitPointer.
// Gate on encoding/json reachability so fmt hello/float stay under budget
// (UnsafePointer→ReflectSliceData is otherwise reachable via reflect alone).
func (g *gen) needsSliceData() bool {
	if !g.callsFunc("runtime.ReflectSliceData") {
		return false
	}
	live := g.reachableFuncs()
	for fn := range live {
		if strings.HasPrefix(fn, "encoding/json.") || strings.HasPrefix(fn, "encoding/json/") {
			return true
		}
	}
	return false
}

func structHasTags(st *types.Struct, fields []*types.Var) bool {
	if st == nil {
		return false
	}
	for i := 0; i < len(fields) && i < st.NumFields(); i++ {
		if st.Tag(i) != "" {
			return true
		}
	}
	return false
}

// callsFunc reports whether a function reachable from main.run / init calls name.
// EnsureReflect links all Reflect* decls; an uncalled Value.Set body still
// mentions ReflectCallSetField, so presence/any-body is not enough for size.
func (g *gen) callsFunc(name string) bool {
	if g.callsFuncCache == nil {
		g.callsFuncCache = map[string]bool{}
	}
	if v, ok := g.callsFuncCache[name]; ok {
		return v
	}
	live := g.reachableFuncs()
	found := false
	for fn := range live {
		if fn == name {
			continue
		}
		f := g.mod.LookupFunc(fn)
		if f == nil || f.Body == nil {
			continue
		}
		walkRegion(f.Body, func(e ir.Expr) {
			in, ok := e.(*ir.Instr)
			if ok && in.Op == ir.OpCall && in.Func == name {
				found = true
			}
		})
		if found {
			break
		}
	}
	g.callsFuncCache[name] = found
	return found
}

func (g *gen) reachableFuncs() map[string]bool {
	if g.reachableCache != nil {
		return g.reachableCache
	}
	live := map[string]bool{}
	var q []string
	for _, seed := range []string{"main.run", "main.main", "runtime.init", "main.init"} {
		if g.mod.LookupFunc(seed) != nil {
			live[seed] = true
			q = append(q, seed)
		}
	}
	// Also seed package init.* functions and exports.
	for _, f := range g.mod.Funcs {
		if strings.Contains(f.Name, ".init") || strings.HasSuffix(f.Name, ".init.0") || f.Export != "" {
			if !live[f.Name] {
				live[f.Name] = true
				q = append(q, f.Name)
			}
		}
	}
	// Host invokes _jsCallback; DCE exports it only after desc.Populate.
	// Without this seed, syscall.js.ValueOf looks dead and IfaceAssert
	// never intern $go.type.bool / $go.type.syscall.js.Func (min FuncOf).
	if g.mod.LookupFunc("syscall.js.FuncOf") != nil || g.mod.LookupFunc("syscall.js.jsMakeFunc") != nil {
		if f := g.mod.LookupFunc("syscall.js._jsCallback"); f != nil && !live[f.Name] {
			live[f.Name] = true
			q = append(q, f.Name)
		}
	}
	for len(q) > 0 {
		fn := q[0]
		q = q[1:]
		f := g.mod.LookupFunc(fn)
		if f == nil || f.Body == nil {
			continue
		}
		walkRegion(f.Body, func(e ir.Expr) {
			in, ok := e.(*ir.Instr)
			if !ok {
				return
			}
			var callees []string
			if in.Op == ir.OpCall && in.Func != "" {
				callees = append(callees, in.Func)
			}
			if in.Op == ir.OpRefFunc && in.Func != "" {
				// Match DCE: itab RefFunc into Call must not mark it live, or
				// scanModule needTypeKey's Call type-switch and keep $go.func.*
				// signatures in ReflectTypeName / the type section for fmt.
				if ir.IsReflectCallAPI(in.Func) {
					return
				}
				callees = append(callees, in.Func)
			}
			for _, c := range callees {
				if !live[c] {
					live[c] = true
					q = append(q, c)
				}
			}
		})
	}
	g.reachableCache = live
	return live
}

func (g *gen) sharedSetFieldStub() string {
	const name = "$go.setField.stub"
	if g.mod.LookupFunc(name) != nil {
		return name
	}
	anyT := &ir.Ref{Null: true, Heap: ir.HeapAny}
	g.mod.Funcs = append(g.mod.Funcs, &ir.Func{
		Name: name,
		Params: []*ir.Var{
			{Name: "data", Typ: anyT},
			{Name: "i", Typ: ir.TypeI32},
			{Name: "v", Typ: anyT},
		},
		Body: &ir.Seq{Stmts: []ir.Stmt{&ir.Return{}}},
	})
	return name
}

func (g *gen) sharedAddrFieldStub() string {
	const name = "$go.addrField.stub"
	if g.mod.LookupFunc(name) != nil {
		return name
	}
	anyT := &ir.Ref{Null: true, Heap: ir.HeapAny}
	g.mod.Funcs = append(g.mod.Funcs, &ir.Func{
		Name: name,
		Params: []*ir.Var{
			{Name: "data", Typ: anyT},
			{Name: "i", Typ: ir.TypeI32},
		},
		Results: []ir.Type{anyT},
		Body: &ir.Seq{Stmts: []ir.Stmt{&ir.Return{Results: []ir.Expr{
			&ir.Instr{Op: ir.OpRefNull, Type: anyT},
		}}}},
	})
	return name
}

// emitAddrFieldFunc returns a fat pointer (or object ptr) to field i so
// reflect.Value.Addr().Interface().(*T) works for scalar/string fields
// (json Number Unmarshal into struct fields).
func (g *gen) emitAddrFieldFunc(tr *typeRec, st *types.Struct, wasmName string) string {
	name := "$go.addrField." + sanitize(tr.key)
	if g.mod.LookupFunc(name) != nil {
		return name
	}
	g.ensureStructWasmType(wasmName, st)
	g.ensureFatPtrRefTypes()
	g.ensureFatPtrScalarTypes()
	anyT := &ir.Ref{Null: true, Heap: ir.HeapAny}
	data := &ir.Var{Name: "data", Typ: anyT}
	idx := &ir.Var{Name: "i", Typ: ir.TypeI32}
	sty := &ir.Ref{Named: wasmName}
	sv := &ir.Var{Name: "s", Typ: sty}

	var wasmSlot []int
	wasmI := 0
	for i := 0; i < st.NumFields(); i++ {
		if isZeroSizeType(st.Field(i).Type()) {
			wasmSlot = append(wasmSlot, -1)
			continue
		}
		wasmSlot = append(wasmSlot, wasmI)
		wasmI++
	}
	var wasmFields []ir.Field
	if td := g.mod.LookupType(wasmName); td != nil {
		wasmFields = td.Fields
	}
	nullRet := &ir.Return{Results: []ir.Expr{&ir.Instr{Op: ir.OpRefNull, Type: anyT}}}
	var chain ir.Stmt = nullRet
	for fi := st.NumFields() - 1; fi >= 0; fi-- {
		f := st.Field(fi)
		var then *ir.Seq
		if wi := wasmSlot[fi]; wi < 0 {
			then = &ir.Seq{Stmts: []ir.Stmt{nullRet}}
		} else {
			fname := f.Name()
			if wi < len(wasmFields) {
				fname = wasmFields[wi].Name
			} else if fname == "_" {
				fname = fmt.Sprintf("_%d", fi)
			}
			ft := f.Type()
			// js.Value is externref; Addr cannot box it as anyref.
			if isJSValueType(ft) {
				then = &ir.Seq{Stmts: []ir.Stmt{nullRet}}
			} else if isStruct(ft) || isArray(ft) {
				// *Struct / *[N]T / map / slice / iface / chan / func: object or
				// composite ref is already the pointer data (getField shape).
				get := &ir.Instr{Op: ir.OpStructGet, Type: sty, Field: fname, Args: []ir.Expr{&ir.Name{Raw: "s", Var: sv}}}
				then = &ir.Seq{Stmts: []ir.Stmt{&ir.Return{Results: []ir.Expr{
					&ir.Instr{Op: ir.OpRefCast, Type: anyT, Args: []ir.Expr{get}},
				}}}}
			} else {
				kind := descFatPtrKind(ft)
				ptrTy := &ir.Ref{Named: "$go.ptr." + kind}
				// OpAddr → RuntimeOps builds class + fat ptr to field.
				addr := &ir.Instr{
					Op:    ir.OpAddr,
					Type:  ptrTy,
					Field: fname,
					Str:   wasmName,
					Args:  []ir.Expr{&ir.Name{Raw: "s", Var: sv}},
				}
				then = &ir.Seq{Stmts: []ir.Stmt{&ir.Return{Results: []ir.Expr{
					&ir.Instr{Op: ir.OpRefCast, Type: anyT, Args: []ir.Expr{addr}},
				}}}}
			}
		}
		chain = &ir.If{
			Cond: &ir.Instr{Op: ir.OpI32Eq, Args: []ir.Expr{
				&ir.Name{Raw: "i", Var: idx},
				&ir.Const{Op: ir.OpI32Const, I64: int64(fi)},
			}},
			Then: then,
			Else: &ir.Seq{Stmts: []ir.Stmt{chain}},
		}
	}
	body := &ir.Seq{Stmts: []ir.Stmt{
		&ir.VarDef{Var: sv},
		&ir.Assign{Lhs: []ir.Dest{{Name: "s", Var: sv}}, Rhs: &ir.Instr{
			Op: ir.OpRefCast, Type: sty, Args: []ir.Expr{&ir.Name{Raw: "data", Var: data}},
		}},
		chain,
		&ir.Unreachable{},
	}}
	g.mod.Funcs = append(g.mod.Funcs, &ir.Func{
		Name: name, Params: []*ir.Var{data, idx}, Results: []ir.Type{anyT},
		Body: body,
	})
	return name
}

// descFatPtrKind mirrors lower.fatPtrKind for field Addr fat pointers.
func descFatPtrKind(t types.Type) string {
	t = types.Unalias(t)
	if n, ok := t.(*types.Named); ok {
		t = n.Underlying()
	}
	switch u := t.(type) {
	case *types.Basic:
		switch u.Kind() {
		case types.Bool, types.Int, types.Int8, types.Int16, types.Int32,
			types.Uint, types.Uint8, types.Uint16, types.Uint32, types.Uintptr:
			return "i32"
		case types.Int64, types.Uint64:
			return "i64"
		case types.Float32:
			return "f32"
		case types.Float64:
			return "f64"
		default:
			return "ref" // string, unsafe.Pointer, …
		}
	default:
		return "ref"
	}
}

func (g *gen) structShape(tr *typeRec) (*types.Struct, string) {
	if tr.goType == nil {
		return nil, ""
	}
	t := types.Unalias(tr.goType)
	if n, ok := t.(*types.Named); ok {
		if runtimeStructAliasName(n) != "" {
			return nil, ""
		}
		st, _ := n.Underlying().(*types.Struct)
		return st, structName(n)
	}
	if s, ok := t.(*types.Struct); ok {
		return s, anonStructWasmName(s)
	}
	return nil, ""
}

// ensureStructWasmType interns a Wasm struct layout for getField cast targets.
// Zero-size named structs (e.g. runtime.Func) may never be lowered into the
// module yet still get descriptor extras once resolveGoTypes attaches them.
func (g *gen) ensureStructWasmType(wasmName string, st *types.Struct) {
	if wasmName == "" || st == nil {
		return
	}
	if td := g.mod.LookupType(wasmName); td != nil && (len(td.Fields) > 0 || st.NumFields() == 0) {
		// Already present, or empty struct stub is enough.
		if td != nil {
			return
		}
	}
	var fields []ir.Field
	for i := 0; i < st.NumFields(); i++ {
		f := st.Field(i)
		if isZeroSizeType(f.Type()) {
			continue
		}
		ft, err := mapTypeApprox(f.Type())
		if err != nil {
			ft = &ir.Ref{Null: true, Heap: ir.HeapAny}
		}
		name := f.Name()
		if name == "_" {
			name = fmt.Sprintf("_%d", i) // match lower.structFields
		}
		fields = append(fields, ir.Field{Name: name, Type: ft, Mut: true})
	}
	if td := g.mod.LookupType(wasmName); td != nil {
		if len(td.Fields) == 0 {
			td.Fields = fields
		} else {
			// Ensure fields are mutable so setField can struct.set.
			for i := range td.Fields {
				td.Fields[i].Mut = true
			}
		}
		return
	}
	g.mod.InternType(&ir.TypeDef{
		Name:   wasmName,
		Kind:   ir.TypeStruct,
		Super:  "$go.object",
		Fields: fields,
	})
}

// ensureMutableBoxes marks $go.box.*.v mutable for Reflect Set* on New().Elem().
func (g *gen) ensureMutableBoxes() {
	for _, name := range []string{"$go.box.i32", "$go.box.i64", "$go.box.f32", "$go.box.f64", "$go.box.string"} {
		td := g.mod.LookupType(name)
		if td == nil {
			continue
		}
		for i := range td.Fields {
			if td.Fields[i].Name == "v" {
				td.Fields[i].Mut = true
			}
		}
	}
}

func (g *gen) emitGetFieldFunc(tr *typeRec, st *types.Struct, wasmName string) string {
	name := "$go.getField." + sanitize(tr.key)
	if g.mod.LookupFunc(name) != nil {
		return name
	}
	g.ensureStructWasmType(wasmName, st)
	data := &ir.Var{Name: "data", Typ: &ir.Ref{Null: true, Heap: ir.HeapAny}}
	idx := &ir.Var{Name: "i", Typ: ir.TypeI32}
	sty := &ir.Ref{Named: wasmName}
	sv := &ir.Var{Name: "s", Typ: sty}
	anyT := &ir.Ref{Null: true, Heap: ir.HeapAny}

	// Reflect Field(i) uses Go field indices (including zero-size). Map each
	// non-zero field to its Wasm layout slot; zero-size → null data (Len 0 / {}).
	var wasmSlot []int // go field index → wasm field index, or -1 if omitted
	wasmI := 0
	for i := 0; i < st.NumFields(); i++ {
		if isZeroSizeType(st.Field(i).Type()) {
			wasmSlot = append(wasmSlot, -1)
			continue
		}
		wasmSlot = append(wasmSlot, wasmI)
		wasmI++
	}
	nullRet := &ir.Return{Results: []ir.Expr{&ir.Instr{Op: ir.OpRefNull, Type: anyT}}}
	var chain ir.Stmt = nullRet
	var wasmFields []ir.Field
	if td := g.mod.LookupType(wasmName); td != nil {
		wasmFields = td.Fields
	}
	for fi := st.NumFields() - 1; fi >= 0; fi-- {
		f := st.Field(fi)
		var then *ir.Seq
		if wi := wasmSlot[fi]; wi < 0 {
			then = &ir.Seq{Stmts: []ir.Stmt{nullRet}}
		} else {
			fname := f.Name()
			if wi < len(wasmFields) {
				fname = wasmFields[wi].Name
			} else if fname == "_" {
				fname = fmt.Sprintf("_%d", fi)
			}
			get := &ir.Instr{Op: ir.OpStructGet, Type: sty, Field: fname, Args: []ir.Expr{&ir.Name{Raw: "s", Var: sv}}}
			boxed := g.boxFieldToAny(f.Type(), get)
			then = &ir.Seq{Stmts: []ir.Stmt{&ir.Return{Results: []ir.Expr{boxed}}}}
		}
		chain = &ir.If{
			Cond: &ir.Instr{Op: ir.OpI32Eq, Args: []ir.Expr{
				&ir.Name{Raw: "i", Var: idx},
				&ir.Const{Op: ir.OpI32Const, I64: int64(fi)},
			}},
			Then: then,
			Else: &ir.Seq{Stmts: []ir.Stmt{chain}},
		}
	}
	body := &ir.Seq{Stmts: []ir.Stmt{
		&ir.VarDef{Var: sv},
		&ir.Assign{Lhs: []ir.Dest{{Name: "s", Var: sv}}, Rhs: &ir.Instr{
			Op: ir.OpRefCast, Type: sty, Args: []ir.Expr{&ir.Name{Raw: "data", Var: data}},
		}},
		chain,
		&ir.Unreachable{},
	}}
	g.mod.Funcs = append(g.mod.Funcs, &ir.Func{
		Name:    name,
		Params:  []*ir.Var{data, idx},
		Results: []ir.Type{anyT},
		Body:    body,
	})
	return name
}

func (g *gen) emitSetFieldFunc(tr *typeRec, st *types.Struct, wasmName string) string {
	name := "$go.setField." + sanitize(tr.key)
	if g.mod.LookupFunc(name) != nil {
		return name
	}
	g.ensureStructWasmType(wasmName, st)
	anyT := &ir.Ref{Null: true, Heap: ir.HeapAny}
	data := &ir.Var{Name: "data", Typ: anyT}
	idx := &ir.Var{Name: "i", Typ: ir.TypeI32}
	val := &ir.Var{Name: "v", Typ: anyT}
	sty := &ir.Ref{Named: wasmName}
	sv := &ir.Var{Name: "s", Typ: sty}

	// Go field indices (incl. zero-size no-ops) so Field(i).Set matches NumField.
	var wasmSlot []int
	wasmI := 0
	for i := 0; i < st.NumFields(); i++ {
		if isZeroSizeType(st.Field(i).Type()) {
			wasmSlot = append(wasmSlot, -1)
			continue
		}
		wasmSlot = append(wasmSlot, wasmI)
		wasmI++
	}
	var wasmFields []ir.Field
	if td := g.mod.LookupType(wasmName); td != nil {
		wasmFields = td.Fields
	}
	nop := &ir.Seq{Stmts: []ir.Stmt{&ir.Return{}}}
	var chain ir.Stmt = nop
	for fi := st.NumFields() - 1; fi >= 0; fi-- {
		f := st.Field(fi)
		then := nop
		if wi := wasmSlot[fi]; wi >= 0 {
			var fieldIR ir.Type
			if wi < len(wasmFields) {
				fieldIR = wasmFields[wi].Type
			}
			fname := f.Name()
			if wi < len(wasmFields) {
				fname = wasmFields[wi].Name
			} else if fname == "_" {
				fname = fmt.Sprintf("_%d", fi)
			}
			if boxName, ptrIR, ok := scalarPtrStoreShape(f.Type(), fieldIR); ok {
				// *scalar fields store $go.ptr.*; reflect.New returns $go.box.*.
				// Normalize box|fat-ptr|null before struct.set (json EncodePointerString,
				// string-option Pointer*, RefUnmarshal *Ref).
				norm, stmts := g.normalizeBoxOrFatPtr(val, boxName, ptrIR)
				set := &ir.ExprStmt{X: &ir.Instr{
					Op: ir.OpStructSet, Type: sty, Field: fname,
					Args: []ir.Expr{&ir.Name{Raw: "s", Var: sv}, norm},
				}}
				then = &ir.Seq{Stmts: append(append([]ir.Stmt{}, stmts...), set, &ir.Return{})}
			} else {
				unboxed := g.unboxAnyToField(f.Type(), &ir.Name{Raw: "v", Var: val}, fieldIR)
				set := &ir.ExprStmt{X: &ir.Instr{
					Op: ir.OpStructSet, Type: sty, Field: fname,
					Args: []ir.Expr{&ir.Name{Raw: "s", Var: sv}, unboxed},
				}}
				then = &ir.Seq{Stmts: []ir.Stmt{set, &ir.Return{}}}
			}
		}
		chain = &ir.If{
			Cond: &ir.Instr{Op: ir.OpI32Eq, Args: []ir.Expr{
				&ir.Name{Raw: "i", Var: idx},
				&ir.Const{Op: ir.OpI32Const, I64: int64(fi)},
			}},
			Then: then,
			Else: &ir.Seq{Stmts: []ir.Stmt{chain}},
		}
	}
	body := &ir.Seq{Stmts: []ir.Stmt{
		&ir.VarDef{Var: sv},
		&ir.Assign{Lhs: []ir.Dest{{Name: "s", Var: sv}}, Rhs: &ir.Instr{
			Op: ir.OpRefCast, Type: sty, Args: []ir.Expr{&ir.Name{Raw: "data", Var: data}},
		}},
		chain,
		&ir.Return{},
	}}
	g.mod.Funcs = append(g.mod.Funcs, &ir.Func{
		Name:   name,
		Params: []*ir.Var{data, idx, val},
		Body:   body,
	})
	return name
}

func (g *gen) boxFieldToAny(ft types.Type, val ir.Expr) ir.Expr {
	anyT := &ir.Ref{Null: true, Heap: ir.HeapAny}
	asAny := func(ex ir.Expr) ir.Expr {
		return &ir.Instr{Op: ir.OpRefCast, Type: anyT, Args: []ir.Expr{ex}}
	}
	ft = types.Unalias(ft)
	// js.Value is externref; box it so Field(i) / Index can round-trip.
	if isJSValueType(ft) {
		g.ensureBoxExtern()
		return asAny(&ir.Instr{Op: ir.OpStructNew, Type: &ir.Ref{Named: "$go.box.extern"}, Args: []ir.Expr{val}})
	}
	switch u := ft.Underlying().(type) {
	case *types.Basic:
		switch u.Kind() {
		case types.Bool, types.Int, types.Int8, types.Int16, types.Int32,
			types.Uint, types.Uint8, types.Uint16, types.Uint32, types.Uintptr:
			return asAny(&ir.Instr{Op: ir.OpStructNew, Type: &ir.Ref{Named: "$go.box.i32"}, Args: []ir.Expr{val}})
		case types.Int64, types.Uint64:
			return asAny(&ir.Instr{Op: ir.OpStructNew, Type: &ir.Ref{Named: "$go.box.i64"}, Args: []ir.Expr{val}})
		case types.Float32:
			return asAny(&ir.Instr{Op: ir.OpStructNew, Type: &ir.Ref{Named: "$go.box.f32"}, Args: []ir.Expr{val}})
		case types.Float64:
			return asAny(&ir.Instr{Op: ir.OpStructNew, Type: &ir.Ref{Named: "$go.box.f64"}, Args: []ir.Expr{val}})
		case types.String:
			return asAny(val)
		}
	}
	return asAny(val)
}

// scalarPtrStoreShape reports whether ft is *scalar (incl. named basics like
// json.Ref) stored as $go.ptr.*, and which $go.box.* New uses for the pointee.
func scalarPtrStoreShape(ft types.Type, fieldIR ir.Type) (boxName string, ptrIR ir.Type, ok bool) {
	if ft == nil {
		return "", nil, false
	}
	p, isPtr := types.Unalias(ft).(*types.Pointer)
	if !isPtr {
		return "", nil, false
	}
	elem := types.Unalias(p.Elem())
	if n, isNamed := elem.(*types.Named); isNamed {
		elem = types.Unalias(n.Underlying())
	}
	b, isBasic := elem.(*types.Basic)
	if !isBasic {
		return "", nil, false
	}
	switch b.Kind() {
	case types.Bool, types.Int, types.Int8, types.Int16, types.Int32,
		types.Uint, types.Uint8, types.Uint16, types.Uint32, types.Uintptr:
		boxName = "$go.box.i32"
	case types.Int64, types.Uint64:
		boxName = "$go.box.i64"
	case types.Float32:
		boxName = "$go.box.f32"
	case types.Float64:
		boxName = "$go.box.f64"
	case types.String:
		boxName = "$go.box.string"
	default:
		return "", nil, false
	}
	ptrIR = fieldIR
	if ptrIR == nil {
		if t, err := mapTypeApprox(ft); err == nil {
			ptrIR = t
		}
	}
	if ptrIR == nil {
		return "", nil, false
	}
	// Only when the Wasm field is a fat pointer (not a shared struct/array ref).
	if r, isRef := ptrIR.(*ir.Ref); !isRef || !strings.HasPrefix(r.Named, "$go.ptr.") {
		return "", nil, false
	}
	return boxName, ptrIR, true
}

// normalizeBoxOrFatPtr converts reflect.New's $go.box.* or ValueOf(&x)'s
// $go.ptr.* (or null) into the fat-pointer shape struct fields store.
func (g *gen) normalizeBoxOrFatPtr(val *ir.Var, boxName string, ptrIR ir.Type) (ir.Expr, []ir.Stmt) {
	out, stmts, err := g.loadRecvPtrFromBoxOrFatPtr(val, ptrIR, boxName)
	if err != nil {
		// Fall back to a plain cast — same as unboxAnyToField.
		anyCast := &ir.Instr{Op: ir.OpRefCast, Type: ptrIR, Args: []ir.Expr{&ir.Name{Raw: "v", Var: val}}}
		return anyCast, nil
	}
	return out, stmts
}

// unboxAnyToField converts a boxed anyref (from reflect.Value.data) into the
// Wasm storage type stored in a struct/array field. fieldIR is the concrete
// Wasm field type when known (preferred for struct.set validation).
func (g *gen) unboxAnyToField(ft types.Type, val ir.Expr, fieldIR ir.Type) ir.Expr {
	if ft != nil {
		ft = types.Unalias(ft)
	}
	// js.Value is externref; unbox from $go.box.extern rather than casting anyref.
	if isJSValueType(ft) || fieldIR == ir.TypeExtern {
		g.ensureBoxExtern()
		box := &ir.Ref{Named: "$go.box.extern"}
		cast := &ir.Instr{Op: ir.OpRefCast, Type: box, Args: []ir.Expr{val}}
		return &ir.Instr{Op: ir.OpStructGet, Type: box, Field: "v", Args: []ir.Expr{cast}}
	}
	if ft != nil {
		switch u := ft.Underlying().(type) {
		case *types.Basic:
			switch u.Kind() {
			case types.Bool, types.Int, types.Int8, types.Int16, types.Int32,
				types.Uint, types.Uint8, types.Uint16, types.Uint32, types.Uintptr:
				box := &ir.Ref{Named: "$go.box.i32"}
				cast := &ir.Instr{Op: ir.OpRefCast, Type: box, Args: []ir.Expr{val}}
				return &ir.Instr{Op: ir.OpStructGet, Type: box, Field: "v", Args: []ir.Expr{cast}}
			case types.Int64, types.Uint64:
				box := &ir.Ref{Named: "$go.box.i64"}
				cast := &ir.Instr{Op: ir.OpRefCast, Type: box, Args: []ir.Expr{val}}
				return &ir.Instr{Op: ir.OpStructGet, Type: box, Field: "v", Args: []ir.Expr{cast}}
			case types.Float32:
				box := &ir.Ref{Named: "$go.box.f32"}
				cast := &ir.Instr{Op: ir.OpRefCast, Type: box, Args: []ir.Expr{val}}
				return &ir.Instr{Op: ir.OpStructGet, Type: box, Field: "v", Args: []ir.Expr{cast}}
			case types.Float64:
				box := &ir.Ref{Named: "$go.box.f64"}
				cast := &ir.Instr{Op: ir.OpRefCast, Type: box, Args: []ir.Expr{val}}
				return &ir.Instr{Op: ir.OpStructGet, Type: box, Field: "v", Args: []ir.Expr{cast}}
			case types.String:
				// Zero/New may pass $go.box.string; ValueOf passes $go.string.
				// ReflectString accepts box | fat-ptr | bare string (SetZero into
				// []string / [N]CallCheck; json PointerReceiver Unmarshal).
				want := fieldIR
				if want == nil {
					want = &ir.Ref{Named: "$go.string"}
				}
				g.ensureReflectString()
				return &ir.Instr{
					Op:   ir.OpCall,
					Func: "runtime.ReflectString",
					Type: want,
					Args: []ir.Expr{val},
				}
			}
		}
	}
	want := fieldIR
	if want == nil && ft != nil {
		var err error
		want, err = mapTypeApprox(ft)
		if err != nil || want == nil {
			want = &ir.Ref{Null: true, Heap: ir.HeapAny}
		}
	}
	if want == nil {
		want = &ir.Ref{Null: true, Heap: ir.HeapAny}
	}
	// Numeric Wasm fields still need unboxing when Go type was not *Basic
	// (e.g. defined int types already handled). If fieldIR is a num type,
	// unbox from the matching box.
	switch want {
	case ir.TypeI32:
		box := &ir.Ref{Named: "$go.box.i32"}
		cast := &ir.Instr{Op: ir.OpRefCast, Type: box, Args: []ir.Expr{val}}
		return &ir.Instr{Op: ir.OpStructGet, Type: box, Field: "v", Args: []ir.Expr{cast}}
	case ir.TypeI64:
		box := &ir.Ref{Named: "$go.box.i64"}
		cast := &ir.Instr{Op: ir.OpRefCast, Type: box, Args: []ir.Expr{val}}
		return &ir.Instr{Op: ir.OpStructGet, Type: box, Field: "v", Args: []ir.Expr{cast}}
	case ir.TypeF32:
		box := &ir.Ref{Named: "$go.box.f32"}
		cast := &ir.Instr{Op: ir.OpRefCast, Type: box, Args: []ir.Expr{val}}
		return &ir.Instr{Op: ir.OpStructGet, Type: box, Field: "v", Args: []ir.Expr{cast}}
	case ir.TypeF64:
		box := &ir.Ref{Named: "$go.box.f64"}
		cast := &ir.Instr{Op: ir.OpRefCast, Type: box, Args: []ir.Expr{val}}
		return &ir.Instr{Op: ir.OpStructGet, Type: box, Field: "v", Args: []ir.Expr{cast}}
	}
	return &ir.Instr{Op: ir.OpRefCast, Type: want, Args: []ir.Expr{val}}
}

func (g *gen) emitSliceExtra(tr *typeRec) ir.Expr {
	g.ensureExtraShapes()
	elemKey, elemT := g.elemOf(tr)
	if elemKey == "" {
		return &ir.Instr{Op: ir.OpRefNull, Type: &ir.Ref{Null: true, Named: "$go.object"}}
	}
	g.needTypeKey(elemKey)
	if et := g.types[elemKey]; et != nil && et.goType == nil {
		et.goType = elemT
	}
	indexFn := g.emitIndexFunc(tr)
	setIdxFn := g.emitSetIndexFunc(tr)
	lenFn := g.emitLenFunc(tr)
	var fixedN int64
	if tr.kind == KindArray && tr.goType != nil {
		if a, ok := tr.goType.Underlying().(*types.Array); ok {
			fixedN = a.Len()
		}
	}
	// type T []T: elem is this same type. Wasm constant inits forbid
	// global.get of self (and mutable globals cannot be referenced from
	// other globals' inits). Point elem at a stand-in; Kind/size paths used
	// by json cycle detection still see KindSlice on the outer descriptor.
	elemGlobal := "$go.type." + elemKey
	if elemKey == tr.key {
		elemGlobal = g.cyclicSliceElemStandIn()
	}
	args := []ir.Expr{
		&ir.Instr{Op: ir.OpGlobalGet, Global: elemGlobal},
		&ir.Instr{Op: ir.OpRefFunc, Func: indexFn},
		&ir.Instr{Op: ir.OpRefFunc, Func: setIdxFn},
		&ir.Instr{Op: ir.OpRefFunc, Func: lenFn},
	}
	// Arrays: Cap == Len. Slices: real .cap only when ReflectCallCap is live
	// (fmt hello/float never call Cap — avoid per-type $go.cap.* bloat).
	// Match frozen $go.extra.slice fields across Populate passes.
	slTd := g.mod.LookupType("$go.extra.slice")
	if extraHasField(slTd, "cap") {
		capFn := lenFn
		if tr.kind != KindArray && g.callsFunc("runtime.ReflectCallCap") {
			capFn = g.emitCapFunc(tr)
		}
		setLenFn := g.emitSetLenNop()
		if tr.kind != KindArray && g.callsFunc("runtime.ReflectCallSetLen") {
			setLenFn = g.emitSetLenFunc(tr)
		}
		args = append(args,
			&ir.Instr{Op: ir.OpRefFunc, Func: capFn},
			&ir.Instr{Op: ir.OpRefFunc, Func: setLenFn},
		)
	}
	if extraHasField(slTd, "addrIndex") {
		addrFn := g.sharedAddrFieldStub()
		if g.needsAddrField() {
			addrFn = g.emitAddrIndexFunc(tr)
		}
		args = append(args, &ir.Instr{Op: ir.OpRefFunc, Func: addrFn})
	}
	if extraHasField(slTd, "data") {
		dataFn := g.emitSliceDataNop()
		if tr.kind != KindArray && g.callsFunc("runtime.ReflectSliceData") {
			dataFn = g.emitSliceDataFunc(tr)
		}
		args = append(args, &ir.Instr{Op: ir.OpRefFunc, Func: dataFn})
	}
	args = append(args, &ir.Const{Op: ir.OpI32Const, I64: fixedN})
	return &ir.Instr{
		Op:   ir.OpStructNew,
		Type: &ir.Ref{Named: "$go.extra.slice"},
		Args: args,
	}
}

// cyclicSliceElemStandIn is a non-self $go.type.* for type T []T extras.
// Emitted before the recursive slice's own global so constant init is valid.
const cyclicSliceElemStandInName = "$go.type.__cyclic_elem"

func (g *gen) cyclicSliceElemStandIn() string {
	if g.mod.LookupGlobal(cyclicSliceElemStandInName) == nil {
		g.mod.Globals = append(g.mod.Globals, &ir.Global{
			Name: cyclicSliceElemStandInName,
			Typ:  &ir.Ref{Named: "$go.type"},
			Mut:  false,
			Init: &ir.Instr{
				Op:   ir.OpStructNew,
				Type: &ir.Ref{Named: "$go.type"},
				Args: []ir.Expr{
					&ir.Const{Op: ir.OpI32Const, I64: -1},
					&ir.Const{Op: ir.OpI32Const, I64: int64(KindInvalid)},
					&ir.Instr{Op: ir.OpRefNull, Type: &ir.Ref{Null: true, Named: "$go.string"}},
					&ir.Instr{Op: ir.OpRefNull, Type: &ir.Ref{Null: true, Named: "$go.object"}},
				},
			},
		})
	}
	return cyclicSliceElemStandInName
}

func (g *gen) elemOf(tr *typeRec) (string, types.Type) {
	if tr.goType != nil {
		switch u := tr.goType.Underlying().(type) {
		case *types.Slice:
			return TypeKey(u.Elem()), u.Elem()
		case *types.Array:
			return TypeKey(u.Elem()), u.Elem()
		case *types.Pointer:
			return TypeKey(u.Elem()), u.Elem()
		case *types.Map:
			return TypeKey(u.Elem()), u.Elem()
		}
	}
	if tr.kind == KindSlice || tr.kind == KindArray || tr.kind == KindPointer {
		if len(tr.key) > 2 && (tr.key[0] == '[' || tr.key[0] == '*') {
			// best-effort from key
		}
	}
	if tr.kind == KindSlice && len(tr.key) > 2 && tr.key[:2] == "[]" {
		ek := tr.key[2:]
		return ek, builtinType(ek)
	}
	if tr.kind == KindPointer && len(tr.key) > 1 && tr.key[0] == '*' {
		ek := tr.key[1:]
		return ek, builtinType(ek)
	}
	return "", nil
}

// emitAddrIndexFunc returns a fat pointer to element i of a slice/array so
// reflect.Value.Index(i).Addr().Interface().(*T) works for scalars/strings
// (json CallCheck pointer-receiver MarshalJSON).
func (g *gen) emitAddrIndexFunc(tr *typeRec) string {
	name := "$go.addrIndex." + sanitize(tr.key)
	if g.mod.LookupFunc(name) != nil {
		return name
	}
	g.ensureFatPtrRefTypes()
	g.ensureFatPtrScalarTypes()
	anyT := &ir.Ref{Null: true, Heap: ir.HeapAny}
	data := &ir.Var{Name: "data", Typ: anyT}
	idx := &ir.Var{Name: "i", Typ: ir.TypeI32}
	nullRet := &ir.Return{Results: []ir.Expr{&ir.Instr{Op: ir.OpRefNull, Type: anyT}}}

	var elemGo types.Type
	if tr.goType != nil {
		switch u := tr.goType.Underlying().(type) {
		case *types.Slice:
			elemGo = u.Elem()
		case *types.Array:
			elemGo = u.Elem()
		}
	}
	// Struct/array elems: the object/array ref is already *T (getIndex shape).
	if elemGo != nil && (isStruct(elemGo) || isArray(elemGo)) {
		// Reuse index (returns boxed object ref) as Addr data.
		indexFn := g.emitIndexFunc(tr)
		g.mod.Funcs = append(g.mod.Funcs, &ir.Func{
			Name:    name,
			Params:  []*ir.Var{data, idx},
			Results: []ir.Type{anyT},
			Body: &ir.Seq{Stmts: []ir.Stmt{
				&ir.Return{Results: []ir.Expr{&ir.Instr{
					Op:   ir.OpCall,
					Func: indexFn,
					Type: anyT,
					Args: []ir.Expr{
						&ir.Name{Raw: "data", Var: data},
						&ir.Name{Raw: "i", Var: idx},
					},
				}}},
			}},
		})
		return name
	}
	// Only scalars/strings get OpAddr fat ptrs. Fat-ptr elem.set accessors for
	// []any / []*T / iface arrays mis-type array.set (ref null any vs concrete
	// ref) and fail wasm validate — stub those; CallCheck is named string.
	elem := elemGo
	if elem != nil {
		if n, ok := types.Unalias(elem).(*types.Named); ok {
			elem = n.Underlying()
		}
	}
	if _, isBasic := elem.(*types.Basic); elemGo == nil || !isBasic {
		stub := g.sharedAddrFieldStub()
		g.mod.Funcs = append(g.mod.Funcs, &ir.Func{
			Name:    name,
			Params:  []*ir.Var{data, idx},
			Results: []ir.Type{anyT},
			Body: &ir.Seq{Stmts: []ir.Stmt{
				&ir.Return{Results: []ir.Expr{&ir.Instr{
					Op:   ir.OpCall,
					Func: stub,
					Type: anyT,
					Args: []ir.Expr{
						&ir.Name{Raw: "data", Var: data},
						&ir.Name{Raw: "i", Var: idx},
					},
				}}},
			}},
		})
		return name
	}

	kind := descFatPtrKind(elemGo)
	ptrTy := &ir.Ref{Named: "$go.ptr." + kind}

	if tr.kind == KindArray {
		arrName := g.arrayIRName(tr)
		if arrName == "" {
			g.mod.Funcs = append(g.mod.Funcs, &ir.Func{
				Name: name, Params: []*ir.Var{data, idx}, Results: []ir.Type{anyT},
				Body: &ir.Seq{Stmts: []ir.Stmt{nullRet}},
			})
			return name
		}
		aty := &ir.Ref{Named: arrName}
		av := &ir.Var{Name: "a", Typ: aty}
		addr := &ir.Instr{
			Op:   ir.OpAddr,
			Type: ptrTy,
			Str:  "elem",
			Args: []ir.Expr{&ir.Name{Raw: "a", Var: av}, &ir.Name{Raw: "i", Var: idx}},
		}
		g.mod.Funcs = append(g.mod.Funcs, &ir.Func{
			Name:    name,
			Params:  []*ir.Var{data, idx},
			Results: []ir.Type{anyT},
			Body: &ir.Seq{Stmts: []ir.Stmt{
				&ir.VarDef{Var: av},
				&ir.If{
					Cond: &ir.Instr{Op: ir.OpRefIsNull, Args: []ir.Expr{&ir.Name{Raw: "data", Var: data}}},
					Then: &ir.Seq{Stmts: []ir.Stmt{nullRet}},
					Else: &ir.Seq{Stmts: []ir.Stmt{
						&ir.Assign{Lhs: []ir.Dest{{Name: "a", Var: av}}, Rhs: &ir.Instr{
							Op: ir.OpRefCast, Type: aty, Args: []ir.Expr{&ir.Name{Raw: "data", Var: data}},
						}},
						&ir.Return{Results: []ir.Expr{&ir.Instr{
							Op: ir.OpRefCast, Type: anyT, Args: []ir.Expr{addr},
						}}},
					}},
				},
				&ir.Unreachable{},
			}},
		})
		return name
	}

	_, sliceName := g.sliceElemIR(tr)
	if sliceName == "" {
		g.mod.Funcs = append(g.mod.Funcs, &ir.Func{
			Name: name, Params: []*ir.Var{data, idx}, Results: []ir.Type{anyT},
			Body: &ir.Seq{Stmts: []ir.Stmt{nullRet}},
		})
		return name
	}
	sty := &ir.Ref{Named: sliceName}
	sv := &ir.Var{Name: "s", Typ: sty}
	// OpAddr Str:"elem" unwraps slice→array+off in RuntimeOps.
	addr := &ir.Instr{
		Op:   ir.OpAddr,
		Type: ptrTy,
		Str:  "elem",
		Args: []ir.Expr{&ir.Name{Raw: "s", Var: sv}, &ir.Name{Raw: "i", Var: idx}},
	}
	g.mod.Funcs = append(g.mod.Funcs, &ir.Func{
		Name:    name,
		Params:  []*ir.Var{data, idx},
		Results: []ir.Type{anyT},
		Body: &ir.Seq{Stmts: []ir.Stmt{
			&ir.VarDef{Var: sv},
			&ir.Assign{Lhs: []ir.Dest{{Name: "s", Var: sv}}, Rhs: &ir.Instr{
				Op: ir.OpRefCast, Type: sty, Args: []ir.Expr{&ir.Name{Raw: "data", Var: data}},
			}},
			&ir.Return{Results: []ir.Expr{&ir.Instr{
				Op: ir.OpRefCast, Type: anyT, Args: []ir.Expr{addr},
			}}},
		}},
	})
	return name
}

func (g *gen) emitIndexFunc(tr *typeRec) string {
	name := "$go.index." + sanitize(tr.key)
	if g.mod.LookupFunc(name) != nil {
		return name
	}
	anyT := &ir.Ref{Null: true, Heap: ir.HeapAny}
	data := &ir.Var{Name: "data", Typ: anyT}
	idx := &ir.Var{Name: "i", Typ: ir.TypeI32}

	// Arrays are bare Wasm array refs.
	if tr.kind == KindArray {
		return g.emitArrayIndexFunc(tr, name, data, idx, anyT)
	}

	elemT, sliceName := g.sliceElemIR(tr)
	if sliceName == "" {
		g.mod.Funcs = append(g.mod.Funcs, &ir.Func{
			Name: name, Params: []*ir.Var{data, idx}, Results: []ir.Type{anyT},
			Body: &ir.Seq{Stmts: []ir.Stmt{&ir.Return{Results: []ir.Expr{
				&ir.Instr{Op: ir.OpRefNull, Type: anyT},
			}}}},
		})
		return name
	}
	sty := &ir.Ref{Named: sliceName}
	sv := &ir.Var{Name: "s", Typ: sty}
	// slice.get → box
	get := &ir.Instr{Op: ir.OpSliceGet, Type: elemT, Args: []ir.Expr{
		&ir.Name{Raw: "s", Var: sv}, &ir.Name{Raw: "i", Var: idx},
	}}
	var elemGo types.Type
	if tr.goType != nil {
		if u, ok := tr.goType.Underlying().(*types.Slice); ok {
			elemGo = u.Elem()
		}
	}
	var boxed ir.Expr = get
	if elemGo != nil {
		boxed = g.boxFieldToAny(elemGo, get)
	} else {
		boxed = &ir.Instr{Op: ir.OpRefCast, Type: anyT, Args: []ir.Expr{get}}
	}
	g.mod.Funcs = append(g.mod.Funcs, &ir.Func{
		Name:    name,
		Params:  []*ir.Var{data, idx},
		Results: []ir.Type{anyT},
		Body: &ir.Seq{Stmts: []ir.Stmt{
			&ir.VarDef{Var: sv},
			&ir.Assign{Lhs: []ir.Dest{{Name: "s", Var: sv}}, Rhs: &ir.Instr{
				Op: ir.OpRefCast, Type: sty, Args: []ir.Expr{&ir.Name{Raw: "data", Var: data}},
			}},
			&ir.Return{Results: []ir.Expr{boxed}},
		}},
	})
	return name
}

func (g *gen) emitArrayIndexFunc(tr *typeRec, name string, data, idx *ir.Var, anyT ir.Type) string {
	arrName := g.arrayIRName(tr)
	nullRet := &ir.Return{Results: []ir.Expr{&ir.Instr{Op: ir.OpRefNull, Type: anyT}}}
	if arrName == "" {
		g.mod.Funcs = append(g.mod.Funcs, &ir.Func{
			Name: name, Params: []*ir.Var{data, idx}, Results: []ir.Type{anyT},
			Body: &ir.Seq{Stmts: []ir.Stmt{nullRet}},
		})
		return name
	}
	aty := &ir.Ref{Named: arrName}
	av := &ir.Var{Name: "a", Typ: aty}
	var elemGo types.Type
	if tr.goType != nil {
		if a, ok := tr.goType.Underlying().(*types.Array); ok {
			elemGo = a.Elem()
		}
	}
	getOp := ir.OpArrayGet
	switch arrName {
	case "$go.bytes":
		getOp = ir.OpArrayGetU
	case "$go.i16s":
		getOp = ir.OpArrayGetU
	}
	// Instr.Type is the ARRAY type (codegen typeIndexOf), matching lower.indexExpr.
	get := &ir.Instr{Op: getOp, Type: aty, Args: []ir.Expr{
		&ir.Name{Raw: "a", Var: av}, &ir.Name{Raw: "i", Var: idx},
	}}
	var boxed ir.Expr = get
	if elemGo != nil {
		boxed = g.boxFieldToAny(elemGo, get)
	} else {
		boxed = &ir.Instr{Op: ir.OpRefCast, Type: anyT, Args: []ir.Expr{get}}
	}
	g.mod.Funcs = append(g.mod.Funcs, &ir.Func{
		Name:    name,
		Params:  []*ir.Var{data, idx},
		Results: []ir.Type{anyT},
		Body: &ir.Seq{Stmts: []ir.Stmt{
			&ir.VarDef{Var: av},
			&ir.If{
				Cond: &ir.Instr{Op: ir.OpRefIsNull, Args: []ir.Expr{&ir.Name{Raw: "data", Var: data}}},
				Then: &ir.Seq{Stmts: []ir.Stmt{nullRet}},
				Else: &ir.Seq{Stmts: []ir.Stmt{
					&ir.Assign{Lhs: []ir.Dest{{Name: "a", Var: av}}, Rhs: &ir.Instr{
						Op: ir.OpRefCast, Type: aty, Args: []ir.Expr{&ir.Name{Raw: "data", Var: data}},
					}},
					&ir.Return{Results: []ir.Expr{boxed}},
				}},
			},
			&ir.Unreachable{},
		}},
	})
	return name
}

func (g *gen) emitSetIndexFunc(tr *typeRec) string {
	name := "$go.setIndex." + sanitize(tr.key)
	if g.mod.LookupFunc(name) != nil {
		return name
	}
	anyT := &ir.Ref{Null: true, Heap: ir.HeapAny}
	data := &ir.Var{Name: "data", Typ: anyT}
	idx := &ir.Var{Name: "i", Typ: ir.TypeI32}
	val := &ir.Var{Name: "v", Typ: anyT}

	// Arrays are bare Wasm array refs — sliceElemIR intentionally returns
	// empty for them; wire array.set here (json newAddressableValue / Unmarshal).
	if tr.kind == KindArray {
		return g.emitArraySetIndexFunc(tr, name, data, idx, val, anyT)
	}

	elemIR, sliceName := g.sliceElemIR(tr)
	if sliceName == "" {
		g.mod.Funcs = append(g.mod.Funcs, &ir.Func{
			Name: name, Params: []*ir.Var{data, idx, val},
			Body: &ir.Seq{Stmts: []ir.Stmt{&ir.Return{}}},
		})
		return name
	}
	g.ensureSliceHeaderMutable(sliceName)
	sty := &ir.Ref{Named: sliceName}
	sv := &ir.Var{Name: "s", Typ: sty}
	var elemGo types.Type
	if tr.goType != nil {
		if u, ok := tr.goType.Underlying().(*types.Slice); ok {
			elemGo = u.Elem()
		}
	}
	var store ir.Expr = &ir.Name{Raw: "v", Var: val}
	if elemGo != nil {
		store = g.unboxAnyToField(elemGo, store, elemIR)
	} else if elemIR != nil {
		store = g.unboxAnyToField(nil, store, elemIR)
	}
	// Prefer high-level slice.set; RuntimeOps expands to array.set.
	g.mod.Funcs = append(g.mod.Funcs, &ir.Func{
		Name:   name,
		Params: []*ir.Var{data, idx, val},
		Body: &ir.Seq{Stmts: []ir.Stmt{
			&ir.VarDef{Var: sv},
			&ir.Assign{Lhs: []ir.Dest{{Name: "s", Var: sv}}, Rhs: &ir.Instr{
				Op: ir.OpRefCast, Type: sty, Args: []ir.Expr{&ir.Name{Raw: "data", Var: data}},
			}},
			&ir.ExprStmt{X: &ir.Instr{
				Op:   ir.OpSliceSet,
				Type: sty,
				Args: []ir.Expr{
					&ir.Name{Raw: "s", Var: sv},
					&ir.Name{Raw: "i", Var: idx},
					store,
				},
			}},
			&ir.Return{},
		}},
	})
	return name
}

func (g *gen) emitArraySetIndexFunc(tr *typeRec, name string, data, idx, val *ir.Var, anyT ir.Type) string {
	arrName := g.arrayIRName(tr)
	if arrName == "" {
		g.mod.Funcs = append(g.mod.Funcs, &ir.Func{
			Name: name, Params: []*ir.Var{data, idx, val},
			Body: &ir.Seq{Stmts: []ir.Stmt{&ir.Return{}}},
		})
		return name
	}
	aty := &ir.Ref{Named: arrName}
	av := &ir.Var{Name: "a", Typ: aty}
	var elemGo types.Type
	var elemIR ir.Type
	if tr.goType != nil {
		if a, ok := tr.goType.Underlying().(*types.Array); ok {
			elemGo = a.Elem()
		}
	}
	// Storage width for unbox: i8/i16 arrays still take i32 values at array.set.
	switch arrName {
	case "$go.bytes", "$go.i16s":
		elemIR = ir.TypeI32
	default:
		if elemGo != nil {
			if t, err := mapTypeApprox(elemGo); err == nil {
				elemIR = storageElemApprox(t)
			}
		}
	}
	var store ir.Expr = &ir.Name{Raw: "v", Var: val}
	if elemGo != nil {
		store = g.unboxAnyToField(elemGo, store, elemIR)
	} else if elemIR != nil {
		store = g.unboxAnyToField(nil, store, elemIR)
	}
	g.mod.Funcs = append(g.mod.Funcs, &ir.Func{
		Name:   name,
		Params: []*ir.Var{data, idx, val},
		Body: &ir.Seq{Stmts: []ir.Stmt{
			&ir.VarDef{Var: av},
			&ir.If{
				Cond: &ir.Instr{Op: ir.OpRefIsNull, Args: []ir.Expr{&ir.Name{Raw: "data", Var: data}}},
				Then: &ir.Seq{Stmts: []ir.Stmt{&ir.Return{}}},
				Else: &ir.Seq{Stmts: []ir.Stmt{
					&ir.Assign{Lhs: []ir.Dest{{Name: "a", Var: av}}, Rhs: &ir.Instr{
						Op: ir.OpRefCast, Type: aty, Args: []ir.Expr{&ir.Name{Raw: "data", Var: data}},
					}},
					&ir.ExprStmt{X: &ir.Instr{
						Op:   ir.OpArraySet,
						Type: aty,
						Args: []ir.Expr{
							&ir.Name{Raw: "a", Var: av},
							&ir.Name{Raw: "i", Var: idx},
							store,
						},
					}},
					&ir.Return{},
				}},
			},
			&ir.Unreachable{},
		}},
	})
	return name
}

func (g *gen) emitLenFunc(tr *typeRec) string {
	name := "$go.len." + sanitize(tr.key)
	if g.mod.LookupFunc(name) != nil {
		return name
	}
	anyT := &ir.Ref{Null: true, Heap: ir.HeapAny}
	data := &ir.Var{Name: "data", Typ: anyT}
	zero := &ir.Return{Results: []ir.Expr{&ir.Const{Op: ir.OpI32Const, I64: 0}}}

	// Arrays are bare Wasm array refs — use array.len (not a slice header).
	if tr.kind == KindArray {
		arrName := g.arrayIRName(tr)
		if arrName == "" {
			g.mod.Funcs = append(g.mod.Funcs, &ir.Func{
				Name: name, Params: []*ir.Var{data}, Results: []ir.Type{ir.TypeI32},
				Body: &ir.Seq{Stmts: []ir.Stmt{zero}},
			})
			return name
		}
		aty := &ir.Ref{Named: arrName}
		av := &ir.Var{Name: "a", Typ: aty}
		g.mod.Funcs = append(g.mod.Funcs, &ir.Func{
			Name:    name,
			Params:  []*ir.Var{data},
			Results: []ir.Type{ir.TypeI32},
			Body: &ir.Seq{Stmts: []ir.Stmt{
				&ir.VarDef{Var: av},
				&ir.If{
					Cond: &ir.Instr{Op: ir.OpRefIsNull, Args: []ir.Expr{&ir.Name{Raw: "data", Var: data}}},
					Then: &ir.Seq{Stmts: []ir.Stmt{zero}},
					Else: &ir.Seq{Stmts: []ir.Stmt{
						&ir.Assign{Lhs: []ir.Dest{{Name: "a", Var: av}}, Rhs: &ir.Instr{
							Op: ir.OpRefCast, Type: aty, Args: []ir.Expr{&ir.Name{Raw: "data", Var: data}},
						}},
						&ir.Return{Results: []ir.Expr{&ir.Instr{
							Op: ir.OpArrayLen, Type: aty, Args: []ir.Expr{&ir.Name{Raw: "a", Var: av}},
						}}},
					}},
				},
				&ir.Unreachable{},
			}},
		})
		return name
	}

	_, sliceName := g.sliceElemIR(tr)
	if sliceName == "" {
		g.mod.Funcs = append(g.mod.Funcs, &ir.Func{
			Name: name, Params: []*ir.Var{data}, Results: []ir.Type{ir.TypeI32},
			Body: &ir.Seq{Stmts: []ir.Stmt{zero}},
		})
		return name
	}
	sty := &ir.Ref{Named: sliceName}
	sv := &ir.Var{Name: "s", Typ: sty}
	// Nil slices are a null data word; ref.cast to a non-nullable slice
	// header traps with illegal cast. Go's Len(nil) is 0.
	g.mod.Funcs = append(g.mod.Funcs, &ir.Func{
		Name:    name,
		Params:  []*ir.Var{data},
		Results: []ir.Type{ir.TypeI32},
		Body: &ir.Seq{Stmts: []ir.Stmt{
			&ir.VarDef{Var: sv},
			&ir.If{
				Cond: &ir.Instr{Op: ir.OpRefIsNull, Args: []ir.Expr{&ir.Name{Raw: "data", Var: data}}},
				Then: &ir.Seq{Stmts: []ir.Stmt{zero}},
				Else: &ir.Seq{Stmts: []ir.Stmt{
					&ir.Assign{Lhs: []ir.Dest{{Name: "s", Var: sv}}, Rhs: &ir.Instr{
						Op: ir.OpRefCast, Type: sty, Args: []ir.Expr{&ir.Name{Raw: "data", Var: data}},
					}},
					&ir.Return{Results: []ir.Expr{&ir.Instr{
						Op: ir.OpStructGet, Type: sty, Field: "len",
						Args: []ir.Expr{&ir.Name{Raw: "s", Var: sv}},
					}}},
				}},
			},
			&ir.Unreachable{},
		}},
	})
	return name
}

func (g *gen) emitSliceDataFunc(tr *typeRec) string {
	name := "$go.sliceData." + sanitize(tr.key)
	if g.mod.LookupFunc(name) != nil {
		return name
	}
	anyT := &ir.Ref{Null: true, Heap: ir.HeapAny}
	data := &ir.Var{Name: "data", Typ: anyT}
	nullRet := &ir.Return{Results: []ir.Expr{&ir.Instr{Op: ir.OpRefNull, Type: anyT}}}
	_, sliceName := g.sliceElemIR(tr)
	if sliceName == "" {
		g.mod.Funcs = append(g.mod.Funcs, &ir.Func{
			Name: name, Params: []*ir.Var{data}, Results: []ir.Type{anyT},
			Body: &ir.Seq{Stmts: []ir.Stmt{nullRet}},
		})
		return name
	}
	sty := &ir.Ref{Named: sliceName}
	sv := &ir.Var{Name: "s", Typ: sty}
	g.mod.Funcs = append(g.mod.Funcs, &ir.Func{
		Name:    name,
		Params:  []*ir.Var{data},
		Results: []ir.Type{anyT},
		Body: &ir.Seq{Stmts: []ir.Stmt{
			&ir.VarDef{Var: sv},
			&ir.If{
				Cond: &ir.Instr{Op: ir.OpRefIsNull, Args: []ir.Expr{&ir.Name{Raw: "data", Var: data}}},
				Then: &ir.Seq{Stmts: []ir.Stmt{nullRet}},
				Else: &ir.Seq{Stmts: []ir.Stmt{
					&ir.Assign{Lhs: []ir.Dest{{Name: "s", Var: sv}}, Rhs: &ir.Instr{
						Op: ir.OpRefCast, Type: sty, Args: []ir.Expr{&ir.Name{Raw: "data", Var: data}},
					}},
					&ir.Return{Results: []ir.Expr{&ir.Instr{
						Op: ir.OpRefCast, Type: anyT,
						Args: []ir.Expr{&ir.Instr{
							Op: ir.OpStructGet, Type: sty, Field: "data",
							Args: []ir.Expr{&ir.Name{Raw: "s", Var: sv}},
						}},
					}}},
				}},
			},
			&ir.Unreachable{},
		}},
	})
	return name
}

func (g *gen) emitSliceDataNop() string {
	const name = "$go.sliceData.nop"
	if g.mod.LookupFunc(name) != nil {
		return name
	}
	anyT := &ir.Ref{Null: true, Heap: ir.HeapAny}
	data := &ir.Var{Name: "data", Typ: anyT}
	g.mod.Funcs = append(g.mod.Funcs, &ir.Func{
		Name: name, Params: []*ir.Var{data}, Results: []ir.Type{anyT},
		Body: &ir.Seq{Stmts: []ir.Stmt{
			&ir.Return{Results: []ir.Expr{&ir.Instr{Op: ir.OpRefNull, Type: anyT}}},
		}},
	})
	return name
}

func (g *gen) emitCapFunc(tr *typeRec) string {
	name := "$go.cap." + sanitize(tr.key)
	if g.mod.LookupFunc(name) != nil {
		return name
	}
	anyT := &ir.Ref{Null: true, Heap: ir.HeapAny}
	data := &ir.Var{Name: "data", Typ: anyT}
	zero := &ir.Return{Results: []ir.Expr{&ir.Const{Op: ir.OpI32Const, I64: 0}}}
	// Arrays: Cap == Len == array.len (dedicated $go.cap.* so RefFunc type is $go.fn.cap).
	if tr.kind == KindArray {
		arrName := g.arrayIRName(tr)
		if arrName == "" {
			g.mod.Funcs = append(g.mod.Funcs, &ir.Func{
				Name: name, Params: []*ir.Var{data}, Results: []ir.Type{ir.TypeI32},
				Body: &ir.Seq{Stmts: []ir.Stmt{zero}},
			})
			return name
		}
		aty := &ir.Ref{Named: arrName}
		av := &ir.Var{Name: "a", Typ: aty}
		g.mod.Funcs = append(g.mod.Funcs, &ir.Func{
			Name:    name,
			Params:  []*ir.Var{data},
			Results: []ir.Type{ir.TypeI32},
			Body: &ir.Seq{Stmts: []ir.Stmt{
				&ir.VarDef{Var: av},
				&ir.If{
					Cond: &ir.Instr{Op: ir.OpRefIsNull, Args: []ir.Expr{&ir.Name{Raw: "data", Var: data}}},
					Then: &ir.Seq{Stmts: []ir.Stmt{zero}},
					Else: &ir.Seq{Stmts: []ir.Stmt{
						&ir.Assign{Lhs: []ir.Dest{{Name: "a", Var: av}}, Rhs: &ir.Instr{
							Op: ir.OpRefCast, Type: aty, Args: []ir.Expr{&ir.Name{Raw: "data", Var: data}},
						}},
						&ir.Return{Results: []ir.Expr{&ir.Instr{
							Op: ir.OpArrayLen, Type: aty, Args: []ir.Expr{&ir.Name{Raw: "a", Var: av}},
						}}},
					}},
				},
				&ir.Unreachable{},
			}},
		})
		return name
	}
	_, sliceName := g.sliceElemIR(tr)
	if sliceName == "" {
		g.mod.Funcs = append(g.mod.Funcs, &ir.Func{
			Name: name, Params: []*ir.Var{data}, Results: []ir.Type{ir.TypeI32},
			Body: &ir.Seq{Stmts: []ir.Stmt{zero}},
		})
		return name
	}
	sty := &ir.Ref{Named: sliceName}
	sv := &ir.Var{Name: "s", Typ: sty}
	g.mod.Funcs = append(g.mod.Funcs, &ir.Func{
		Name:    name,
		Params:  []*ir.Var{data},
		Results: []ir.Type{ir.TypeI32},
		Body: &ir.Seq{Stmts: []ir.Stmt{
			&ir.VarDef{Var: sv},
			&ir.If{
				Cond: &ir.Instr{Op: ir.OpRefIsNull, Args: []ir.Expr{&ir.Name{Raw: "data", Var: data}}},
				Then: &ir.Seq{Stmts: []ir.Stmt{zero}},
				Else: &ir.Seq{Stmts: []ir.Stmt{
					&ir.Assign{Lhs: []ir.Dest{{Name: "s", Var: sv}}, Rhs: &ir.Instr{
						Op: ir.OpRefCast, Type: sty, Args: []ir.Expr{&ir.Name{Raw: "data", Var: data}},
					}},
					&ir.Return{Results: []ir.Expr{&ir.Instr{
						Op: ir.OpStructGet, Type: sty, Field: "cap",
						Args: []ir.Expr{&ir.Name{Raw: "s", Var: sv}},
					}}},
				}},
			},
			&ir.Unreachable{},
		}},
	})
	return name
}

func (g *gen) emitSetLenNop() string {
	const stub = "$go.setLen.nop"
	if g.mod.LookupFunc(stub) != nil {
		return stub
	}
	anyT := &ir.Ref{Null: true, Heap: ir.HeapAny}
	data := &ir.Var{Name: "data", Typ: anyT}
	n := &ir.Var{Name: "n", Typ: ir.TypeI32}
	g.mod.Funcs = append(g.mod.Funcs, &ir.Func{
		Name: stub, Params: []*ir.Var{data, n},
		Body: &ir.Seq{Stmts: []ir.Stmt{&ir.Return{}}},
	})
	return stub
}

func (g *gen) emitSetLenFunc(tr *typeRec) string {
	if tr.kind == KindArray {
		return g.emitSetLenNop()
	}
	name := "$go.setLen." + sanitize(tr.key)
	if g.mod.LookupFunc(name) != nil {
		return name
	}
	anyT := &ir.Ref{Null: true, Heap: ir.HeapAny}
	data := &ir.Var{Name: "data", Typ: anyT}
	n := &ir.Var{Name: "n", Typ: ir.TypeI32}
	_, sliceName := g.sliceElemIR(tr)
	if sliceName == "" {
		g.mod.Funcs = append(g.mod.Funcs, &ir.Func{
			Name: name, Params: []*ir.Var{data, n},
			Body: &ir.Seq{Stmts: []ir.Stmt{&ir.Return{}}},
		})
		return name
	}
	g.ensureSliceHeaderMutable(sliceName)
	sty := &ir.Ref{Named: sliceName}
	sv := &ir.Var{Name: "s", Typ: sty}
	g.mod.Funcs = append(g.mod.Funcs, &ir.Func{
		Name:   name,
		Params: []*ir.Var{data, n},
		Body: &ir.Seq{Stmts: []ir.Stmt{
			&ir.VarDef{Var: sv},
			&ir.If{
				Cond: &ir.Instr{Op: ir.OpRefIsNull, Args: []ir.Expr{&ir.Name{Raw: "data", Var: data}}},
				Then: &ir.Seq{Stmts: []ir.Stmt{&ir.Return{}}},
				Else: &ir.Seq{Stmts: []ir.Stmt{
					&ir.Assign{Lhs: []ir.Dest{{Name: "s", Var: sv}}, Rhs: &ir.Instr{
						Op: ir.OpRefCast, Type: sty, Args: []ir.Expr{&ir.Name{Raw: "data", Var: data}},
					}},
					&ir.ExprStmt{X: &ir.Instr{
						Op: ir.OpStructSet, Type: sty, Field: "len",
						Args: []ir.Expr{
							&ir.Name{Raw: "s", Var: sv},
							&ir.Name{Raw: "n", Var: n},
						},
					}},
					&ir.Return{},
				}},
			},
			&ir.Unreachable{},
		}},
	})
	return name
}

// arrayIRName is the Wasm array type name for an array typeRec, or "".
// Must match lower.ensureArrayType: []byte/[N]byte → $go.bytes, etc.
func (g *gen) arrayIRName(tr *typeRec) string {
	if tr.goType == nil {
		return ""
	}
	a, ok := tr.goType.Underlying().(*types.Array)
	if !ok {
		return ""
	}
	elem := types.Unalias(a.Elem())
	if b, ok := elem.Underlying().(*types.Basic); ok {
		switch b.Kind() {
		case types.Int8, types.Uint8, types.Bool:
			g.mod.InternType(&ir.TypeDef{Name: "$go.bytes", Kind: ir.TypeArray, Elem: ir.TypeI8, ElemMut: true})
			return "$go.bytes"
		case types.Int16, types.Uint16:
			g.mod.InternType(&ir.TypeDef{Name: "$go.i16s", Kind: ir.TypeArray, Elem: ir.TypeI16, ElemMut: true})
			return "$go.i16s"
		}
	}
	elemIR, err := mapTypeApprox(elem)
	if err != nil {
		elemIR = &ir.Ref{Null: true, Heap: ir.HeapAny}
	}
	arrName := arrayNameForElem(elem, elemIR)
	g.mod.InternType(&ir.TypeDef{Name: arrName, Kind: ir.TypeArray, Elem: storageElemApprox(elemIR), ElemMut: true})
	return arrName
}

func (g *gen) ensureSliceHeaderMutable(sliceName string) {
	td := g.mod.LookupType(sliceName)
	if td == nil {
		return
	}
	for i := range td.Fields {
		switch td.Fields[i].Name {
		case "data", "off", "len", "cap":
			td.Fields[i].Mut = true
		}
	}
}

func (g *gen) sliceElemIR(tr *typeRec) (ir.Type, string) {
	if tr.goType == nil {
		return nil, ""
	}
	var elem types.Type
	switch u := tr.goType.Underlying().(type) {
	case *types.Slice:
		elem = u.Elem()
	case *types.Array:
		elem = u.Elem()
		// Arrays are bare array refs; treat like slice headerless — skip for M8.
		return nil, ""
	default:
		return nil, ""
	}
	// type T []T and []T (unnamed) share $go.slice.named.P.T in lower.mapSlice
	// so element stores type-check. Deriving via arrayNameForElem(mapTypeApprox(T))
	// yields $go.slice.go.slice.named.* — Len/Index then illegal-cast the real header.
	var namedRec *types.Named
	if n, ok := types.Unalias(tr.goType).(*types.Named); ok {
		if u, ok := n.Underlying().(*types.Slice); ok && namedSliceElemRefersApprox(n, u.Elem()) {
			namedRec = n
		}
	}
	if namedRec == nil {
		if n, ok := types.Unalias(elem).(*types.Named); ok {
			if u, ok := n.Underlying().(*types.Slice); ok && namedSliceElemRefersApprox(n, u.Elem()) {
				namedRec = n // []RecursiveSlice → same IR as RecursiveSlice
			}
		}
	}
	if namedRec != nil {
		sliceName := namedSliceTypeNameApprox(namedRec)
		arrName := "$go.array." + strings.TrimPrefix(sliceName, "$go.slice.")
		elemIR, err := mapTypeApprox(namedRec) // elem of []T / T is T
		if err != nil {
			elemIR = &ir.Ref{Null: true, Named: sliceName}
		}
		if g.mod.LookupType(arrName) == nil {
			g.mod.InternType(&ir.TypeDef{
				Name: arrName, Kind: ir.TypeArray,
				Elem: &ir.Ref{Null: true, Named: sliceName}, ElemMut: true,
			})
		}
		if td := g.mod.LookupType(sliceName); td == nil {
			g.mod.InternType(&ir.TypeDef{
				Name:  sliceName,
				Kind:  ir.TypeStruct,
				Super: "$go.object",
				Fields: []ir.Field{
					{Name: "data", Type: &ir.Ref{Named: arrName}, Mut: true},
					{Name: "off", Type: ir.TypeI32, Mut: true},
					{Name: "len", Type: ir.TypeI32, Mut: true},
					{Name: "cap", Type: ir.TypeI32, Mut: true},
				},
			})
		} else if len(td.Fields) == 0 {
			td.Fields = []ir.Field{
				{Name: "data", Type: &ir.Ref{Named: arrName}, Mut: true},
				{Name: "off", Type: ir.TypeI32, Mut: true},
				{Name: "len", Type: ir.TypeI32, Mut: true},
				{Name: "cap", Type: ir.TypeI32, Mut: true},
			}
		}
		g.ensureSliceHeaderMutable(sliceName)
		return elemIR, sliceName
	}
	// Match lower.ensureArrayType / sliceIRApprox: []byte → $go.bytes / $go.slice.i8.
	// mapTypeApprox(uint8) is i32 (Go value width), which wrongly picked
	// $go.slice.i32 and made ReflectCallLen/Index illegal-cast on real []byte.
	var elemIR ir.Type
	var arrName, sliceName string
	var storage ir.Type
	if b, ok := types.Unalias(elem).Underlying().(*types.Basic); ok {
		switch b.Kind() {
		case types.Int8, types.Uint8, types.Bool:
			// Storage is i8 in $go.bytes; Go value / SliceGet result is i32.
			elemIR = ir.TypeI32
			storage = ir.TypeI8
			arrName = "$go.bytes"
			sliceName = "$go.slice.i8"
		case types.Int16, types.Uint16:
			elemIR = ir.TypeI32
			storage = ir.TypeI16
			arrName = "$go.i16s"
			sliceName = "$go.slice.i16"
		}
	}
	if sliceName == "" {
		var err error
		elemIR, err = mapTypeApprox(elem)
		if err != nil {
			elemIR = &ir.Ref{Null: true, Heap: ir.HeapAny}
		}
		arrName = arrayNameForElem(elem, elemIR)
		sliceName = sliceNameFor(arrName)
		storage = storageElemApprox(elemIR)
	}
	// Ensure types exist (may already from lower).
	g.mod.InternType(&ir.TypeDef{Name: arrName, Kind: ir.TypeArray, Elem: storage, ElemMut: true})
	g.mod.InternType(&ir.TypeDef{
		Name:  sliceName,
		Kind:  ir.TypeStruct,
		Super: "$go.object",
		Fields: []ir.Field{
			{Name: "data", Type: &ir.Ref{Named: arrName}, Mut: true},
			{Name: "off", Type: ir.TypeI32, Mut: true},
			{Name: "len", Type: ir.TypeI32, Mut: true},
			{Name: "cap", Type: ir.TypeI32, Mut: true},
		},
	})
	g.ensureSliceHeaderMutable(sliceName)
	return elemIR, sliceName
}

func arrayNameFor(elemIR ir.Type) string {
	switch t := elemIR.(type) {
	case *ir.NumType:
		if t.Kind == ir.I8 {
			return "$go.bytes"
		}
		return "$go.array." + t.Kind.String()
	case *ir.Extern:
		// Match lower.arrayTypeName(extern) → $go.array.extern.
		return "$go.array.extern"
	case *ir.Ref:
		if t.Named != "" {
			// Match lower.arrayTypeName: strip leading $, keep dots
			// ($go.iface → $go.array.go.iface, not sanitize → go_iface).
			return "$go.array." + strings.TrimPrefix(t.Named, "$")
		}
	}
	return "$go.array.any"
}

// arrayNameForElem mirrors lower.ensureArrayType: *Struct elems use
// $go.array.ptr.* so make/append leave nulls and itab wrappers match methods.
func arrayNameForElem(elem types.Type, elemIR ir.Type) string {
	name := arrayNameFor(elemIR)
	if !isObjectPointerApprox(elem) {
		return name
	}
	if r, ok := elemIR.(*ir.Ref); ok && r.Named != "" {
		return "$go.array.ptr." + strings.TrimPrefix(r.Named, "$")
	}
	return "$go.array.ptr." + strings.TrimPrefix(name, "$go.array.")
}

// isObjectPointerApprox mirrors lower.isObjectPointer (*Struct / *[N]T as plain refs).
func isObjectPointerApprox(t types.Type) bool {
	p, ok := types.Unalias(t).Underlying().(*types.Pointer)
	if !ok {
		return false
	}
	elem := types.Unalias(p.Elem())
	switch e := elem.(type) {
	case *types.Named:
		switch e.Underlying().(type) {
		case *types.Struct, *types.Array:
			return true
		}
	case *types.Struct, *types.Array:
		return true
	}
	return false
}

func sliceNameFor(arrName string) string {
	switch arrName {
	case "$go.bytes":
		return "$go.slice.i8"
	case "$go.i16s":
		return "$go.slice.i16"
	}
	if strings.HasPrefix(arrName, "$go.array.") {
		return "$go.slice." + strings.TrimPrefix(arrName, "$go.array.")
	}
	return "$go.slice." + strings.TrimPrefix(arrName, "$")
}

func storageElemApprox(t ir.Type) ir.Type {
	if n, ok := t.(*ir.NumType); ok && n.Kind == ir.I32 {
		// byte/bool packed as i8 when in []byte — mapTypeApprox already returns i32 for uint8.
		// Prefer $go.bytes path via arrayNameFor when basic uint8.
	}
	return t
}

func (g *gen) emitPtrExtra(tr *typeRec) ir.Expr {
	g.ensureExtraShapes()
	elemKey, elemT := g.elemOf(tr)
	if elemKey == "" {
		return &ir.Instr{Op: ir.OpRefNull, Type: &ir.Ref{Null: true, Named: "$go.object"}}
	}
	g.needTypeKey(elemKey)
	if et := g.types[elemKey]; et != nil && et.goType == nil {
		et.goType = elemT
	}
	return &ir.Instr{
		Op:   ir.OpStructNew,
		Type: &ir.Ref{Named: "$go.extra.ptr"},
		Args: []ir.Expr{
			&ir.Instr{Op: ir.OpGlobalGet, Global: "$go.type." + elemKey},
		},
	}
}

func (g *gen) emitMapExtra(tr *typeRec) ir.Expr {
	g.ensureExtraShapes()
	var keyT, elemT types.Type
	if tr.goType != nil {
		if m, ok := tr.goType.Underlying().(*types.Map); ok {
			keyT, elemT = m.Key(), m.Elem()
		}
	}
	if keyT == nil {
		return &ir.Instr{Op: ir.OpRefNull, Type: &ir.Ref{Null: true, Named: "$go.object"}}
	}
	kk, ek := TypeKey(keyT), TypeKey(elemT)
	g.needTypeKey(kk)
	g.needTypeKey(ek)
	if t := g.types[kk]; t != nil && t.goType == nil {
		t.goType = keyT
	}
	if t := g.types[ek]; t != nil && t.goType == nil {
		t.goType = elemT
	}
	return &ir.Instr{
		Op:   ir.OpStructNew,
		Type: &ir.Ref{Named: "$go.extra.map"},
		Args: []ir.Expr{
			&ir.Instr{Op: ir.OpGlobalGet, Global: "$go.type." + kk},
			&ir.Instr{Op: ir.OpGlobalGet, Global: "$go.type." + ek},
		},
	}
}

func (g *gen) emitFuncExtra(tr *typeRec) ir.Expr {
	nullObj := &ir.Instr{Op: ir.OpRefNull, Type: &ir.Ref{Null: true, Named: "$go.object"}}
	if tr.goType == nil {
		return nullObj
	}
	sig, ok := tr.goType.Underlying().(*types.Signature)
	if !ok {
		return nullObj
	}
	// fmt.Println never calls NumIn/In; skip $go.extra.func so inType/outType
	// ref.funcs and param type globals do not stay live via type inits.
	if !g.needsFuncParamAPI() {
		return nullObj
	}
	g.ensureFuncExtraShapes()
	var inTypes, outTypes []types.Type
	if sig.Params() != nil {
		for i := 0; i < sig.Params().Len(); i++ {
			pt := sig.Params().At(i).Type()
			inTypes = append(inTypes, pt)
			fk := TypeKey(pt)
			g.needTypeKey(fk)
			if t := g.types[fk]; t != nil && t.goType == nil {
				t.goType = pt
			}
		}
	}
	if sig.Results() != nil {
		for i := 0; i < sig.Results().Len(); i++ {
			rt := sig.Results().At(i).Type()
			outTypes = append(outTypes, rt)
			fk := TypeKey(rt)
			g.needTypeKey(fk)
			if t := g.types[fk]; t != nil && t.goType == nil {
				t.goType = rt
			}
		}
	}
	inFn := g.emitParamTypeFunc(tr, "in", inTypes)
	outFn := g.emitParamTypeFunc(tr, "out", outTypes)
	return &ir.Instr{
		Op:   ir.OpStructNew,
		Type: &ir.Ref{Named: "$go.extra.func"},
		Args: []ir.Expr{
			&ir.Const{Op: ir.OpI32Const, I64: int64(len(inTypes))},
			&ir.Const{Op: ir.OpI32Const, I64: int64(len(outTypes))},
			&ir.Instr{Op: ir.OpRefFunc, Func: inFn},
			&ir.Instr{Op: ir.OpRefFunc, Func: outFn},
		},
	}
}

func (g *gen) emitParamTypeFunc(tr *typeRec, which string, params []types.Type) string {
	name := "$go.func." + which + "Type." + sanitize(tr.key)
	if g.mod.LookupFunc(name) != nil {
		return name
	}
	idx := &ir.Var{Name: "i", Typ: ir.TypeI32}
	typeTy := &ir.Ref{Null: true, Named: "$go.type"}
	nullT := &ir.Instr{Op: ir.OpRefNull, Type: typeTy}
	var chain ir.Stmt = &ir.Return{Results: []ir.Expr{nullT}}
	for li := len(params) - 1; li >= 0; li-- {
		fk := TypeKey(params[li])
		g.needTypeKey(fk)
		chain = &ir.If{
			Cond: &ir.Instr{Op: ir.OpI32Eq, Args: []ir.Expr{
				&ir.Name{Raw: "i", Var: idx},
				&ir.Const{Op: ir.OpI32Const, I64: int64(li)},
			}},
			Then: &ir.Seq{Stmts: []ir.Stmt{&ir.Return{Results: []ir.Expr{
				&ir.Instr{Op: ir.OpGlobalGet, Global: "$go.type." + fk},
			}}}},
			Else: &ir.Seq{Stmts: []ir.Stmt{chain}},
		}
	}
	g.mod.Funcs = append(g.mod.Funcs, &ir.Func{
		Name:    name,
		Params:  []*ir.Var{idx},
		Results: []ir.Type{typeTy},
		Body:    &ir.Seq{Stmts: []ir.Stmt{chain, &ir.Unreachable{}}},
	})
	return name
}

func (g *gen) stringConstExpr(s string) ir.Expr {
	// Reuse one empty data segment for "" to avoid bloating modules that only
	// need a zero name fallback.
	litName := ""
	if s == "" {
		litName = "$descstr.empty"
		found := false
		for _, d := range g.mod.Data {
			if d.Name == litName {
				found = true
				break
			}
		}
		if !found {
			g.mod.Data = append(g.mod.Data, &ir.Data{Name: litName, Bytes: nil})
		}
	} else {
		litName = fmt.Sprintf("$descstr%d", len(g.mod.Data))
		g.mod.Data = append(g.mod.Data, &ir.Data{Name: litName, Bytes: []byte(s)})
	}
	data := &ir.Instr{Op: ir.OpArrayNewData, Type: &ir.Ref{Named: "$go.bytes"}, Data: litName}
	return &ir.Instr{
		Op:   ir.OpStructNew,
		Type: &ir.Ref{Named: "$go.string"},
		Args: []ir.Expr{
			data,
			&ir.Const{Op: ir.OpI32Const, I64: 0},
			&ir.Const{Op: ir.OpI32Const, I64: int64(len(s))},
		},
	}
}

func (g *gen) nameExpr(tr *typeRec) ir.Expr {
	// Keep name null in global init: Wasm constant expressions reject
	// array.new_data. Display names live in the packed $descname.tab blob;
	// runtime.ReflectTypeName looks them up by type id.
	return &ir.Instr{Op: ir.OpRefNull, Type: &ir.Ref{Null: true, Named: "$go.string"}}
}
