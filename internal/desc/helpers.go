package desc

import (
	"fmt"
	"go/types"
	"strings"

	"github.com/achille-roussel/wasmgc-go/internal/ir"
)

// fillReflectHelpers replaces empty bodies of runtime.Reflect* unpack helpers
// that reflect/reflectlite call (docs/design/05).
// namedDisplay reports whether n looks like "pkg.Type" / "main.T".
func namedDisplay(n string) bool {
	for i := 0; i < len(n); i++ {
		if n[i] == '.' {
			return true
		}
	}
	return false
}

func typeDisplayName(tr *typeRec) string {
	if tr == nil {
		return ""
	}
	if d := lookupNestedDisplay(tr.key); d != "" {
		return d
	}
	if tr.goType != nil {
		return goTypeDisplayName(tr.goType)
	}
	return tr.name
}

// goTypeDisplayName formats t for ReflectTypeName / %#v without depending on
// which go/types object was attached first. Signature parameter names vary
// across Info.Types map iteration (func(dec *T) vs func(*T)); using
// types.Type.String() for *func / []func made $descname.tab nondeterministic.
func goTypeDisplayName(t types.Type) string {
	if t == nil {
		return ""
	}
	t = types.Unalias(t)
	switch t := t.(type) {
	case *types.Named:
		obj := t.Obj()
		// Instantiated generics: include type args (issue49547 %T).
		// go/types.String uses Pkg.Path(); soft-suite module path is
		// "gotestcase" while //.out expects package name "main".
		if targs := t.TypeArgs(); targs != nil && targs.Len() > 0 {
			s := t.String()
			if obj != nil && obj.Pkg() != nil && obj.Pkg().Name() == "main" {
				if path := obj.Pkg().Path(); path != "" && path != "main" {
					s = strings.ReplaceAll(s, path+".", "main.")
				}
			}
			return s
		}
		if obj == nil {
			return t.String()
		}
		if pkg := obj.Pkg(); pkg != nil {
			if pkg.Name() == "main" {
				return "main." + obj.Name()
			}
			if pkg.Name() != "" {
				return pkg.Name() + "." + obj.Name()
			}
		}
		return obj.Name()
	case *types.Signature:
		// Omit parameter names (issue48645a wants "func(func(int) bool)"
		// not "func(fn func(int) bool)").
		return signatureDisplay(t)
	case *types.Pointer:
		return "*" + goTypeDisplayName(t.Elem())
	case *types.Slice:
		return "[]" + goTypeDisplayName(t.Elem())
	case *types.Array:
		return fmt.Sprintf("[%d]%s", t.Len(), goTypeDisplayName(t.Elem()))
	case *types.Map:
		return "map[" + goTypeDisplayName(t.Key()) + "]" + goTypeDisplayName(t.Elem())
	case *types.Chan:
		switch t.Dir() {
		case types.SendRecv:
			return "chan " + goTypeDisplayName(t.Elem())
		case types.SendOnly:
			return "chan<- " + goTypeDisplayName(t.Elem())
		case types.RecvOnly:
			return "<-chan " + goTypeDisplayName(t.Elem())
		}
	case *types.Interface:
		if t.Empty() {
			return "any"
		}
	}
	// Basics and leftover shapes: String is stable (no param names).
	return t.String()
}

// signatureDisplay formats a signature like reflect.Type.String / gc Type.String
// without parameter or result names.
func signatureDisplay(sig *types.Signature) string {
	q := func(p *types.Package) string {
		if p == nil {
			return ""
		}
		return p.Name()
	}
	var b strings.Builder
	b.WriteString("func(")
	if sig.Params() != nil {
		for i := 0; i < sig.Params().Len(); i++ {
			if i > 0 {
				b.WriteString(", ")
			}
			if sig.Variadic() && i == sig.Params().Len()-1 {
				b.WriteString("...")
				t := sig.Params().At(i).Type()
				if sl, ok := t.Underlying().(*types.Slice); ok {
					b.WriteString(types.TypeString(sl.Elem(), q))
				} else {
					b.WriteString(types.TypeString(t, q))
				}
			} else {
				pt := sig.Params().At(i).Type()
				// Named func types (fmt_test.Fn) must keep their name, not expand
				// to the underlying signature (TestSprintf %#v method expr).
				if _, named := types.Unalias(pt).(*types.Named); !named {
					if psig, ok := pt.Underlying().(*types.Signature); ok {
						b.WriteString(signatureDisplay(psig))
						continue
					}
				}
				b.WriteString(types.TypeString(pt, q))
			}
		}
	}
	b.WriteByte(')')
	if sig.Results() != nil && sig.Results().Len() > 0 {
		if sig.Results().Len() == 1 {
			rt := sig.Results().At(0).Type()
			b.WriteByte(' ')
			if _, named := types.Unalias(rt).(*types.Named); !named {
				if rsig, ok := rt.Underlying().(*types.Signature); ok {
					b.WriteString(signatureDisplay(rsig))
				} else {
					b.WriteString(types.TypeString(rt, q))
				}
			} else {
				b.WriteString(types.TypeString(rt, q))
			}
		} else {
			b.WriteString(" (")
			for i := 0; i < sig.Results().Len(); i++ {
				if i > 0 {
					b.WriteString(", ")
				}
				rt := sig.Results().At(i).Type()
				if _, named := types.Unalias(rt).(*types.Named); !named {
					if rsig, ok := rt.Underlying().(*types.Signature); ok {
						b.WriteString(signatureDisplay(rsig))
					} else {
						b.WriteString(types.TypeString(rt, q))
					}
				} else {
					b.WriteString(types.TypeString(rt, q))
				}
			}
			b.WriteByte(')')
		}
	}
	return b.String()
}

func (g *gen) fillReflectHelpers() error {
	g.fillReflectType()
	g.fillReflectData()
	g.fillReflectTypeName()
	g.fillReflectExtra()
	g.fillReflectString()
	g.fillReflectIface()
	g.fillReflectIfaceFromData()
	g.fillReflectPackAny()
	g.fillReflectCallGetField()
	g.fillReflectCallSetField()
	g.fillReflectCallAddrField()
	g.fillReflectCallAddrIndex()
	g.fillReflectCallIndex()
	g.fillReflectCallSetIndex()
	g.fillReflectCallLen()
	g.fillReflectCallCap()
	g.fillReflectCallSetLen()
	g.fillReflectSliceData()
	g.fillReflectArrayLen()
	g.fillReflectStructNumField()
	g.installFieldMetaTables()
	g.fillReflectStructFieldType()
	g.fillReflectStructFieldName()
	g.fillReflectStructFieldTag()
	g.fillReflectStructFieldAnonymous()
	g.fillReflectFuncNumIn()
	g.fillReflectFuncNumOut()
	g.fillReflectFuncIn()
	g.fillReflectFuncOut()
	g.fillReflectFuncTypeMethods()
	g.fillReflectFieldByIndex()
	g.fillReflectChanLenCap()
	g.fillReflectSliceElem()
	g.fillReflectPtrElem()
	g.fillReflectMapKey()
	g.fillReflectMapElem()
	g.fillReflectUnboxI32()
	g.fillReflectUnboxI64()
	g.fillReflectUnboxF32()
	g.fillReflectUnboxF64()
	g.fillReflectComplex64()
	g.fillReflectComplex128()
	g.fillReflectSetComplex()
	g.fillReflectSetBoxI32()
	g.fillReflectSetBoxI64()
	g.fillReflectSetBoxF32()
	g.fillReflectSetBoxF64()
	g.fillReflectSetBoxString()
	g.fillReflectSetBoxRef()
	g.fillReflectNewRefBox()
	g.fillReflectUnboxRef()
	g.fillReflectFatPtrGet()
	g.fillReflectFatPtrSet()
	g.fillReflectNormalizeScalarPtr()
	g.fillReflectPtrRefOrKeep()
	g.fillReflectSliceOf()
	g.fillReflectArrayOf()
	g.fillReflectPointerTo()
	g.fillReflectMapOfEmpty()
	g.fillReflectTypeTable()
	g.fillReflectImplements()
	g.fillReflectNew()
	g.fillReflectMakeSlice()
	g.fillReflectSlice3()
	g.fillReflectBytesFromArray()
	g.fillReflectBytesFromSlice()
	if err := g.fillReflectMethodHelpers(); err != nil {
		return err
	}
	if err := g.fillReflectMakeFuncHelpers(); err != nil {
		return err
	}
	g.fillClosFuncPC()
	g.fillFatPtrBaseIndex()
	g.fillReflectDynDispatch()
	g.fillReflectAssignConvert()
	// Do not restore here: fillReflectChanLenCap may have rewritten
	// chanLenImpl after the start-of-Populate restore.
	g.stubUnusedDynReflect()
	return nil
}

// rewriteCall replaces name's body with a tail call to target, preserving the
// lowered parameter list so Value-by-value methods stay well-typed.
func (g *gen) rewriteCall(name, target string) {
	f := g.mod.LookupFunc(name)
	tf := g.mod.LookupFunc(target)
	if f == nil || tf == nil {
		return
	}
	args := make([]ir.Expr, 0, len(f.Params))
	for _, p := range f.Params {
		args = append(args, &ir.Name{Raw: p.Name, Var: p})
	}
	call := &ir.Instr{Op: ir.OpCall, Func: target, Args: args}
	var body ir.Region
	if len(f.Results) == 0 {
		body = &ir.Seq{Stmts: []ir.Stmt{
			&ir.Assign{Rhs: call},
			&ir.Return{},
		}}
	} else {
		body = &ir.Seq{Stmts: []ir.Stmt{
			&ir.Return{Results: []ir.Expr{call}},
		}}
	}
	g.forceReplaceBody(name, f.Params, f.Results, body)
}

// fillReflectDynDispatch points Type/Value methods at dyn-aware bodies when a
// constructor that can mint a runtime type is call-reachable.
func (g *gen) fillReflectDynDispatch() {
	if !g.needsDynReflect() {
		return
	}
	pairs := [][2]string{
		{"reflect.(*rtype).Elem", "reflect.(*rtype).elemDyn"},
		{"reflect.(*rtype).Key", "reflect.(*rtype).keyDyn"},
		{"reflect.(*rtype).Len", "reflect.(*rtype).lenTypeDyn"},
		{"reflect.(*rtype).NumField", "reflect.(*rtype).numFieldDyn"},
		{"reflect.(*rtype).Field", "reflect.(*rtype).fieldDyn"},
		{"reflect.TypeOf", "reflect.typeOfDyn"},
		{"reflect.ValueOf", "reflect.valueOfDyn"},
		{"reflect.Zero", "reflect.zeroDyn"},
		{"reflect.New", "reflect.newDynType"},
		{"reflect.MakeSlice", "reflect.makeSliceDyn"},
		{"reflect.Value.IsNil", "reflect.Value.isNilDyn"},
		{"reflect.Value.Interface", "reflect.Value.interfaceDyn"},
		{"reflect.Value.Elem", "reflect.Value.elemDyn"},
		{"reflect.Value.NumField", "reflect.Value.numFieldValueDyn"},
		{"reflect.Value.Field", "reflect.Value.fieldValueDyn"},
		{"reflect.Value.Len", "reflect.Value.lenDyn"},
		{"reflect.Value.Cap", "reflect.Value.capDyn"},
		{"reflect.Value.Index", "reflect.Value.indexDyn"},
		{"reflect.Value.dataWord", "reflect.Value.dataWordDyn"},
		{"reflect.Value.Bytes", "reflect.Value.bytesDyn"},
		{"reflect.Value.Addr", "reflect.Value.addrDyn"},
		{"reflect.Value.setSlot", "reflect.Value.setSlotDyn"},
		{"reflect.Value.Set", "reflect.Value.setDyn"},
		{"reflect.Value.SetLen", "reflect.Value.setLenDyn"},
		{"reflect.Value.Slice3", "reflect.Value.slice3Dyn"},
	}
	for _, p := range pairs {
		g.rewriteCall(p[0], p[1])
	}
}

// fillReflectAssignConvert installs real AssignableTo/ConvertibleTo when those
// APIs are called or a dynamic type can be minted. Source stays a size stub.
func (g *gen) fillReflectAssignConvert() {
	live := g.reachableFuncs()
	if g.needsDynReflect() || live["reflect.(*rtype).AssignableTo"] {
		g.rewriteCall("reflect.(*rtype).AssignableTo", "reflect.(*rtype).assignableToDyn")
	}
	if g.needsDynReflect() || live["reflect.(*rtype).ConvertibleTo"] {
		g.rewriteCall("reflect.(*rtype).ConvertibleTo", "reflect.(*rtype).convertibleToDyn")
	}
}

func (g *gen) replaceBody(name string, params []*ir.Var, results []ir.Type, body ir.Region) {
	f := g.mod.LookupFunc(name)
	if f == nil {
		// Do not invent helpers into empty_main / println — only fill when
		// the rewrite runtime decl survived linking.
		return
	}
	if !emptyBody(f) {
		return
	}
	f.Params = params
	f.Results = results
	f.Body = body
}

func (g *gen) forceReplaceBody(name string, params []*ir.Var, results []ir.Type, body ir.Region) {
	f := g.mod.LookupFunc(name)
	if f == nil {
		return
	}
	f.Params = params
	f.Results = results
	f.Locals = nil
	f.Body = body
}

func emptyBody(f *ir.Func) bool {
	if f == nil || f.Body == nil {
		return true
	}
	seq, ok := f.Body.(*ir.Seq)
	return ok && len(seq.Stmts) == 0
}

func (g *gen) fillReflectType() {
	name := "runtime.ReflectType"
	ifaceTy := &ir.Ref{Null: true, Named: "$go.iface"}
	itabTy := &ir.Ref{Named: "$go.itab"}
	i := &ir.Var{Name: "i", Typ: ifaceTy}
	itab := &ir.Var{Name: "itab", Typ: itabTy}
	body := &ir.Seq{Stmts: []ir.Stmt{
		&ir.VarDef{Var: itab},
		&ir.If{
			Cond: &ir.Instr{Op: ir.OpRefIsNull, Args: []ir.Expr{&ir.Name{Raw: "i", Var: i}}},
			Then: &ir.Seq{Stmts: []ir.Stmt{&ir.Return{Results: []ir.Expr{
				&ir.Instr{Op: ir.OpRefNull, Type: &ir.Ref{Null: true, Named: "$go.type"}},
			}}}},
			Else: &ir.Seq{Stmts: []ir.Stmt{
				&ir.Assign{Lhs: []ir.Dest{{Name: "itab", Var: itab}}, Rhs: &ir.Instr{
					Op: ir.OpStructGet, Type: ifaceTy, Field: "itab",
					Args: []ir.Expr{&ir.Name{Raw: "i", Var: i}},
				}},
				&ir.Return{Results: []ir.Expr{&ir.Instr{
					Op: ir.OpStructGet, Type: itabTy, Field: "type",
					Args: []ir.Expr{&ir.Name{Raw: "itab", Var: itab}},
				}}},
			}},
		},
		&ir.Unreachable{},
	}}
	g.replaceBody(name, []*ir.Var{i}, []ir.Type{&ir.Ref{Null: true, Named: "$go.type"}}, body)
}

func (g *gen) fillReflectData() {
	name := "runtime.ReflectData"
	ifaceTy := &ir.Ref{Null: true, Named: "$go.iface"}
	anyT := &ir.Ref{Null: true, Heap: ir.HeapAny}
	i := &ir.Var{Name: "i", Typ: ifaceTy}
	body := &ir.Seq{Stmts: []ir.Stmt{
		&ir.If{
			Cond: &ir.Instr{Op: ir.OpRefIsNull, Args: []ir.Expr{&ir.Name{Raw: "i", Var: i}}},
			Then: &ir.Seq{Stmts: []ir.Stmt{&ir.Return{Results: []ir.Expr{
				&ir.Instr{Op: ir.OpRefNull, Type: anyT},
			}}}},
			Else: &ir.Seq{Stmts: []ir.Stmt{&ir.Return{Results: []ir.Expr{&ir.Instr{
				Op: ir.OpStructGet, Type: ifaceTy, Field: "data",
				Args: []ir.Expr{&ir.Name{Raw: "i", Var: i}},
			}}}}},
		},
		&ir.Unreachable{},
	}}
	g.replaceBody(name, []*ir.Var{i}, []ir.Type{anyT}, body)
}

func (g *gen) fillReflectTypeName() {
	name := "runtime.ReflectTypeName"
	if g.mod.LookupFunc(name) == nil || !emptyBody(g.mod.LookupFunc(name)) {
		return
	}
	// Descriptor .name stays null (array.new_data is illegal in global
	// const exprs). Pack id→name records into one data blob and scan it
	// so hello does not pay a per-type if-chain (~8 KiB of wasm).
	type idName struct {
		id   int32
		name string
	}
	var entries []idName
	for _, tr := range g.types {
		if tr == nil || !tr.descOK || tr.id < 0 {
			continue
		}
		n := typeDisplayName(tr)
		if n == "" {
			continue
		}
		// Named pkg.Type, funcs, and chans (fmt %#v / Type.String / recover2).
		if !namedDisplay(n) && !strings.HasPrefix(n, "func(") && n != "func()" &&
			!strings.HasPrefix(n, "chan ") && n != "chan" && !strings.HasPrefix(n, "<-chan ") && !strings.HasPrefix(n, "chan<- ") {
			continue
		}
		entries = append(entries, idName{id: tr.id, name: n})
	}
	for i := 0; i < len(entries); i++ {
		for j := i + 1; j < len(entries); j++ {
			if entries[j].id < entries[i].id {
				entries[i], entries[j] = entries[j], entries[i]
			}
		}
	}
	packed := make([]idNameRec, len(entries))
	for i, e := range entries {
		packed[i] = idNameRec{id: e.id, name: e.name}
	}
	g.installTypeNameTable(packed)
	g.emitTypeNameLoad32()

	typeTy := &ir.Ref{Null: true, Named: "$go.type"}
	strTy := &ir.Ref{Named: "$go.string"}
	bytesTy := &ir.Ref{Named: "$go.bytes"}
	t := &ir.Var{Name: "t", Typ: typeTy}
	id := &ir.Var{Name: "id", Typ: ir.TypeI32}
	blob := &ir.Var{Name: "blob", Typ: bytesTy}
	off := &ir.Var{Name: "off", Typ: ir.TypeI32}
	idx := &ir.Var{Name: "i", Typ: ir.TypeI32}
	n := &ir.Var{Name: "n", Typ: ir.TypeI32}
	rid := &ir.Var{Name: "rid", Typ: ir.TypeI32}
	rlen := &ir.Var{Name: "rlen", Typ: ir.TypeI32}

	load := func(at ir.Expr) ir.Expr {
		return &ir.Instr{Op: ir.OpCall, Func: typeNameLoad32, Args: []ir.Expr{
			&ir.Name{Raw: "blob", Var: blob},
			at,
		}}
	}

	loopBody := &ir.Seq{Stmts: []ir.Stmt{
		&ir.Br{Label: "$tn.break", Cond: &ir.Instr{Op: ir.OpI32GeU, Args: []ir.Expr{
			&ir.Name{Raw: "i", Var: idx},
			&ir.Name{Raw: "n", Var: n},
		}}},
		&ir.Assign{Lhs: []ir.Dest{{Name: "rid", Var: rid}}, Rhs: load(&ir.Name{Raw: "off", Var: off})},
		&ir.Assign{Lhs: []ir.Dest{{Name: "rlen", Var: rlen}}, Rhs: load(&ir.Instr{Op: ir.OpI32Add, Args: []ir.Expr{
			&ir.Name{Raw: "off", Var: off},
			&ir.Const{Op: ir.OpI32Const, I64: 4},
		}})},
		&ir.If{
			Cond: &ir.Instr{Op: ir.OpI32Eq, Args: []ir.Expr{
				&ir.Name{Raw: "rid", Var: rid},
				&ir.Name{Raw: "id", Var: id},
			}},
			Then: &ir.Seq{Stmts: []ir.Stmt{&ir.Return{Results: []ir.Expr{
				&ir.Instr{
					Op:   ir.OpStructNew,
					Type: strTy,
					Args: []ir.Expr{
						&ir.Name{Raw: "blob", Var: blob},
						&ir.Instr{Op: ir.OpI32Add, Args: []ir.Expr{
							&ir.Name{Raw: "off", Var: off},
							&ir.Const{Op: ir.OpI32Const, I64: 8},
						}},
						&ir.Name{Raw: "rlen", Var: rlen},
					},
				},
			}}}},
			Else: &ir.Seq{},
		},
		&ir.Assign{Lhs: []ir.Dest{{Name: "off", Var: off}}, Rhs: &ir.Instr{Op: ir.OpI32Add, Args: []ir.Expr{
			&ir.Name{Raw: "off", Var: off},
			&ir.Instr{Op: ir.OpI32Add, Args: []ir.Expr{
				&ir.Const{Op: ir.OpI32Const, I64: 8},
				&ir.Name{Raw: "rlen", Var: rlen},
			}},
		}}},
		&ir.Assign{Lhs: []ir.Dest{{Name: "i", Var: idx}}, Rhs: &ir.Instr{Op: ir.OpI32Add, Args: []ir.Expr{
			&ir.Name{Raw: "i", Var: idx},
			&ir.Const{Op: ir.OpI32Const, I64: 1},
		}}},
		&ir.Br{Label: "$tn.loop"},
	}}

	body := &ir.Seq{Stmts: []ir.Stmt{
		&ir.VarDef{Var: id},
		&ir.VarDef{Var: blob},
		&ir.VarDef{Var: off},
		&ir.VarDef{Var: idx},
		&ir.VarDef{Var: n},
		&ir.VarDef{Var: rid},
		&ir.VarDef{Var: rlen},
		&ir.If{
			Cond: &ir.Instr{Op: ir.OpRefIsNull, Args: []ir.Expr{&ir.Name{Raw: "t", Var: t}}},
			Then: &ir.Seq{Stmts: []ir.Stmt{&ir.Return{Results: []ir.Expr{g.stringConstExpr("")}}}},
			Else: &ir.Seq{Stmts: []ir.Stmt{
				&ir.Assign{Lhs: []ir.Dest{{Name: "id", Var: id}}, Rhs: &ir.Instr{
					Op: ir.OpStructGet, Type: &ir.Ref{Named: "$go.type"}, Field: "id",
					Args: []ir.Expr{&ir.Name{Raw: "t", Var: t}},
				}},
				&ir.Assign{Lhs: []ir.Dest{{Name: "blob", Var: blob}}, Rhs: &ir.Instr{
					Op: ir.OpArrayNewData, Type: bytesTy, Data: typeNameTable,
				}},
				&ir.Assign{Lhs: []ir.Dest{{Name: "n", Var: n}}, Rhs: load(&ir.Const{Op: ir.OpI32Const, I64: 0})},
				&ir.Assign{Lhs: []ir.Dest{{Name: "off", Var: off}}, Rhs: &ir.Const{Op: ir.OpI32Const, I64: 4}},
				&ir.Assign{Lhs: []ir.Dest{{Name: "i", Var: idx}}, Rhs: &ir.Const{Op: ir.OpI32Const, I64: 0}},
				&ir.Block{Name: "$tn.break", Body: &ir.Seq{Stmts: []ir.Stmt{
					&ir.Loop{Name: "$tn.loop", Body: loopBody},
				}}},
				&ir.Return{Results: []ir.Expr{g.stringConstExpr("")}},
			}},
		},
		&ir.Unreachable{},
	}}
	g.replaceBody(name, []*ir.Var{t}, []ir.Type{strTy}, body)
}

func (g *gen) fillReflectExtra() {
	name := "runtime.ReflectExtra"
	typeTy := &ir.Ref{Null: true, Named: "$go.type"}
	anyT := &ir.Ref{Null: true, Heap: ir.HeapAny}
	t := &ir.Var{Name: "t", Typ: typeTy}
	body := &ir.Seq{Stmts: []ir.Stmt{
		&ir.If{
			Cond: &ir.Instr{Op: ir.OpRefIsNull, Args: []ir.Expr{&ir.Name{Raw: "t", Var: t}}},
			Then: &ir.Seq{Stmts: []ir.Stmt{&ir.Return{Results: []ir.Expr{
				&ir.Instr{Op: ir.OpRefNull, Type: anyT},
			}}}},
			Else: &ir.Seq{Stmts: []ir.Stmt{&ir.Return{Results: []ir.Expr{&ir.Instr{
				Op: ir.OpRefCast, Type: anyT,
				Args: []ir.Expr{&ir.Instr{
					Op: ir.OpStructGet, Type: &ir.Ref{Named: "$go.type"}, Field: "extra",
					Args: []ir.Expr{&ir.Name{Raw: "t", Var: t}},
				}},
			}}}}},
		},
		&ir.Unreachable{},
	}}
	g.replaceBody(name, []*ir.Var{t}, []ir.Type{anyT}, body)
}

func (g *gen) fillReflectString() {
	name := "runtime.ReflectString"
	if g.mod.LookupFunc(name) == nil || !emptyBody(g.mod.LookupFunc(name)) {
		return
	}
	// New(string).Elem() stores $go.box.string; ValueOf(&s).Elem() stores $go.ptr.ref;
	// plain iface data may already be $go.string.
	g.ensureBoxString()
	g.ensureFatPtrRefTypes()
	anyT := &ir.Ref{Null: true, Heap: ir.HeapAny}
	strTy := &ir.Ref{Named: "$go.string"}
	d := &ir.Var{Name: "data", Typ: anyT}
	boxTy := &ir.Ref{Named: "$go.box.string"}
	ptrTy := &ir.Ref{Named: "$go.ptr.ref"}
	classTy := &ir.Ref{Named: "$go.class.ref"}
	bv := &ir.Var{Name: "b", Typ: boxTy}
	p := &ir.Var{Name: "p", Typ: ptrTy}
	cl := &ir.Var{Name: "cl", Typ: classTy}
	castStr := &ir.Seq{Stmts: []ir.Stmt{&ir.Return{Results: []ir.Expr{&ir.Instr{
		Op: ir.OpRefCast, Type: strTy, Args: []ir.Expr{&ir.Name{Raw: "data", Var: d}},
	}}}}}
	ptrBranch := &ir.Seq{Stmts: []ir.Stmt{
		&ir.VarDef{Var: p},
		&ir.VarDef{Var: cl},
		&ir.If{
			Cond: &ir.Instr{Op: ir.OpRefTest, Type: ptrTy, Args: []ir.Expr{&ir.Name{Raw: "data", Var: d}}},
			Then: &ir.Seq{Stmts: []ir.Stmt{
				&ir.Assign{Lhs: []ir.Dest{{Name: "p", Var: p}}, Rhs: &ir.Instr{
					Op: ir.OpRefCast, Type: ptrTy, Args: []ir.Expr{&ir.Name{Raw: "data", Var: d}},
				}},
				&ir.Assign{Lhs: []ir.Dest{{Name: "cl", Var: cl}}, Rhs: &ir.Instr{
					Op: ir.OpStructGet, Type: ptrTy, Field: "class",
					Args: []ir.Expr{&ir.Name{Raw: "p", Var: p}},
				}},
				&ir.Return{Results: []ir.Expr{&ir.Instr{
					Op: ir.OpRefCast, Type: strTy,
					Args: []ir.Expr{&ir.Instr{
						Op: ir.OpCallRef, Type: &ir.Ref{Named: "$go.get.ref"},
						Args: []ir.Expr{
							&ir.Instr{Op: ir.OpStructGet, Type: ptrTy, Field: "base", Args: []ir.Expr{&ir.Name{Raw: "p", Var: p}}},
							&ir.Instr{Op: ir.OpStructGet, Type: ptrTy, Field: "index", Args: []ir.Expr{&ir.Name{Raw: "p", Var: p}}},
							&ir.Instr{Op: ir.OpStructGet, Type: classTy, Field: "get", Args: []ir.Expr{&ir.Name{Raw: "cl", Var: cl}}},
						},
					}},
				}}},
			}},
			Else: castStr,
		},
	}}
	elseBody := &ir.Seq{Stmts: []ir.Stmt{
		&ir.VarDef{Var: bv},
		&ir.If{
			Cond: &ir.Instr{Op: ir.OpRefTest, Type: boxTy, Args: []ir.Expr{&ir.Name{Raw: "data", Var: d}}},
			Then: &ir.Seq{Stmts: []ir.Stmt{
				&ir.Assign{Lhs: []ir.Dest{{Name: "b", Var: bv}}, Rhs: &ir.Instr{
					Op: ir.OpRefCast, Type: boxTy, Args: []ir.Expr{&ir.Name{Raw: "data", Var: d}},
				}},
				&ir.Return{Results: []ir.Expr{&ir.Instr{
					Op: ir.OpStructGet, Type: boxTy, Field: "v",
					Args: []ir.Expr{&ir.Name{Raw: "b", Var: bv}},
				}}},
			}},
			Else: ptrBranch,
		},
	}}
	body := &ir.Seq{Stmts: []ir.Stmt{
		&ir.If{
			Cond: &ir.Instr{Op: ir.OpRefIsNull, Args: []ir.Expr{&ir.Name{Raw: "data", Var: d}}},
			Then: &ir.Seq{Stmts: []ir.Stmt{&ir.Return{Results: []ir.Expr{g.stringConstExpr("")}}}},
			Else: elseBody,
		},
		&ir.Unreachable{},
	}}
	g.replaceBody(name, []*ir.Var{d}, []ir.Type{strTy}, body)
}

func (g *gen) fillReflectIface() {
	name := "runtime.ReflectIface"
	typeTy := &ir.Ref{Null: true, Named: "$go.type"}
	anyT := &ir.Ref{Null: true, Heap: ir.HeapAny}
	ifaceTy := &ir.Ref{Null: true, Named: "$go.iface"}
	itabTy := &ir.Ref{Named: "$go.itab"}
	typ := &ir.Var{Name: "typ", Typ: typeTy}
	data := &ir.Var{Name: "data", Typ: anyT}
	itab := &ir.Var{Name: "itab", Typ: itabTy}
	body := &ir.Seq{Stmts: []ir.Stmt{
		&ir.VarDef{Var: itab},
		&ir.If{
			Cond: &ir.Instr{Op: ir.OpRefIsNull, Args: []ir.Expr{&ir.Name{Raw: "typ", Var: typ}}},
			Then: &ir.Seq{Stmts: []ir.Stmt{&ir.Return{Results: []ir.Expr{
				&ir.Instr{Op: ir.OpRefNull, Type: ifaceTy},
			}}}},
			Else: &ir.Seq{Stmts: []ir.Stmt{
				&ir.Assign{Lhs: []ir.Dest{{Name: "itab", Var: itab}}, Rhs: &ir.Instr{
					Op: ir.OpStructNew, Type: itabTy,
					// $go.itab.type is non-null; typ is refnull after the guard.
					Args: []ir.Expr{&ir.Instr{
						Op:   ir.OpRefAsNonNull,
						Args: []ir.Expr{&ir.Name{Raw: "typ", Var: typ}},
					}},
				}},
				&ir.Return{Results: []ir.Expr{&ir.Instr{
					Op: ir.OpStructNew, Type: &ir.Ref{Named: "$go.iface"},
					Args: []ir.Expr{
						&ir.Name{Raw: "itab", Var: itab},
						&ir.Name{Raw: "data", Var: data},
					},
				}}},
			}},
		},
		&ir.Unreachable{},
	}}
	g.replaceBody(name, []*ir.Var{typ, data}, []ir.Type{ifaceTy}, body)
}

func (g *gen) fillReflectPackAny() {
	name := "runtime.ReflectPackAny"
	f := g.mod.LookupFunc(name)
	if f == nil || !emptyBody(f) {
		return
	}
	ifaceTy := &ir.Ref{Null: true, Named: "$go.iface"}
	anyT := &ir.Ref{Null: true, Heap: ir.HeapAny}
	i := &ir.Var{Name: "i", Typ: ifaceTy}
	// any and unsafe.Pointer are both anyref; return the iface ref as-is.
	body := &ir.Seq{Stmts: []ir.Stmt{
		&ir.Return{Results: []ir.Expr{&ir.Instr{
			Op: ir.OpRefCast, Type: anyT, Args: []ir.Expr{&ir.Name{Raw: "i", Var: i}},
		}}},
	}}
	g.replaceBody(name, []*ir.Var{i}, []ir.Type{anyT}, body)
}

func (g *gen) fillReflectIfaceFromData() {
	name := "runtime.ReflectIfaceFromData"
	anyT := &ir.Ref{Null: true, Heap: ir.HeapAny}
	ifaceTy := &ir.Ref{Null: true, Named: "$go.iface"}
	data := &ir.Var{Name: "data", Typ: anyT}
	g.ensureBoxRef()
	ifaceRef := &ir.Ref{Named: "$go.iface"}
	boxTy := &ir.Ref{Named: "$go.box.ref"}
	iv := &ir.Var{Name: "iv", Typ: ifaceRef}
	bv := &ir.Var{Name: "bv", Typ: boxTy}
	nullIface := &ir.Instr{Op: ir.OpRefNull, Type: ifaceTy}
	// Soft paths: New(interface{}).Elem() may be $go.box.ref; plain fields are
	// $go.iface. Wrong shapes used to illegal-cast (json CompactBig / Elem).
	body := &ir.Seq{Stmts: []ir.Stmt{
		&ir.VarDef{Var: iv},
		&ir.VarDef{Var: bv},
		&ir.If{
			Cond: &ir.Instr{Op: ir.OpRefIsNull, Args: []ir.Expr{&ir.Name{Raw: "data", Var: data}}},
			Then: &ir.Seq{Stmts: []ir.Stmt{&ir.Return{Results: []ir.Expr{nullIface}}}},
			Else: &ir.Seq{Stmts: []ir.Stmt{
				&ir.If{
					Cond: &ir.Instr{Op: ir.OpRefTest, Type: ifaceRef, Args: []ir.Expr{&ir.Name{Raw: "data", Var: data}}},
					Then: &ir.Seq{Stmts: []ir.Stmt{&ir.Return{Results: []ir.Expr{&ir.Instr{
						Op: ir.OpRefCast, Type: ifaceTy, Args: []ir.Expr{&ir.Name{Raw: "data", Var: data}},
					}}}}},
					Else: &ir.Seq{Stmts: []ir.Stmt{
						&ir.If{
							Cond: &ir.Instr{Op: ir.OpRefTest, Type: boxTy, Args: []ir.Expr{&ir.Name{Raw: "data", Var: data}}},
							Then: &ir.Seq{Stmts: []ir.Stmt{
								&ir.Assign{Lhs: []ir.Dest{{Name: "bv", Var: bv}}, Rhs: &ir.Instr{
									Op: ir.OpRefCast, Type: boxTy, Args: []ir.Expr{&ir.Name{Raw: "data", Var: data}},
								}},
								&ir.If{
									Cond: &ir.Instr{Op: ir.OpRefTest, Type: ifaceRef, Args: []ir.Expr{&ir.Instr{
										Op: ir.OpStructGet, Type: boxTy, Field: "v",
										Args: []ir.Expr{&ir.Name{Raw: "bv", Var: bv}},
									}}},
									Then: &ir.Seq{Stmts: []ir.Stmt{&ir.Return{Results: []ir.Expr{&ir.Instr{
										Op: ir.OpRefCast, Type: ifaceTy, Args: []ir.Expr{&ir.Instr{
											Op: ir.OpStructGet, Type: boxTy, Field: "v",
											Args: []ir.Expr{&ir.Name{Raw: "bv", Var: bv}},
										}},
									}}}}},
									Else: &ir.Seq{Stmts: []ir.Stmt{&ir.Return{Results: []ir.Expr{nullIface}}}},
								},
							}},
							Else: &ir.Seq{Stmts: []ir.Stmt{&ir.Return{Results: []ir.Expr{nullIface}}}},
						},
					}},
				},
			}},
		},
		&ir.Unreachable{},
	}}
	g.replaceBody(name, []*ir.Var{data}, []ir.Type{ifaceTy}, body)
}

func (g *gen) fillReflectCallGetField() {
	name := "runtime.ReflectCallGetField"
	// Only useful when $go.extra.struct exists; otherwise return null.
	anyT := &ir.Ref{Null: true, Heap: ir.HeapAny}
	extra := &ir.Var{Name: "extra", Typ: anyT}
	data := &ir.Var{Name: "data", Typ: anyT}
	i := &ir.Var{Name: "i", Typ: ir.TypeI32}
	if g.mod.LookupType("$go.extra.struct") == nil {
		g.replaceBody(name, []*ir.Var{extra, data, i}, []ir.Type{anyT}, &ir.Seq{Stmts: []ir.Stmt{
			&ir.Return{Results: []ir.Expr{&ir.Instr{Op: ir.OpRefNull, Type: anyT}}},
		}})
		return
	}
	exTy := &ir.Ref{Named: "$go.extra.struct"}
	fnTy := &ir.Ref{Named: "$go.fn.getField"}
	ex := &ir.Var{Name: "ex", Typ: exTy}
	fn := &ir.Var{Name: "fn", Typ: fnTy}
	body := &ir.Seq{Stmts: []ir.Stmt{
		&ir.VarDef{Var: ex}, &ir.VarDef{Var: fn},
		&ir.If{
			Cond: &ir.Instr{Op: ir.OpRefIsNull, Args: []ir.Expr{&ir.Name{Raw: "extra", Var: extra}}},
			Then: &ir.Seq{Stmts: []ir.Stmt{&ir.Return{Results: []ir.Expr{
				&ir.Instr{Op: ir.OpRefNull, Type: anyT},
			}}}},
			Else: &ir.Seq{Stmts: []ir.Stmt{
				&ir.Assign{Lhs: []ir.Dest{{Name: "ex", Var: ex}}, Rhs: &ir.Instr{
					Op: ir.OpRefCast, Type: exTy, Args: []ir.Expr{&ir.Name{Raw: "extra", Var: extra}},
				}},
				&ir.Assign{Lhs: []ir.Dest{{Name: "fn", Var: fn}}, Rhs: &ir.Instr{
					Op: ir.OpStructGet, Type: exTy, Field: "getField",
					Args: []ir.Expr{&ir.Name{Raw: "ex", Var: ex}},
				}},
				&ir.Return{Results: []ir.Expr{&ir.Instr{
					Op: ir.OpCallRef, Type: fnTy,
					Args: []ir.Expr{
						&ir.Name{Raw: "data", Var: data},
						&ir.Name{Raw: "i", Var: i},
						&ir.Name{Raw: "fn", Var: fn},
					},
				}}},
			}},
		},
		&ir.Unreachable{},
	}}
	g.replaceBody(name, []*ir.Var{extra, data, i}, []ir.Type{anyT}, body)
}

func (g *gen) fillReflectCallSetField() {
	name := "runtime.ReflectCallSetField"
	anyT := &ir.Ref{Null: true, Heap: ir.HeapAny}
	extra := &ir.Var{Name: "extra", Typ: anyT}
	data := &ir.Var{Name: "data", Typ: anyT}
	i := &ir.Var{Name: "i", Typ: ir.TypeI32}
	val := &ir.Var{Name: "v", Typ: anyT}
	if g.mod.LookupType("$go.extra.struct") == nil || g.mod.LookupType("$go.fn.setField") == nil {
		g.replaceBody(name, []*ir.Var{extra, data, i, val}, nil, &ir.Seq{Stmts: []ir.Stmt{&ir.Return{}}})
		return
	}
	exTy := &ir.Ref{Named: "$go.extra.struct"}
	fnTy := &ir.Ref{Named: "$go.fn.setField"}
	ex := &ir.Var{Name: "ex", Typ: exTy}
	fn := &ir.Var{Name: "fn", Typ: fnTy}
	body := &ir.Seq{Stmts: []ir.Stmt{
		&ir.VarDef{Var: ex}, &ir.VarDef{Var: fn},
		&ir.If{
			Cond: &ir.Instr{Op: ir.OpRefIsNull, Args: []ir.Expr{&ir.Name{Raw: "extra", Var: extra}}},
			Then: &ir.Seq{Stmts: []ir.Stmt{&ir.Return{}}},
			Else: &ir.Seq{Stmts: []ir.Stmt{
				&ir.Assign{Lhs: []ir.Dest{{Name: "ex", Var: ex}}, Rhs: &ir.Instr{
					Op: ir.OpRefCast, Type: exTy, Args: []ir.Expr{&ir.Name{Raw: "extra", Var: extra}},
				}},
				&ir.Assign{Lhs: []ir.Dest{{Name: "fn", Var: fn}}, Rhs: &ir.Instr{
					Op: ir.OpStructGet, Type: exTy, Field: "setField",
					Args: []ir.Expr{&ir.Name{Raw: "ex", Var: ex}},
				}},
				&ir.ExprStmt{X: &ir.Instr{
					Op: ir.OpCallRef, Type: fnTy,
					Args: []ir.Expr{
						&ir.Name{Raw: "data", Var: data},
						&ir.Name{Raw: "i", Var: i},
						&ir.Name{Raw: "v", Var: val},
						&ir.Name{Raw: "fn", Var: fn},
					},
				}},
				&ir.Return{},
			}},
		},
	}}
	g.replaceBody(name, []*ir.Var{extra, data, i, val}, nil, body)
}

func (g *gen) fillReflectCallAddrField() {
	name := "runtime.ReflectCallAddrField"
	anyT := &ir.Ref{Null: true, Heap: ir.HeapAny}
	extra := &ir.Var{Name: "extra", Typ: anyT}
	data := &ir.Var{Name: "data", Typ: anyT}
	i := &ir.Var{Name: "i", Typ: ir.TypeI32}
	if !extraHasField(g.mod.LookupType("$go.extra.struct"), "addrField") || g.mod.LookupType("$go.fn.addrField") == nil {
		g.replaceBody(name, []*ir.Var{extra, data, i}, []ir.Type{anyT}, &ir.Seq{Stmts: []ir.Stmt{
			&ir.Return{Results: []ir.Expr{&ir.Instr{Op: ir.OpRefNull, Type: anyT}}},
		}})
		return
	}
	exTy := &ir.Ref{Named: "$go.extra.struct"}
	fnTy := &ir.Ref{Named: "$go.fn.addrField"}
	ex := &ir.Var{Name: "ex", Typ: exTy}
	fn := &ir.Var{Name: "fn", Typ: fnTy}
	body := &ir.Seq{Stmts: []ir.Stmt{
		&ir.VarDef{Var: ex}, &ir.VarDef{Var: fn},
		&ir.If{
			Cond: &ir.Instr{Op: ir.OpRefIsNull, Args: []ir.Expr{&ir.Name{Raw: "extra", Var: extra}}},
			Then: &ir.Seq{Stmts: []ir.Stmt{&ir.Return{Results: []ir.Expr{
				&ir.Instr{Op: ir.OpRefNull, Type: anyT},
			}}}},
			Else: &ir.Seq{Stmts: []ir.Stmt{
				&ir.Assign{Lhs: []ir.Dest{{Name: "ex", Var: ex}}, Rhs: &ir.Instr{
					Op: ir.OpRefCast, Type: exTy, Args: []ir.Expr{&ir.Name{Raw: "extra", Var: extra}},
				}},
				&ir.Assign{Lhs: []ir.Dest{{Name: "fn", Var: fn}}, Rhs: &ir.Instr{
					Op: ir.OpStructGet, Type: exTy, Field: "addrField",
					Args: []ir.Expr{&ir.Name{Raw: "ex", Var: ex}},
				}},
				&ir.Return{Results: []ir.Expr{&ir.Instr{
					Op: ir.OpCallRef, Type: fnTy,
					Args: []ir.Expr{
						&ir.Name{Raw: "data", Var: data},
						&ir.Name{Raw: "i", Var: i},
						&ir.Name{Raw: "fn", Var: fn},
					},
				}}},
			}},
		},
		&ir.Unreachable{},
	}}
	g.replaceBody(name, []*ir.Var{extra, data, i}, []ir.Type{anyT}, body)
}

func (g *gen) fillReflectCallAddrIndex() {
	name := "runtime.ReflectCallAddrIndex"
	anyT := &ir.Ref{Null: true, Heap: ir.HeapAny}
	extra := &ir.Var{Name: "extra", Typ: anyT}
	data := &ir.Var{Name: "data", Typ: anyT}
	i := &ir.Var{Name: "i", Typ: ir.TypeI32}
	if !extraHasField(g.mod.LookupType("$go.extra.slice"), "addrIndex") || g.mod.LookupType("$go.fn.addrField") == nil {
		g.replaceBody(name, []*ir.Var{extra, data, i}, []ir.Type{anyT}, &ir.Seq{Stmts: []ir.Stmt{
			&ir.Return{Results: []ir.Expr{&ir.Instr{Op: ir.OpRefNull, Type: anyT}}},
		}})
		return
	}
	exTy := &ir.Ref{Named: "$go.extra.slice"}
	fnTy := &ir.Ref{Named: "$go.fn.addrField"}
	ex := &ir.Var{Name: "ex", Typ: exTy}
	fn := &ir.Var{Name: "fn", Typ: fnTy}
	body := &ir.Seq{Stmts: []ir.Stmt{
		&ir.VarDef{Var: ex}, &ir.VarDef{Var: fn},
		&ir.If{
			Cond: &ir.Instr{Op: ir.OpRefIsNull, Args: []ir.Expr{&ir.Name{Raw: "extra", Var: extra}}},
			Then: &ir.Seq{Stmts: []ir.Stmt{&ir.Return{Results: []ir.Expr{
				&ir.Instr{Op: ir.OpRefNull, Type: anyT},
			}}}},
			Else: &ir.Seq{Stmts: []ir.Stmt{
				&ir.Assign{Lhs: []ir.Dest{{Name: "ex", Var: ex}}, Rhs: &ir.Instr{
					Op: ir.OpRefCast, Type: exTy, Args: []ir.Expr{&ir.Name{Raw: "extra", Var: extra}},
				}},
				&ir.Assign{Lhs: []ir.Dest{{Name: "fn", Var: fn}}, Rhs: &ir.Instr{
					Op: ir.OpStructGet, Type: exTy, Field: "addrIndex",
					Args: []ir.Expr{&ir.Name{Raw: "ex", Var: ex}},
				}},
				&ir.Return{Results: []ir.Expr{&ir.Instr{
					Op: ir.OpCallRef, Type: fnTy,
					Args: []ir.Expr{
						&ir.Name{Raw: "data", Var: data},
						&ir.Name{Raw: "i", Var: i},
						&ir.Name{Raw: "fn", Var: fn},
					},
				}}},
			}},
		},
		&ir.Unreachable{},
	}}
	g.replaceBody(name, []*ir.Var{extra, data, i}, []ir.Type{anyT}, body)
}

func (g *gen) fillReflectCallIndex() {
	name := "runtime.ReflectCallIndex"
	anyT := &ir.Ref{Null: true, Heap: ir.HeapAny}
	extra := &ir.Var{Name: "extra", Typ: anyT}
	data := &ir.Var{Name: "data", Typ: anyT}
	i := &ir.Var{Name: "i", Typ: ir.TypeI32}
	if g.mod.LookupType("$go.extra.slice") == nil {
		g.replaceBody(name, []*ir.Var{extra, data, i}, []ir.Type{anyT}, &ir.Seq{Stmts: []ir.Stmt{
			&ir.Return{Results: []ir.Expr{&ir.Instr{Op: ir.OpRefNull, Type: anyT}}},
		}})
		return
	}
	exTy := &ir.Ref{Named: "$go.extra.slice"}
	fnTy := &ir.Ref{Named: "$go.fn.index"}
	ex := &ir.Var{Name: "ex", Typ: exTy}
	fn := &ir.Var{Name: "fn", Typ: fnTy}
	body := &ir.Seq{Stmts: []ir.Stmt{
		&ir.VarDef{Var: ex}, &ir.VarDef{Var: fn},
		&ir.If{
			Cond: &ir.Instr{Op: ir.OpRefIsNull, Args: []ir.Expr{&ir.Name{Raw: "extra", Var: extra}}},
			Then: &ir.Seq{Stmts: []ir.Stmt{&ir.Return{Results: []ir.Expr{
				&ir.Instr{Op: ir.OpRefNull, Type: anyT},
			}}}},
			Else: &ir.Seq{Stmts: []ir.Stmt{
				&ir.Assign{Lhs: []ir.Dest{{Name: "ex", Var: ex}}, Rhs: &ir.Instr{
					Op: ir.OpRefCast, Type: exTy, Args: []ir.Expr{&ir.Name{Raw: "extra", Var: extra}},
				}},
				&ir.Assign{Lhs: []ir.Dest{{Name: "fn", Var: fn}}, Rhs: &ir.Instr{
					Op: ir.OpStructGet, Type: exTy, Field: "index",
					Args: []ir.Expr{&ir.Name{Raw: "ex", Var: ex}},
				}},
				&ir.Return{Results: []ir.Expr{&ir.Instr{
					Op: ir.OpCallRef, Type: fnTy,
					Args: []ir.Expr{
						&ir.Name{Raw: "data", Var: data},
						&ir.Name{Raw: "i", Var: i},
						&ir.Name{Raw: "fn", Var: fn},
					},
				}}},
			}},
		},
		&ir.Unreachable{},
	}}
	g.replaceBody(name, []*ir.Var{extra, data, i}, []ir.Type{anyT}, body)
}

func (g *gen) fillReflectCallSetIndex() {
	name := "runtime.ReflectCallSetIndex"
	anyT := &ir.Ref{Null: true, Heap: ir.HeapAny}
	extra := &ir.Var{Name: "extra", Typ: anyT}
	data := &ir.Var{Name: "data", Typ: anyT}
	i := &ir.Var{Name: "i", Typ: ir.TypeI32}
	val := &ir.Var{Name: "v", Typ: anyT}
	if g.mod.LookupType("$go.extra.slice") == nil || g.mod.LookupType("$go.fn.setIndex") == nil {
		g.replaceBody(name, []*ir.Var{extra, data, i, val}, nil, &ir.Seq{Stmts: []ir.Stmt{&ir.Return{}}})
		return
	}
	exTy := &ir.Ref{Named: "$go.extra.slice"}
	fnTy := &ir.Ref{Named: "$go.fn.setIndex"}
	ex := &ir.Var{Name: "ex", Typ: exTy}
	fn := &ir.Var{Name: "fn", Typ: fnTy}
	body := &ir.Seq{Stmts: []ir.Stmt{
		&ir.VarDef{Var: ex}, &ir.VarDef{Var: fn},
		&ir.If{
			Cond: &ir.Instr{Op: ir.OpRefIsNull, Args: []ir.Expr{&ir.Name{Raw: "extra", Var: extra}}},
			Then: &ir.Seq{Stmts: []ir.Stmt{&ir.Return{}}},
			Else: &ir.Seq{Stmts: []ir.Stmt{
				&ir.Assign{Lhs: []ir.Dest{{Name: "ex", Var: ex}}, Rhs: &ir.Instr{
					Op: ir.OpRefCast, Type: exTy, Args: []ir.Expr{&ir.Name{Raw: "extra", Var: extra}},
				}},
				&ir.Assign{Lhs: []ir.Dest{{Name: "fn", Var: fn}}, Rhs: &ir.Instr{
					Op: ir.OpStructGet, Type: exTy, Field: "setIndex",
					Args: []ir.Expr{&ir.Name{Raw: "ex", Var: ex}},
				}},
				&ir.ExprStmt{X: &ir.Instr{
					Op: ir.OpCallRef, Type: fnTy,
					Args: []ir.Expr{
						&ir.Name{Raw: "data", Var: data},
						&ir.Name{Raw: "i", Var: i},
						&ir.Name{Raw: "v", Var: val},
						&ir.Name{Raw: "fn", Var: fn},
					},
				}},
				&ir.Return{},
			}},
		},
	}}
	g.replaceBody(name, []*ir.Var{extra, data, i, val}, nil, body)
}

func (g *gen) fillReflectCallLen() {
	name := "runtime.ReflectCallLen"
	anyT := &ir.Ref{Null: true, Heap: ir.HeapAny}
	extra := &ir.Var{Name: "extra", Typ: anyT}
	data := &ir.Var{Name: "data", Typ: anyT}
	if g.mod.LookupType("$go.extra.slice") == nil {
		g.replaceBody(name, []*ir.Var{extra, data}, []ir.Type{ir.TypeI32}, &ir.Seq{Stmts: []ir.Stmt{
			&ir.Return{Results: []ir.Expr{&ir.Const{Op: ir.OpI32Const, I64: 0}}},
		}})
		return
	}
	exTy := &ir.Ref{Named: "$go.extra.slice"}
	fnTy := &ir.Ref{Named: "$go.fn.len"}
	ex := &ir.Var{Name: "ex", Typ: exTy}
	fn := &ir.Var{Name: "fn", Typ: fnTy}
	body := &ir.Seq{Stmts: []ir.Stmt{
		&ir.VarDef{Var: ex}, &ir.VarDef{Var: fn},
		&ir.If{
			Cond: &ir.Instr{Op: ir.OpRefIsNull, Args: []ir.Expr{&ir.Name{Raw: "extra", Var: extra}}},
			Then: &ir.Seq{Stmts: []ir.Stmt{&ir.Return{Results: []ir.Expr{
				&ir.Const{Op: ir.OpI32Const, I64: 0},
			}}}},
			Else: &ir.Seq{Stmts: []ir.Stmt{
				&ir.Assign{Lhs: []ir.Dest{{Name: "ex", Var: ex}}, Rhs: &ir.Instr{
					Op: ir.OpRefCast, Type: exTy, Args: []ir.Expr{&ir.Name{Raw: "extra", Var: extra}},
				}},
				&ir.Assign{Lhs: []ir.Dest{{Name: "fn", Var: fn}}, Rhs: &ir.Instr{
					Op: ir.OpStructGet, Type: exTy, Field: "len",
					Args: []ir.Expr{&ir.Name{Raw: "ex", Var: ex}},
				}},
				&ir.Return{Results: []ir.Expr{&ir.Instr{
					Op: ir.OpCallRef, Type: fnTy,
					Args: []ir.Expr{
						&ir.Name{Raw: "data", Var: data},
						&ir.Name{Raw: "fn", Var: fn},
					},
				}}},
			}},
		},
		&ir.Unreachable{},
	}}
	g.replaceBody(name, []*ir.Var{extra, data}, []ir.Type{ir.TypeI32}, body)
}

func (g *gen) fillReflectCallCap() {
	name := "runtime.ReflectCallCap"
	anyT := &ir.Ref{Null: true, Heap: ir.HeapAny}
	extra := &ir.Var{Name: "extra", Typ: anyT}
	data := &ir.Var{Name: "data", Typ: anyT}
	if !extraHasField(g.mod.LookupType("$go.extra.slice"), "cap") || g.mod.LookupType("$go.fn.len") == nil {
		g.replaceBody(name, []*ir.Var{extra, data}, []ir.Type{ir.TypeI32}, &ir.Seq{Stmts: []ir.Stmt{
			&ir.Return{Results: []ir.Expr{&ir.Const{Op: ir.OpI32Const, I64: 0}}},
		}})
		return
	}
	exTy := &ir.Ref{Named: "$go.extra.slice"}
	fnTy := &ir.Ref{Named: "$go.fn.len"} // cap field uses len's func type
	ex := &ir.Var{Name: "ex", Typ: exTy}
	fn := &ir.Var{Name: "fn", Typ: fnTy}
	body := &ir.Seq{Stmts: []ir.Stmt{
		&ir.VarDef{Var: ex}, &ir.VarDef{Var: fn},
		&ir.If{
			Cond: &ir.Instr{Op: ir.OpRefIsNull, Args: []ir.Expr{&ir.Name{Raw: "extra", Var: extra}}},
			Then: &ir.Seq{Stmts: []ir.Stmt{&ir.Return{Results: []ir.Expr{
				&ir.Const{Op: ir.OpI32Const, I64: 0},
			}}}},
			Else: &ir.Seq{Stmts: []ir.Stmt{
				&ir.Assign{Lhs: []ir.Dest{{Name: "ex", Var: ex}}, Rhs: &ir.Instr{
					Op: ir.OpRefCast, Type: exTy, Args: []ir.Expr{&ir.Name{Raw: "extra", Var: extra}},
				}},
				&ir.Assign{Lhs: []ir.Dest{{Name: "fn", Var: fn}}, Rhs: &ir.Instr{
					Op: ir.OpStructGet, Type: exTy, Field: "cap",
					Args: []ir.Expr{&ir.Name{Raw: "ex", Var: ex}},
				}},
				&ir.Return{Results: []ir.Expr{&ir.Instr{
					Op: ir.OpCallRef, Type: fnTy,
					Args: []ir.Expr{
						&ir.Name{Raw: "data", Var: data},
						&ir.Name{Raw: "fn", Var: fn},
					},
				}}},
			}},
		},
		&ir.Unreachable{},
	}}
	g.replaceBody(name, []*ir.Var{extra, data}, []ir.Type{ir.TypeI32}, body)
}

func (g *gen) fillReflectSliceData() {
	name := "runtime.ReflectSliceData"
	anyT := &ir.Ref{Null: true, Heap: ir.HeapAny}
	extra := &ir.Var{Name: "extra", Typ: anyT}
	data := &ir.Var{Name: "data", Typ: anyT}
	if !extraHasField(g.mod.LookupType("$go.extra.slice"), "data") || g.mod.LookupType("$go.fn.sliceData") == nil {
		// Stub: return the slice header itself (no backing extract). Float/hello
		// keep this path; json programs enable the real $go.extra.slice.data field.
		g.replaceBody(name, []*ir.Var{extra, data}, []ir.Type{anyT}, &ir.Seq{Stmts: []ir.Stmt{
			&ir.Return{Results: []ir.Expr{&ir.Name{Raw: "data", Var: data}}},
		}})
		return
	}
	exTy := &ir.Ref{Named: "$go.extra.slice"}
	fnTy := &ir.Ref{Named: "$go.fn.sliceData"}
	ex := &ir.Var{Name: "ex", Typ: exTy}
	fn := &ir.Var{Name: "fn", Typ: fnTy}
	body := &ir.Seq{Stmts: []ir.Stmt{
		&ir.VarDef{Var: ex}, &ir.VarDef{Var: fn},
		&ir.If{
			Cond: &ir.Instr{Op: ir.OpRefIsNull, Args: []ir.Expr{&ir.Name{Raw: "extra", Var: extra}}},
			Then: &ir.Seq{Stmts: []ir.Stmt{&ir.Return{Results: []ir.Expr{
				&ir.Instr{Op: ir.OpRefNull, Type: anyT},
			}}}},
			Else: &ir.Seq{Stmts: []ir.Stmt{
				&ir.Assign{Lhs: []ir.Dest{{Name: "ex", Var: ex}}, Rhs: &ir.Instr{
					Op: ir.OpRefCast, Type: exTy, Args: []ir.Expr{&ir.Name{Raw: "extra", Var: extra}},
				}},
				&ir.Assign{Lhs: []ir.Dest{{Name: "fn", Var: fn}}, Rhs: &ir.Instr{
					Op: ir.OpStructGet, Type: exTy, Field: "data",
					Args: []ir.Expr{&ir.Name{Raw: "ex", Var: ex}},
				}},
				&ir.Return{Results: []ir.Expr{&ir.Instr{
					Op: ir.OpCallRef, Type: fnTy,
					Args: []ir.Expr{
						&ir.Name{Raw: "data", Var: data},
						&ir.Name{Raw: "fn", Var: fn},
					},
				}}},
			}},
		},
		&ir.Unreachable{},
	}}
	g.replaceBody(name, []*ir.Var{extra, data}, []ir.Type{anyT}, body)
}

func (g *gen) fillReflectCallSetLen() {
	name := "runtime.ReflectCallSetLen"
	anyT := &ir.Ref{Null: true, Heap: ir.HeapAny}
	extra := &ir.Var{Name: "extra", Typ: anyT}
	data := &ir.Var{Name: "data", Typ: anyT}
	n := &ir.Var{Name: "n", Typ: ir.TypeI32}
	if !extraHasField(g.mod.LookupType("$go.extra.slice"), "setLen") || g.mod.LookupType("$go.fn.setLen") == nil {
		g.replaceBody(name, []*ir.Var{extra, data, n}, nil, &ir.Seq{Stmts: []ir.Stmt{&ir.Return{}}})
		return
	}
	exTy := &ir.Ref{Named: "$go.extra.slice"}
	fnTy := &ir.Ref{Named: "$go.fn.setLen"}
	ex := &ir.Var{Name: "ex", Typ: exTy}
	fn := &ir.Var{Name: "fn", Typ: fnTy}
	body := &ir.Seq{Stmts: []ir.Stmt{
		&ir.VarDef{Var: ex}, &ir.VarDef{Var: fn},
		&ir.If{
			Cond: &ir.Instr{Op: ir.OpRefIsNull, Args: []ir.Expr{&ir.Name{Raw: "extra", Var: extra}}},
			Then: &ir.Seq{Stmts: []ir.Stmt{&ir.Return{}}},
			Else: &ir.Seq{Stmts: []ir.Stmt{
				&ir.Assign{Lhs: []ir.Dest{{Name: "ex", Var: ex}}, Rhs: &ir.Instr{
					Op: ir.OpRefCast, Type: exTy, Args: []ir.Expr{&ir.Name{Raw: "extra", Var: extra}},
				}},
				&ir.Assign{Lhs: []ir.Dest{{Name: "fn", Var: fn}}, Rhs: &ir.Instr{
					Op: ir.OpStructGet, Type: exTy, Field: "setLen",
					Args: []ir.Expr{&ir.Name{Raw: "ex", Var: ex}},
				}},
				&ir.ExprStmt{X: &ir.Instr{
					Op: ir.OpCallRef, Type: fnTy,
					Args: []ir.Expr{
						&ir.Name{Raw: "data", Var: data},
						&ir.Name{Raw: "n", Var: n},
						&ir.Name{Raw: "fn", Var: fn},
					},
				}},
				&ir.Return{},
			}},
		},
	}}
	g.replaceBody(name, []*ir.Var{extra, data, n}, nil, body)
}

func (g *gen) fillReflectArrayLen() {
	name := "runtime.ReflectArrayLen"
	anyT := &ir.Ref{Null: true, Heap: ir.HeapAny}
	extra := &ir.Var{Name: "extra", Typ: anyT}
	if g.mod.LookupType("$go.extra.slice") == nil {
		g.replaceBody(name, []*ir.Var{extra}, []ir.Type{ir.TypeI32}, &ir.Seq{Stmts: []ir.Stmt{
			&ir.Return{Results: []ir.Expr{&ir.Const{Op: ir.OpI32Const, I64: 0}}},
		}})
		return
	}
	exTy := &ir.Ref{Named: "$go.extra.slice"}
	ex := &ir.Var{Name: "ex", Typ: exTy}
	body := &ir.Seq{Stmts: []ir.Stmt{
		&ir.VarDef{Var: ex},
		&ir.If{
			Cond: &ir.Instr{Op: ir.OpRefIsNull, Args: []ir.Expr{&ir.Name{Raw: "extra", Var: extra}}},
			Then: &ir.Seq{Stmts: []ir.Stmt{&ir.Return{Results: []ir.Expr{
				&ir.Const{Op: ir.OpI32Const, I64: 0},
			}}}},
			Else: &ir.Seq{Stmts: []ir.Stmt{
				&ir.Assign{Lhs: []ir.Dest{{Name: "ex", Var: ex}}, Rhs: &ir.Instr{
					Op: ir.OpRefCast, Type: exTy, Args: []ir.Expr{&ir.Name{Raw: "extra", Var: extra}},
				}},
				&ir.Return{Results: []ir.Expr{&ir.Instr{
					Op: ir.OpStructGet, Type: exTy, Field: "n",
					Args: []ir.Expr{&ir.Name{Raw: "ex", Var: ex}},
				}}},
			}},
		},
		&ir.Unreachable{},
	}}
	g.replaceBody(name, []*ir.Var{extra}, []ir.Type{ir.TypeI32}, body)
}

func (g *gen) fillReflectStructNumField() {
	name := "runtime.ReflectStructNumField"
	anyT := &ir.Ref{Null: true, Heap: ir.HeapAny}
	extra := &ir.Var{Name: "extra", Typ: anyT}
	if g.mod.LookupType("$go.extra.struct") == nil {
		g.replaceBody(name, []*ir.Var{extra}, []ir.Type{ir.TypeI32}, &ir.Seq{Stmts: []ir.Stmt{
			&ir.Return{Results: []ir.Expr{&ir.Const{Op: ir.OpI32Const, I64: 0}}},
		}})
		return
	}
	exTy := &ir.Ref{Named: "$go.extra.struct"}
	ex := &ir.Var{Name: "ex", Typ: exTy}
	body := &ir.Seq{Stmts: []ir.Stmt{
		&ir.VarDef{Var: ex},
		&ir.If{
			Cond: &ir.Instr{Op: ir.OpRefIsNull, Args: []ir.Expr{&ir.Name{Raw: "extra", Var: extra}}},
			Then: &ir.Seq{Stmts: []ir.Stmt{&ir.Return{Results: []ir.Expr{&ir.Const{Op: ir.OpI32Const, I64: 0}}}}},
			Else: &ir.Seq{Stmts: []ir.Stmt{
				&ir.Assign{Lhs: []ir.Dest{{Name: "ex", Var: ex}}, Rhs: &ir.Instr{
					Op: ir.OpRefCast, Type: exTy, Args: []ir.Expr{&ir.Name{Raw: "extra", Var: extra}},
				}},
				&ir.Return{Results: []ir.Expr{&ir.Instr{
					Op: ir.OpStructGet, Type: exTy, Field: "numField",
					Args: []ir.Expr{&ir.Name{Raw: "ex", Var: ex}},
				}}},
			}},
		},
		&ir.Unreachable{},
	}}
	g.replaceBody(name, []*ir.Var{extra}, []ir.Type{ir.TypeI32}, body)
}

// fillReflectChanLenCap rewrites chanLen/chanCap stubs when MakeChan linked
// the uniform channel runtime. fmt hello never calls MakeChan, so the stubs
// stay `return 0` and chan.go is not pulled in through Value.Len.
func (g *gen) fillReflectChanLenCap() {
	if g.mod.LookupFunc("runtime.ReflectChanLen") == nil {
		return
	}
	rewrite := func(stub, impl string) {
		if g.mod.LookupFunc(stub) == nil || g.mod.LookupFunc(impl) == nil {
			return
		}
		valTy := &ir.Ref{Null: false, Named: "$go.struct.reflect.Value"}
		// Value is passed by value; match the lowered param type if present.
		f := g.mod.LookupFunc(stub)
		params := f.Params
		if len(params) == 0 {
			v := &ir.Var{Name: "v", Typ: valTy}
			params = []*ir.Var{v}
		}
		body := &ir.Seq{Stmts: []ir.Stmt{
			&ir.Return{Results: []ir.Expr{&ir.Instr{
				Op: ir.OpCall, Func: impl,
				Args: []ir.Expr{&ir.Name{Raw: params[0].Name, Var: params[0]}},
			}}},
		}}
		g.forceReplaceBody(stub, params, []ir.Type{ir.TypeI32}, body)
	}
	rewrite("reflect.chanLen", "reflect.chanLenImpl")
	rewrite("reflect.chanCap", "reflect.chanCapImpl")
}

// fillReflectFieldByIndex rewrites the FieldByIndex stub to call
// fieldByIndexImpl when Type.FieldByIndex is call-reachable (issue48318).
func (g *gen) fillReflectFieldByIndex() {
	if !g.needsFieldByIndex() {
		return
	}
	const method = "reflect.(*rtype).FieldByIndex"
	const impl = "reflect.(*rtype).fieldByIndexImpl"
	if g.mod.LookupFunc(method) == nil || g.mod.LookupFunc(impl) == nil {
		return
	}
	rtypeTy := &ir.Ref{Null: true, Named: "$go.struct.reflect.rtype"}
	sliceTy := &ir.Ref{Null: true, Named: "$go.slice.i32"}
	sfTy := &ir.Ref{Null: true, Named: "$go.struct.reflect.StructField"}
	t := &ir.Var{Name: "t", Typ: rtypeTy}
	index := &ir.Var{Name: "index", Typ: sliceTy}
	body := &ir.Seq{Stmts: []ir.Stmt{
		&ir.Return{Results: []ir.Expr{&ir.Instr{
			Op:   ir.OpCall,
			Func: impl,
			Args: []ir.Expr{
				&ir.Name{Raw: "t", Var: t},
				&ir.Name{Raw: "index", Var: index},
			},
		}}},
	}}
	g.forceReplaceBody(method, []*ir.Var{t, index}, []ir.Type{sfTy}, body)
}

// fillReflectFuncTypeMethods rewrites reflect.(*rtype).NumIn/In/NumOut/Out
// when those APIs are actually called. Source stubs return 0/nil so fmt's
// Type itab stays small; issue19113 needs the ReflectFunc* path.
func (g *gen) fillReflectFuncTypeMethods() {
	if !g.needsFuncParamAPI() && !g.needsDynReflect() {
		return
	}
	if !g.needsFuncParamAPI() {
		g.fillReflectDynFuncTypeMethods()
		g.fillReflectDynChanDirVariadic()
		return
	}
	rtypeTy := &ir.Ref{Null: true, Named: "$go.struct.reflect.rtype"}
	typeTy := &ir.Ref{Null: true, Named: "$go.type"}
	ifaceTy := &ir.Ref{Null: true, Named: "$go.iface"}
	anyT := &ir.Ref{Null: true, Heap: ir.HeapAny}
	itabTy := &ir.Ref{Named: "$go.itab"}

	fillNum := func(method, helper, dynHelper string) {
		t := &ir.Var{Name: "t", Typ: rtypeTy}
		rt := &ir.Var{Name: "rt", Typ: typeTy}
		extra := &ir.Var{Name: "extra", Typ: anyT}
		body := &ir.Seq{Stmts: []ir.Stmt{
			&ir.VarDef{Var: rt}, &ir.VarDef{Var: extra},
			&ir.If{
				Cond: &ir.Instr{Op: ir.OpRefIsNull, Args: []ir.Expr{&ir.Name{Raw: "t", Var: t}}},
				Then: &ir.Seq{Stmts: []ir.Stmt{&ir.Return{Results: []ir.Expr{&ir.Const{Op: ir.OpI32Const, I64: 0}}}}},
			},
			&ir.Assign{Lhs: []ir.Dest{{Name: "rt", Var: rt}}, Rhs: &ir.Instr{
				Op: ir.OpStructGet, Type: rtypeTy, Field: "rt",
				Args: []ir.Expr{&ir.Name{Raw: "t", Var: t}},
			}},
			&ir.If{
				Cond: &ir.Instr{Op: ir.OpRefIsNull, Args: []ir.Expr{&ir.Name{Raw: "rt", Var: rt}}},
				Then: &ir.Seq{Stmts: []ir.Stmt{&ir.Return{Results: []ir.Expr{&ir.Instr{
					Op: ir.OpCall, Func: dynHelper,
					Args: []ir.Expr{&ir.Name{Raw: "t", Var: t}},
				}}}}},
			},
			&ir.Assign{Lhs: []ir.Dest{{Name: "extra", Var: extra}}, Rhs: &ir.Instr{
				Op: ir.OpCall, Func: "runtime.ReflectExtra",
				Args: []ir.Expr{&ir.Name{Raw: "rt", Var: rt}},
			}},
			&ir.Return{Results: []ir.Expr{&ir.Instr{
				Op: ir.OpCall, Func: helper,
				Args: []ir.Expr{&ir.Name{Raw: "extra", Var: extra}},
			}}},
		}}
		g.forceReplaceBody(method, []*ir.Var{t}, []ir.Type{ir.TypeI32}, body)
	}
	fillNum("reflect.(*rtype).NumIn", "runtime.ReflectFuncNumIn", "reflect.(*rtype).numInDyn")
	fillNum("reflect.(*rtype).NumOut", "runtime.ReflectFuncNumOut", "reflect.(*rtype).numOutDyn")

	fillParam := func(method, helper, dynHelper string) {
		t := &ir.Var{Name: "t", Typ: rtypeTy}
		i := &ir.Var{Name: "i", Typ: ir.TypeI32}
		rt := &ir.Var{Name: "rt", Typ: typeTy}
		extra := &ir.Var{Name: "extra", Typ: anyT}
		ft := &ir.Var{Name: "ft", Typ: typeTy}
		wrapped := &ir.Var{Name: "w", Typ: rtypeTy}
		itab := &ir.Var{Name: "itab", Typ: itabTy}
		nullIface := &ir.Instr{Op: ir.OpRefNull, Type: ifaceTy}
		body := &ir.Seq{Stmts: []ir.Stmt{
			&ir.VarDef{Var: rt}, &ir.VarDef{Var: extra}, &ir.VarDef{Var: ft},
			&ir.VarDef{Var: wrapped}, &ir.VarDef{Var: itab},
			&ir.If{
				Cond: &ir.Instr{Op: ir.OpRefIsNull, Args: []ir.Expr{&ir.Name{Raw: "t", Var: t}}},
				Then: &ir.Seq{Stmts: []ir.Stmt{&ir.Return{Results: []ir.Expr{nullIface}}}},
			},
			&ir.Assign{Lhs: []ir.Dest{{Name: "rt", Var: rt}}, Rhs: &ir.Instr{
				Op: ir.OpStructGet, Type: rtypeTy, Field: "rt",
				Args: []ir.Expr{&ir.Name{Raw: "t", Var: t}},
			}},
			&ir.If{
				Cond: &ir.Instr{Op: ir.OpRefIsNull, Args: []ir.Expr{&ir.Name{Raw: "rt", Var: rt}}},
				Then: &ir.Seq{Stmts: []ir.Stmt{&ir.Return{Results: []ir.Expr{&ir.Instr{
					Op: ir.OpCall, Func: dynHelper,
					Args: []ir.Expr{&ir.Name{Raw: "t", Var: t}, &ir.Name{Raw: "i", Var: i}},
				}}}}},
			},
			&ir.Assign{Lhs: []ir.Dest{{Name: "extra", Var: extra}}, Rhs: &ir.Instr{
				Op: ir.OpCall, Func: "runtime.ReflectExtra",
				Args: []ir.Expr{&ir.Name{Raw: "rt", Var: rt}},
			}},
			&ir.Assign{Lhs: []ir.Dest{{Name: "ft", Var: ft}}, Rhs: &ir.Instr{
				Op: ir.OpCall, Func: helper,
				Args: []ir.Expr{&ir.Name{Raw: "extra", Var: extra}, &ir.Name{Raw: "i", Var: i}},
			}},
			&ir.Assign{Lhs: []ir.Dest{{Name: "w", Var: wrapped}}, Rhs: &ir.Instr{
				Op: ir.OpCall, Func: "reflect.wrap",
				Args: []ir.Expr{&ir.Name{Raw: "ft", Var: ft}},
			}},
			&ir.If{
				Cond: &ir.Instr{Op: ir.OpRefIsNull, Args: []ir.Expr{&ir.Name{Raw: "w", Var: wrapped}}},
				Then: &ir.Seq{Stmts: []ir.Stmt{&ir.Return{Results: []ir.Expr{nullIface}}}},
			},
			&ir.Assign{Lhs: []ir.Dest{{Name: "itab", Var: itab}}, Rhs: &ir.Instr{
				Op: ir.OpRefCast, Type: itabTy,
				Args: []ir.Expr{&ir.Instr{Op: ir.OpGlobalGet, Global: "$go.itab.reflect.Type.@.*reflect.rtype"}},
			}},
			&ir.Return{Results: []ir.Expr{&ir.Instr{
				Op: ir.OpStructNew, Type: ifaceTy,
				Args: []ir.Expr{
					&ir.Name{Raw: "itab", Var: itab},
					&ir.Instr{Op: ir.OpRefCast, Type: anyT, Args: []ir.Expr{&ir.Name{Raw: "w", Var: wrapped}}},
				},
			}}},
		}}
		g.forceReplaceBody(method, []*ir.Var{t, i}, []ir.Type{ifaceTy}, body)
	}
	fillParam("reflect.(*rtype).In", "runtime.ReflectFuncIn", "reflect.(*rtype).inDyn")
	fillParam("reflect.(*rtype).Out", "runtime.ReflectFuncOut", "reflect.(*rtype).outDyn")
	if g.needsDynReflect() {
		g.fillReflectDynChanDirVariadic()
	}
}

// fillReflectDynFuncTypeMethods points NumIn/In/NumOut/Out at dyn helpers when
// the program mints types but never calls the compiled ReflectFunc* path.
func (g *gen) fillReflectDynFuncTypeMethods() {
	rtypeTy := &ir.Ref{Null: true, Named: "$go.struct.reflect.rtype"}
	ifaceTy := &ir.Ref{Null: true, Named: "$go.iface"}
	t := &ir.Var{Name: "t", Typ: rtypeTy}
	i := &ir.Var{Name: "i", Typ: ir.TypeI32}
	g.forceReplaceBody("reflect.(*rtype).NumIn", []*ir.Var{t}, []ir.Type{ir.TypeI32}, &ir.Seq{Stmts: []ir.Stmt{
		&ir.Return{Results: []ir.Expr{&ir.Instr{Op: ir.OpCall, Func: "reflect.(*rtype).numInDyn", Args: []ir.Expr{&ir.Name{Raw: "t", Var: t}}}}},
	}})
	g.forceReplaceBody("reflect.(*rtype).NumOut", []*ir.Var{t}, []ir.Type{ir.TypeI32}, &ir.Seq{Stmts: []ir.Stmt{
		&ir.Return{Results: []ir.Expr{&ir.Instr{Op: ir.OpCall, Func: "reflect.(*rtype).numOutDyn", Args: []ir.Expr{&ir.Name{Raw: "t", Var: t}}}}},
	}})
	g.forceReplaceBody("reflect.(*rtype).In", []*ir.Var{t, i}, []ir.Type{ifaceTy}, &ir.Seq{Stmts: []ir.Stmt{
		&ir.Return{Results: []ir.Expr{&ir.Instr{Op: ir.OpCall, Func: "reflect.(*rtype).inDyn", Args: []ir.Expr{&ir.Name{Raw: "t", Var: t}, &ir.Name{Raw: "i", Var: i}}}}},
	}})
	t2 := &ir.Var{Name: "t", Typ: rtypeTy}
	i2 := &ir.Var{Name: "i", Typ: ir.TypeI32}
	g.forceReplaceBody("reflect.(*rtype).Out", []*ir.Var{t2, i2}, []ir.Type{ifaceTy}, &ir.Seq{Stmts: []ir.Stmt{
		&ir.Return{Results: []ir.Expr{&ir.Instr{Op: ir.OpCall, Func: "reflect.(*rtype).outDyn", Args: []ir.Expr{&ir.Name{Raw: "t", Var: t2}, &ir.Name{Raw: "i", Var: i2}}}}},
	}})
}

func (g *gen) fillReflectDynChanDirVariadic() {
	rtypeTy := &ir.Ref{Null: true, Named: "$go.struct.reflect.rtype"}
	t := &ir.Var{Name: "t", Typ: rtypeTy}
	g.forceReplaceBody("reflect.(*rtype).IsVariadic", []*ir.Var{t}, []ir.Type{ir.TypeI32}, &ir.Seq{Stmts: []ir.Stmt{
		&ir.Return{Results: []ir.Expr{&ir.Instr{Op: ir.OpCall, Func: "reflect.(*rtype).isVariadicDyn", Args: []ir.Expr{&ir.Name{Raw: "t", Var: t}}}}},
	}})
	t2 := &ir.Var{Name: "t", Typ: rtypeTy}
	g.forceReplaceBody("reflect.(*rtype).ChanDir", []*ir.Var{t2}, []ir.Type{ir.TypeI32}, &ir.Seq{Stmts: []ir.Stmt{
		&ir.Return{Results: []ir.Expr{&ir.Instr{Op: ir.OpCall, Func: "reflect.(*rtype).chanDirDyn", Args: []ir.Expr{&ir.Name{Raw: "t", Var: t2}}}}},
	}})
}

func (g *gen) fillReflectFuncNumIn() {
	g.fillReflectFuncNumField("runtime.ReflectFuncNumIn", "numIn")
}

func (g *gen) fillReflectFuncNumOut() {
	g.fillReflectFuncNumField("runtime.ReflectFuncNumOut", "numOut")
}

func (g *gen) fillReflectFuncNumField(name, field string) {
	anyT := &ir.Ref{Null: true, Heap: ir.HeapAny}
	extra := &ir.Var{Name: "extra", Typ: anyT}
	if g.mod.LookupType("$go.extra.func") == nil {
		g.replaceBody(name, []*ir.Var{extra}, []ir.Type{ir.TypeI32}, &ir.Seq{Stmts: []ir.Stmt{
			&ir.Return{Results: []ir.Expr{&ir.Const{Op: ir.OpI32Const, I64: 0}}},
		}})
		return
	}
	exTy := &ir.Ref{Named: "$go.extra.func"}
	ex := &ir.Var{Name: "ex", Typ: exTy}
	body := &ir.Seq{Stmts: []ir.Stmt{
		&ir.VarDef{Var: ex},
		&ir.If{
			Cond: &ir.Instr{Op: ir.OpRefIsNull, Args: []ir.Expr{&ir.Name{Raw: "extra", Var: extra}}},
			Then: &ir.Seq{Stmts: []ir.Stmt{&ir.Return{Results: []ir.Expr{&ir.Const{Op: ir.OpI32Const, I64: 0}}}}},
			Else: &ir.Seq{Stmts: []ir.Stmt{
				&ir.Assign{Lhs: []ir.Dest{{Name: "ex", Var: ex}}, Rhs: &ir.Instr{
					Op: ir.OpRefCast, Type: exTy, Args: []ir.Expr{&ir.Name{Raw: "extra", Var: extra}},
				}},
				&ir.Return{Results: []ir.Expr{&ir.Instr{
					Op: ir.OpStructGet, Type: exTy, Field: field,
					Args: []ir.Expr{&ir.Name{Raw: "ex", Var: ex}},
				}}},
			}},
		},
		&ir.Unreachable{},
	}}
	g.replaceBody(name, []*ir.Var{extra}, []ir.Type{ir.TypeI32}, body)
}

func (g *gen) fillReflectFuncIn() {
	g.fillReflectFuncParam("runtime.ReflectFuncIn", "inType")
}

func (g *gen) fillReflectFuncOut() {
	g.fillReflectFuncParam("runtime.ReflectFuncOut", "outType")
}

func (g *gen) fillReflectFuncParam(name, field string) {
	anyT := &ir.Ref{Null: true, Heap: ir.HeapAny}
	extra := &ir.Var{Name: "extra", Typ: anyT}
	i := &ir.Var{Name: "i", Typ: ir.TypeI32}
	nullT := &ir.Instr{Op: ir.OpRefNull, Type: &ir.Ref{Null: true, Named: "$go.type"}}
	if g.mod.LookupType("$go.extra.func") == nil || g.mod.LookupType("$go.fn.paramType") == nil {
		g.replaceBody(name, []*ir.Var{extra, i}, []ir.Type{&ir.Ref{Null: true, Named: "$go.type"}}, &ir.Seq{Stmts: []ir.Stmt{
			&ir.Return{Results: []ir.Expr{nullT}},
		}})
		return
	}
	exTy := &ir.Ref{Named: "$go.extra.func"}
	fnTy := &ir.Ref{Named: "$go.fn.paramType"}
	ex := &ir.Var{Name: "ex", Typ: exTy}
	fn := &ir.Var{Name: "fn", Typ: fnTy}
	body := &ir.Seq{Stmts: []ir.Stmt{
		&ir.VarDef{Var: ex}, &ir.VarDef{Var: fn},
		&ir.If{
			Cond: &ir.Instr{Op: ir.OpRefIsNull, Args: []ir.Expr{&ir.Name{Raw: "extra", Var: extra}}},
			Then: &ir.Seq{Stmts: []ir.Stmt{&ir.Return{Results: []ir.Expr{nullT}}}},
			Else: &ir.Seq{Stmts: []ir.Stmt{
				&ir.Assign{Lhs: []ir.Dest{{Name: "ex", Var: ex}}, Rhs: &ir.Instr{
					Op: ir.OpRefCast, Type: exTy, Args: []ir.Expr{&ir.Name{Raw: "extra", Var: extra}},
				}},
				&ir.Assign{Lhs: []ir.Dest{{Name: "fn", Var: fn}}, Rhs: &ir.Instr{
					Op: ir.OpStructGet, Type: exTy, Field: field,
					Args: []ir.Expr{&ir.Name{Raw: "ex", Var: ex}},
				}},
				&ir.Return{Results: []ir.Expr{&ir.Instr{
					Op: ir.OpCallRef, Type: fnTy,
					Args: []ir.Expr{&ir.Name{Raw: "i", Var: i}, &ir.Name{Raw: "fn", Var: fn}},
				}}},
			}},
		},
		&ir.Unreachable{},
	}}
	g.replaceBody(name, []*ir.Var{extra, i}, []ir.Type{&ir.Ref{Null: true, Named: "$go.type"}}, body)
}

func (g *gen) fillReflectStructFieldType() {
	name := "runtime.ReflectStructFieldType"
	anyT := &ir.Ref{Null: true, Heap: ir.HeapAny}
	extra := &ir.Var{Name: "extra", Typ: anyT}
	i := &ir.Var{Name: "i", Typ: ir.TypeI32}
	nullT := &ir.Instr{Op: ir.OpRefNull, Type: &ir.Ref{Null: true, Named: "$go.type"}}
	exTd := g.mod.LookupType("$go.extra.struct")
	if exTd == nil || !extraHasField(exTd, "typeID") || g.mod.LookupFunc(fieldTypeAtFn) == nil {
		g.replaceBody(name, []*ir.Var{extra, i}, []ir.Type{&ir.Ref{Null: true, Named: "$go.type"}}, &ir.Seq{Stmts: []ir.Stmt{
			&ir.Return{Results: []ir.Expr{nullT}},
		}})
		return
	}
	exTy := &ir.Ref{Named: "$go.extra.struct"}
	typeTy := &ir.Ref{Named: "$go.type"}
	ex := &ir.Var{Name: "ex", Typ: exTy}
	tid := &ir.Var{Name: "tid", Typ: ir.TypeI32}
	body := &ir.Seq{Stmts: []ir.Stmt{
		&ir.VarDef{Var: ex}, &ir.VarDef{Var: tid},
		&ir.If{
			Cond: &ir.Instr{Op: ir.OpRefIsNull, Args: []ir.Expr{&ir.Name{Raw: "extra", Var: extra}}},
			Then: &ir.Seq{Stmts: []ir.Stmt{&ir.Return{Results: []ir.Expr{nullT}}}},
			Else: &ir.Seq{Stmts: []ir.Stmt{
				&ir.Assign{Lhs: []ir.Dest{{Name: "ex", Var: ex}}, Rhs: &ir.Instr{
					Op: ir.OpRefCast, Type: exTy, Args: []ir.Expr{&ir.Name{Raw: "extra", Var: extra}},
				}},
				&ir.Assign{Lhs: []ir.Dest{{Name: "tid", Var: tid}}, Rhs: &ir.Instr{
					Op: ir.OpStructGet, Type: exTy, Field: "typeID",
					Args: []ir.Expr{&ir.Name{Raw: "ex", Var: ex}},
				}},
				&ir.Return{Results: []ir.Expr{&ir.Instr{
					Op:   ir.OpCall,
					Func: fieldTypeAtFn,
					Type: typeTy,
					Args: []ir.Expr{&ir.Name{Raw: "tid", Var: tid}, &ir.Name{Raw: "i", Var: i}},
				}}},
			}},
		},
		&ir.Unreachable{},
	}}
	g.replaceBody(name, []*ir.Var{extra, i}, []ir.Type{&ir.Ref{Null: true, Named: "$go.type"}}, body)
}

func (g *gen) fillReflectStructFieldName() {
	name := "runtime.ReflectStructFieldName"
	if g.mod.LookupFunc(name) == nil || !emptyBody(g.mod.LookupFunc(name)) {
		return
	}
	anyT := &ir.Ref{Null: true, Heap: ir.HeapAny}
	extra := &ir.Var{Name: "extra", Typ: anyT}
	i := &ir.Var{Name: "i", Typ: ir.TypeI32}
	exTd := g.mod.LookupType("$go.extra.struct")
	if exTd == nil || !extraHasField(exTd, "typeID") || g.mod.LookupFunc(fieldNameAtFn) == nil {
		g.replaceBody(name, []*ir.Var{extra, i}, []ir.Type{&ir.Ref{Named: "$go.string"}}, &ir.Seq{Stmts: []ir.Stmt{
			&ir.Return{Results: []ir.Expr{g.stringConstExpr("")}},
		}})
		return
	}
	exTy := &ir.Ref{Named: "$go.extra.struct"}
	strTy := &ir.Ref{Named: "$go.string"}
	ex := &ir.Var{Name: "ex", Typ: exTy}
	tid := &ir.Var{Name: "tid", Typ: ir.TypeI32}
	body := &ir.Seq{Stmts: []ir.Stmt{
		&ir.VarDef{Var: ex}, &ir.VarDef{Var: tid},
		&ir.If{
			Cond: &ir.Instr{Op: ir.OpRefIsNull, Args: []ir.Expr{&ir.Name{Raw: "extra", Var: extra}}},
			Then: &ir.Seq{Stmts: []ir.Stmt{&ir.Return{Results: []ir.Expr{g.stringConstExpr("")}}}},
			Else: &ir.Seq{Stmts: []ir.Stmt{
				&ir.Assign{Lhs: []ir.Dest{{Name: "ex", Var: ex}}, Rhs: &ir.Instr{
					Op: ir.OpRefCast, Type: exTy, Args: []ir.Expr{&ir.Name{Raw: "extra", Var: extra}},
				}},
				&ir.Assign{Lhs: []ir.Dest{{Name: "tid", Var: tid}}, Rhs: &ir.Instr{
					Op: ir.OpStructGet, Type: exTy, Field: "typeID",
					Args: []ir.Expr{&ir.Name{Raw: "ex", Var: ex}},
				}},
				&ir.Return{Results: []ir.Expr{&ir.Instr{
					Op:   ir.OpCall,
					Func: fieldNameAtFn,
					Type: strTy,
					Args: []ir.Expr{&ir.Name{Raw: "tid", Var: tid}, &ir.Name{Raw: "i", Var: i}},
				}}},
			}},
		},
		&ir.Unreachable{},
	}}
	g.replaceBody(name, []*ir.Var{extra, i}, []ir.Type{strTy}, body)
}

func (g *gen) fillReflectStructFieldTag() {
	name := "runtime.ReflectStructFieldTag"
	if g.mod.LookupFunc(name) == nil || !emptyBody(g.mod.LookupFunc(name)) {
		return
	}
	anyT := &ir.Ref{Null: true, Heap: ir.HeapAny}
	extra := &ir.Var{Name: "extra", Typ: anyT}
	i := &ir.Var{Name: "i", Typ: ir.TypeI32}
	exTd := g.mod.LookupType("$go.extra.struct")
	if exTd == nil || !extraHasField(exTd, "typeID") {
		g.replaceBody(name, []*ir.Var{extra, i}, []ir.Type{&ir.Ref{Named: "$go.string"}}, &ir.Seq{Stmts: []ir.Stmt{
			&ir.Return{Results: []ir.Expr{g.stringConstExpr("")}},
		}})
		return
	}
	exTy := &ir.Ref{Named: "$go.extra.struct"}
	strTy := &ir.Ref{Named: "$go.string"}
	ex := &ir.Var{Name: "ex", Typ: exTy}
	tid := &ir.Var{Name: "tid", Typ: ir.TypeI32}
	atFn := fieldTagAtFn
	if g.mod.LookupFunc(atFn) == nil {
		// No tagged structs in the program — always empty.
		g.replaceBody(name, []*ir.Var{extra, i}, []ir.Type{strTy}, &ir.Seq{Stmts: []ir.Stmt{
			&ir.Return{Results: []ir.Expr{g.stringConstExpr("")}},
		}})
		return
	}
	body := &ir.Seq{Stmts: []ir.Stmt{
		&ir.VarDef{Var: ex}, &ir.VarDef{Var: tid},
		&ir.If{
			Cond: &ir.Instr{Op: ir.OpRefIsNull, Args: []ir.Expr{&ir.Name{Raw: "extra", Var: extra}}},
			Then: &ir.Seq{Stmts: []ir.Stmt{&ir.Return{Results: []ir.Expr{g.stringConstExpr("")}}}},
			Else: &ir.Seq{Stmts: []ir.Stmt{
				&ir.Assign{Lhs: []ir.Dest{{Name: "ex", Var: ex}}, Rhs: &ir.Instr{
					Op: ir.OpRefCast, Type: exTy, Args: []ir.Expr{&ir.Name{Raw: "extra", Var: extra}},
				}},
				&ir.Assign{Lhs: []ir.Dest{{Name: "tid", Var: tid}}, Rhs: &ir.Instr{
					Op: ir.OpStructGet, Type: exTy, Field: "typeID",
					Args: []ir.Expr{&ir.Name{Raw: "ex", Var: ex}},
				}},
				&ir.Return{Results: []ir.Expr{&ir.Instr{
					Op:   ir.OpCall,
					Func: atFn,
					Type: strTy,
					Args: []ir.Expr{&ir.Name{Raw: "tid", Var: tid}, &ir.Name{Raw: "i", Var: i}},
				}}},
			}},
		},
		&ir.Unreachable{},
	}}
	g.replaceBody(name, []*ir.Var{extra, i}, []ir.Type{strTy}, body)
}

func (g *gen) fillReflectStructFieldAnonymous() {
	name := "runtime.ReflectStructFieldAnonymous"
	if g.mod.LookupFunc(name) == nil || !emptyBody(g.mod.LookupFunc(name)) {
		return
	}
	anyT := &ir.Ref{Null: true, Heap: ir.HeapAny}
	extra := &ir.Var{Name: "extra", Typ: anyT}
	i := &ir.Var{Name: "i", Typ: ir.TypeI32}
	exTd := g.mod.LookupType("$go.extra.struct")
	if !extraHasField(exTd, "anonBits") {
		g.replaceBody(name, []*ir.Var{extra, i}, []ir.Type{ir.TypeI32}, &ir.Seq{Stmts: []ir.Stmt{
			&ir.Return{Results: []ir.Expr{&ir.Const{Op: ir.OpI32Const, I64: 0}}},
		}})
		return
	}
	exTy := &ir.Ref{Named: "$go.extra.struct"}
	ex := &ir.Var{Name: "ex", Typ: exTy}
	bits := &ir.Var{Name: "bits", Typ: ir.TypeI32}
	body := &ir.Seq{Stmts: []ir.Stmt{
		&ir.VarDef{Var: ex}, &ir.VarDef{Var: bits},
		&ir.If{
			Cond: &ir.Instr{Op: ir.OpRefIsNull, Args: []ir.Expr{&ir.Name{Raw: "extra", Var: extra}}},
			Then: &ir.Seq{Stmts: []ir.Stmt{&ir.Return{Results: []ir.Expr{&ir.Const{Op: ir.OpI32Const, I64: 0}}}}},
			Else: &ir.Seq{Stmts: []ir.Stmt{
				&ir.Assign{Lhs: []ir.Dest{{Name: "ex", Var: ex}}, Rhs: &ir.Instr{
					Op: ir.OpRefCast, Type: exTy, Args: []ir.Expr{&ir.Name{Raw: "extra", Var: extra}},
				}},
				&ir.Assign{Lhs: []ir.Dest{{Name: "bits", Var: bits}}, Rhs: &ir.Instr{
					Op: ir.OpStructGet, Type: exTy, Field: "anonBits",
					Args: []ir.Expr{&ir.Name{Raw: "ex", Var: ex}},
				}},
				// (anonBits >> i) & 1
				&ir.Return{Results: []ir.Expr{&ir.Instr{
					Op: ir.OpI32And,
					Args: []ir.Expr{
						&ir.Instr{Op: ir.OpI32ShrU, Args: []ir.Expr{
							&ir.Name{Raw: "bits", Var: bits},
							&ir.Name{Raw: "i", Var: i},
						}},
						&ir.Const{Op: ir.OpI32Const, I64: 1},
					},
				}}},
			}},
		},
		&ir.Unreachable{},
	}}
	g.replaceBody(name, []*ir.Var{extra, i}, []ir.Type{ir.TypeI32}, body)
}

func (g *gen) fillReflectSliceElem() {
	g.fillReflectElemField("runtime.ReflectSliceElem", "$go.extra.slice")
}

func (g *gen) fillReflectPtrElem() {
	g.fillReflectElemField("runtime.ReflectPtrElem", "$go.extra.ptr")
}

func (g *gen) fillReflectElemField(name, extraType string) {
	anyT := &ir.Ref{Null: true, Heap: ir.HeapAny}
	extra := &ir.Var{Name: "extra", Typ: anyT}
	nullT := &ir.Instr{Op: ir.OpRefNull, Type: &ir.Ref{Null: true, Named: "$go.type"}}
	if g.mod.LookupType(extraType) == nil {
		g.replaceBody(name, []*ir.Var{extra}, []ir.Type{&ir.Ref{Null: true, Named: "$go.type"}}, &ir.Seq{Stmts: []ir.Stmt{
			&ir.Return{Results: []ir.Expr{nullT}},
		}})
		return
	}
	exTy := &ir.Ref{Named: extraType}
	ex := &ir.Var{Name: "ex", Typ: exTy}
	body := &ir.Seq{Stmts: []ir.Stmt{
		&ir.VarDef{Var: ex},
		&ir.If{
			Cond: &ir.Instr{Op: ir.OpRefIsNull, Args: []ir.Expr{&ir.Name{Raw: "extra", Var: extra}}},
			Then: &ir.Seq{Stmts: []ir.Stmt{&ir.Return{Results: []ir.Expr{nullT}}}},
			Else: &ir.Seq{Stmts: []ir.Stmt{
				&ir.Assign{Lhs: []ir.Dest{{Name: "ex", Var: ex}}, Rhs: &ir.Instr{
					Op: ir.OpRefCast, Type: exTy, Args: []ir.Expr{&ir.Name{Raw: "extra", Var: extra}},
				}},
				&ir.Return{Results: []ir.Expr{&ir.Instr{
					Op: ir.OpStructGet, Type: exTy, Field: "elem",
					Args: []ir.Expr{&ir.Name{Raw: "ex", Var: ex}},
				}}},
			}},
		},
		&ir.Unreachable{},
	}}
	g.replaceBody(name, []*ir.Var{extra}, []ir.Type{&ir.Ref{Null: true, Named: "$go.type"}}, body)
}

func (g *gen) fillReflectMapKey() {
	g.fillReflectMapField("runtime.ReflectMapKey", "key")
}

func (g *gen) fillReflectMapElem() {
	g.fillReflectMapField("runtime.ReflectMapElem", "elem")
}

func (g *gen) fillReflectMapField(name, field string) {
	anyT := &ir.Ref{Null: true, Heap: ir.HeapAny}
	extra := &ir.Var{Name: "extra", Typ: anyT}
	nullT := &ir.Instr{Op: ir.OpRefNull, Type: &ir.Ref{Null: true, Named: "$go.type"}}
	if g.mod.LookupType("$go.extra.map") == nil {
		g.replaceBody(name, []*ir.Var{extra}, []ir.Type{&ir.Ref{Null: true, Named: "$go.type"}}, &ir.Seq{Stmts: []ir.Stmt{
			&ir.Return{Results: []ir.Expr{nullT}},
		}})
		return
	}
	exTy := &ir.Ref{Named: "$go.extra.map"}
	ex := &ir.Var{Name: "ex", Typ: exTy}
	body := &ir.Seq{Stmts: []ir.Stmt{
		&ir.VarDef{Var: ex},
		&ir.If{
			Cond: &ir.Instr{Op: ir.OpRefIsNull, Args: []ir.Expr{&ir.Name{Raw: "extra", Var: extra}}},
			Then: &ir.Seq{Stmts: []ir.Stmt{&ir.Return{Results: []ir.Expr{nullT}}}},
			Else: &ir.Seq{Stmts: []ir.Stmt{
				&ir.Assign{Lhs: []ir.Dest{{Name: "ex", Var: ex}}, Rhs: &ir.Instr{
					Op: ir.OpRefCast, Type: exTy, Args: []ir.Expr{&ir.Name{Raw: "extra", Var: extra}},
				}},
				&ir.Return{Results: []ir.Expr{&ir.Instr{
					Op: ir.OpStructGet, Type: exTy, Field: field,
					Args: []ir.Expr{&ir.Name{Raw: "ex", Var: ex}},
				}}},
			}},
		},
		&ir.Unreachable{},
	}}
	g.replaceBody(name, []*ir.Var{extra}, []ir.Type{&ir.Ref{Null: true, Named: "$go.type"}}, body)
}

// fillReflectSliceOf builds runtime.ReflectSliceOf(t) → descriptor for []T
// via a dense id dispatch over types present after closeUniverse.
func (g *gen) fillReflectSliceOf() {
	g.fillReflectCtorByElemID("runtime.ReflectSliceOf", func(elem *typeRec) *typeRec {
		if elem.goType == nil {
			return nil
		}
		want := TypeKey(types.NewSlice(elem.goType))
		return g.types[want]
	})
}

// fillReflectArrayOf builds runtime.ReflectArrayOf(n, t) → [n]T when present.
func (g *gen) fillReflectArrayOf() {
	name := "runtime.ReflectArrayOf"
	f := g.mod.LookupFunc(name)
	if f == nil || !emptyBody(f) {
		return
	}
	typeTy := &ir.Ref{Null: true, Named: "$go.type"}
	nV := &ir.Var{Name: "n", Typ: ir.TypeI32}
	t := &ir.Var{Name: "t", Typ: typeTy}
	nullT := &ir.Instr{Op: ir.OpRefNull, Type: typeTy}
	idV := &ir.Var{Name: "id", Typ: ir.TypeI32}

	type arm struct {
		id, n  int32
		global string
	}
	var arms []arm
	keys := make([]string, 0, len(g.types))
	for k := range g.types {
		keys = append(keys, k)
	}
	sortStrings(keys)
	for _, k := range keys {
		arr := g.types[k]
		if arr == nil || arr.goType == nil || arr.global == "" {
			continue
		}
		a, ok := types.Unalias(arr.goType).Underlying().(*types.Array)
		if !ok || a.Len() < 0 || a.Len() > 1<<28 {
			continue
		}
		elem := g.types[TypeKey(a.Elem())]
		if elem == nil || elem.id < 0 {
			continue
		}
		arms = append(arms, arm{id: elem.id, n: int32(a.Len()), global: arr.global})
	}

	var chain ir.Stmt = &ir.Return{Results: []ir.Expr{nullT}}
	for i := len(arms) - 1; i >= 0; i-- {
		a := arms[i]
		chain = &ir.If{
			Cond: &ir.Instr{Op: ir.OpI32And, Args: []ir.Expr{
				&ir.Instr{Op: ir.OpI32Eq, Args: []ir.Expr{
					&ir.Name{Raw: "id", Var: idV},
					&ir.Const{Op: ir.OpI32Const, I64: int64(a.id)},
				}},
				&ir.Instr{Op: ir.OpI32Eq, Args: []ir.Expr{
					&ir.Name{Raw: "n", Var: nV},
					&ir.Const{Op: ir.OpI32Const, I64: int64(a.n)},
				}},
			}},
			Then: &ir.Seq{Stmts: []ir.Stmt{&ir.Return{Results: []ir.Expr{
				&ir.Instr{Op: ir.OpGlobalGet, Global: a.global},
			}}}},
			Else: &ir.Seq{Stmts: []ir.Stmt{chain}},
		}
	}

	body := &ir.Seq{Stmts: []ir.Stmt{
		&ir.VarDef{Var: idV},
		&ir.If{
			Cond: &ir.Instr{Op: ir.OpRefIsNull, Args: []ir.Expr{&ir.Name{Raw: "t", Var: t}}},
			Then: &ir.Seq{Stmts: []ir.Stmt{&ir.Return{Results: []ir.Expr{nullT}}}},
			Else: &ir.Seq{Stmts: []ir.Stmt{
				&ir.Assign{Lhs: []ir.Dest{{Name: "id", Var: idV}}, Rhs: &ir.Instr{
					Op: ir.OpStructGet, Type: &ir.Ref{Named: "$go.type"}, Field: "id",
					Args: []ir.Expr{&ir.Name{Raw: "t", Var: t}},
				}},
				chain,
			}},
		},
		&ir.Unreachable{},
	}}
	g.replaceBody(name, []*ir.Var{nV, t}, []ir.Type{typeTy}, body)
}

func (g *gen) fillReflectPointerTo() {
	g.fillReflectCtorByElemID("runtime.ReflectPointerTo", func(elem *typeRec) *typeRec {
		if elem.goType == nil {
			return nil
		}
		want := TypeKey(types.NewPointer(elem.goType))
		return g.types[want]
	})
}

// fillReflectImplements returns true when t implements interface u.
// Pairs come from emitted itabs plus go/types.Implements over the closed
// universe (iface→iface and concretes with no itab yet). Needed for
// encoding/json omitzero: TypeFor[isZeroer]() vs field-typed isZeroer, and
// NonZeroStruct.IsZero without a prior OpIfaceMake.
func (g *gen) fillReflectImplements() {
	name := "runtime.ReflectImplements"
	f := g.mod.LookupFunc(name)
	if f == nil || !emptyBody(f) {
		return
	}
	typeTy := &ir.Ref{Null: true, Named: "$go.type"}
	t := &ir.Var{Name: "t", Typ: typeTy}
	u := &ir.Var{Name: "u", Typ: typeTy}
	tid := &ir.Var{Name: "tid", Typ: ir.TypeI32}
	uid := &ir.Var{Name: "uid", Typ: ir.TypeI32}
	falseC := &ir.Const{Op: ir.OpI32Const, I64: 0}
	trueC := &ir.Const{Op: ir.OpI32Const, I64: 1}

	type pair struct{ tid, uid int32 }
	seen := map[pair]bool{}
	var pairs []pair
	add := func(concKey, ifaceKey string) {
		ct := g.types[concKey]
		itIface := g.types[ifaceKey]
		if ct == nil || itIface == nil || ct.id < 0 || itIface.id < 0 {
			return
		}
		p := pair{tid: ct.id, uid: itIface.id}
		if seen[p] {
			return
		}
		seen[p] = true
		pairs = append(pairs, p)
	}
	for _, it := range g.itabs {
		if it == nil {
			continue
		}
		add(it.concKey, it.ifaceKey)
	}
	// Collect interface descriptors. Empty ifaces (any / interface{}) are
	// handled with a uid fast-path below — every type implements them.
	var ifaces []*typeRec
	var emptyUIDs []int32
	for _, tr := range g.types {
		if tr == nil || !tr.descOK || tr.goType == nil || tr.id < 0 {
			continue
		}
		iface, ok := types.Unalias(tr.goType).Underlying().(*types.Interface)
		if !ok {
			continue
		}
		ifaces = append(ifaces, tr)
		if iface.Empty() || tr.key == "any" || tr.key == "interface{}" {
			emptyUIDs = append(emptyUIDs, tr.id)
		}
	}
	// go/types Implements for live concretes × every non-empty interface in
	// the descriptor set (assert targets and TypeFor'd ifaces). Including *T
	// covers json t.Implements / PointerTo(t).Implements without a prior
	// static iface.make. Avoid the old all-types × all-ifaces cross product:
	// that inflated ReflectImplements to ~11 KiB for fmt.Println("hello").
	for _, ifaceRec := range ifaces {
		iface, _ := types.Unalias(ifaceRec.goType).Underlying().(*types.Interface)
		if iface == nil || iface.Empty() {
			continue
		}
		for concKey := range g.liveAnyConcretes {
			tr := g.types[concKey]
			if tr == nil || tr.goType == nil {
				continue
			}
			if g.implementsForItab(tr.goType, iface) {
				add(concKey, ifaceRec.key)
			}
			if _, isPtr := types.Unalias(tr.goType).(*types.Pointer); !isPtr {
				pt := types.NewPointer(tr.goType)
				pk := TypeKey(pt)
				g.needTypeKey(pk)
				if ptr := g.types[pk]; ptr != nil {
					if ptr.goType == nil {
						ptr.goType = pt
					}
					if g.implementsForItab(pt, iface) {
						add(pk, ifaceRec.key)
					}
				}
			}
		}
		// Interface×interface pairs (J.Implements(I), I.Implements(L)).
		// liveAnyConcretes never holds interface types, so the loop above
		// alone would make every iface-to-iface Implements return false.
		for _, other := range ifaces {
			if other == nil || other.goType == nil {
				continue
			}
			if g.implementsForItab(other.goType, iface) {
				add(other.key, ifaceRec.key)
			}
		}
	}
	// Stable order for deterministic IR.
	for i := 0; i < len(pairs); i++ {
		for j := i + 1; j < len(pairs); j++ {
			if pairs[j].tid < pairs[i].tid || (pairs[j].tid == pairs[i].tid && pairs[j].uid < pairs[i].uid) {
				pairs[i], pairs[j] = pairs[j], pairs[i]
			}
		}
	}
	for i := 0; i < len(emptyUIDs); i++ {
		for j := i + 1; j < len(emptyUIDs); j++ {
			if emptyUIDs[j] < emptyUIDs[i] {
				emptyUIDs[i], emptyUIDs[j] = emptyUIDs[j], emptyUIDs[i]
			}
		}
	}

	packed := make([]implPair, len(pairs))
	for i, p := range pairs {
		packed[i] = implPair{tid: p.tid, uid: p.uid}
	}
	g.installImplementsTable(emptyUIDs, packed)
	g.emitTypeNameLoad32()

	bytesTy := &ir.Ref{Named: "$go.bytes"}
	blob := &ir.Var{Name: "blob", Typ: bytesTy}
	off := &ir.Var{Name: "off", Typ: ir.TypeI32}
	idx := &ir.Var{Name: "i", Typ: ir.TypeI32}
	n := &ir.Var{Name: "n", Typ: ir.TypeI32}
	nEmpty := &ir.Var{Name: "nEmpty", Typ: ir.TypeI32}
	rid := &ir.Var{Name: "rid", Typ: ir.TypeI32}
	ruid := &ir.Var{Name: "ruid", Typ: ir.TypeI32}

	load := func(at ir.Expr) ir.Expr {
		return &ir.Instr{Op: ir.OpCall, Func: typeNameLoad32, Args: []ir.Expr{
			&ir.Name{Raw: "blob", Var: blob},
			at,
		}}
	}

	emptyLoop := &ir.Seq{Stmts: []ir.Stmt{
		&ir.Br{Label: "$im.empty.break", Cond: &ir.Instr{Op: ir.OpI32GeU, Args: []ir.Expr{
			&ir.Name{Raw: "i", Var: idx},
			&ir.Name{Raw: "nEmpty", Var: nEmpty},
		}}},
		&ir.Assign{Lhs: []ir.Dest{{Name: "rid", Var: rid}}, Rhs: load(&ir.Name{Raw: "off", Var: off})},
		&ir.If{
			Cond: &ir.Instr{Op: ir.OpI32Eq, Args: []ir.Expr{
				&ir.Name{Raw: "rid", Var: rid},
				&ir.Name{Raw: "uid", Var: uid},
			}},
			Then: &ir.Seq{Stmts: []ir.Stmt{&ir.Return{Results: []ir.Expr{trueC}}}},
			Else: &ir.Seq{},
		},
		&ir.Assign{Lhs: []ir.Dest{{Name: "off", Var: off}}, Rhs: &ir.Instr{Op: ir.OpI32Add, Args: []ir.Expr{
			&ir.Name{Raw: "off", Var: off},
			&ir.Const{Op: ir.OpI32Const, I64: 4},
		}}},
		&ir.Assign{Lhs: []ir.Dest{{Name: "i", Var: idx}}, Rhs: &ir.Instr{Op: ir.OpI32Add, Args: []ir.Expr{
			&ir.Name{Raw: "i", Var: idx},
			&ir.Const{Op: ir.OpI32Const, I64: 1},
		}}},
		&ir.Br{Label: "$im.empty.loop"},
	}}
	pairLoop := &ir.Seq{Stmts: []ir.Stmt{
		&ir.Br{Label: "$im.pair.break", Cond: &ir.Instr{Op: ir.OpI32GeU, Args: []ir.Expr{
			&ir.Name{Raw: "i", Var: idx},
			&ir.Name{Raw: "n", Var: n},
		}}},
		&ir.Assign{Lhs: []ir.Dest{{Name: "rid", Var: rid}}, Rhs: load(&ir.Name{Raw: "off", Var: off})},
		&ir.Assign{Lhs: []ir.Dest{{Name: "ruid", Var: ruid}}, Rhs: load(&ir.Instr{Op: ir.OpI32Add, Args: []ir.Expr{
			&ir.Name{Raw: "off", Var: off},
			&ir.Const{Op: ir.OpI32Const, I64: 4},
		}})},
		&ir.If{
			Cond: &ir.Instr{Op: ir.OpI32And, Args: []ir.Expr{
				&ir.Instr{Op: ir.OpI32Eq, Args: []ir.Expr{
					&ir.Name{Raw: "rid", Var: rid},
					&ir.Name{Raw: "tid", Var: tid},
				}},
				&ir.Instr{Op: ir.OpI32Eq, Args: []ir.Expr{
					&ir.Name{Raw: "ruid", Var: ruid},
					&ir.Name{Raw: "uid", Var: uid},
				}},
			}},
			Then: &ir.Seq{Stmts: []ir.Stmt{&ir.Return{Results: []ir.Expr{trueC}}}},
			Else: &ir.Seq{},
		},
		&ir.Assign{Lhs: []ir.Dest{{Name: "off", Var: off}}, Rhs: &ir.Instr{Op: ir.OpI32Add, Args: []ir.Expr{
			&ir.Name{Raw: "off", Var: off},
			&ir.Const{Op: ir.OpI32Const, I64: 8},
		}}},
		&ir.Assign{Lhs: []ir.Dest{{Name: "i", Var: idx}}, Rhs: &ir.Instr{Op: ir.OpI32Add, Args: []ir.Expr{
			&ir.Name{Raw: "i", Var: idx},
			&ir.Const{Op: ir.OpI32Const, I64: 1},
		}}},
		&ir.Br{Label: "$im.pair.loop"},
	}}

	body := &ir.Seq{Stmts: []ir.Stmt{
		&ir.VarDef{Var: tid}, &ir.VarDef{Var: uid},
		&ir.VarDef{Var: blob}, &ir.VarDef{Var: off},
		&ir.VarDef{Var: idx}, &ir.VarDef{Var: n},
		&ir.VarDef{Var: nEmpty}, &ir.VarDef{Var: rid}, &ir.VarDef{Var: ruid},
		&ir.If{
			Cond: &ir.Instr{Op: ir.OpRefIsNull, Args: []ir.Expr{&ir.Name{Raw: "t", Var: t}}},
			Then: &ir.Seq{Stmts: []ir.Stmt{&ir.Return{Results: []ir.Expr{falseC}}}},
			Else: &ir.Seq{Stmts: []ir.Stmt{
				&ir.If{
					Cond: &ir.Instr{Op: ir.OpRefIsNull, Args: []ir.Expr{&ir.Name{Raw: "u", Var: u}}},
					Then: &ir.Seq{Stmts: []ir.Stmt{&ir.Return{Results: []ir.Expr{falseC}}}},
					Else: &ir.Seq{Stmts: []ir.Stmt{
						&ir.Assign{Lhs: []ir.Dest{{Name: "tid", Var: tid}}, Rhs: &ir.Instr{
							Op: ir.OpStructGet, Type: &ir.Ref{Named: "$go.type"}, Field: "id",
							Args: []ir.Expr{&ir.Name{Raw: "t", Var: t}},
						}},
						&ir.Assign{Lhs: []ir.Dest{{Name: "uid", Var: uid}}, Rhs: &ir.Instr{
							Op: ir.OpStructGet, Type: &ir.Ref{Named: "$go.type"}, Field: "id",
							Args: []ir.Expr{&ir.Name{Raw: "u", Var: u}},
						}},
						&ir.Assign{Lhs: []ir.Dest{{Name: "blob", Var: blob}}, Rhs: &ir.Instr{
							Op: ir.OpArrayNewData, Type: bytesTy, Data: implementsTable,
						}},
						&ir.Assign{Lhs: []ir.Dest{{Name: "n", Var: n}}, Rhs: load(&ir.Const{Op: ir.OpI32Const, I64: 0})},
						&ir.Assign{Lhs: []ir.Dest{{Name: "nEmpty", Var: nEmpty}}, Rhs: load(&ir.Const{Op: ir.OpI32Const, I64: 4})},
						&ir.Assign{Lhs: []ir.Dest{{Name: "off", Var: off}}, Rhs: &ir.Const{Op: ir.OpI32Const, I64: 8}},
						&ir.Assign{Lhs: []ir.Dest{{Name: "i", Var: idx}}, Rhs: &ir.Const{Op: ir.OpI32Const, I64: 0}},
						&ir.Block{Name: "$im.empty.break", Body: &ir.Seq{Stmts: []ir.Stmt{
							&ir.Loop{Name: "$im.empty.loop", Body: emptyLoop},
						}}},
						&ir.Assign{Lhs: []ir.Dest{{Name: "i", Var: idx}}, Rhs: &ir.Const{Op: ir.OpI32Const, I64: 0}},
						&ir.Block{Name: "$im.pair.break", Body: &ir.Seq{Stmts: []ir.Stmt{
							&ir.Loop{Name: "$im.pair.loop", Body: pairLoop},
						}}},
						&ir.Return{Results: []ir.Expr{falseC}},
					}},
				},
			}},
		},
		&ir.Unreachable{},
	}}
	g.replaceBody(name, []*ir.Var{t, u}, []ir.Type{ir.TypeI32}, body)
}

func (g *gen) fillReflectMapOfEmpty() {
	empty := types.NewStruct(nil, nil)
	g.fillReflectCtorByElemID("runtime.ReflectMapOfEmpty", func(elem *typeRec) *typeRec {
		if elem.goType == nil || !types.Comparable(elem.goType) {
			return nil
		}
		want := TypeKey(types.NewMap(elem.goType, empty))
		return g.types[want]
	})
}

func (g *gen) compiledTypeGlobals() []*typeRec {
	keys := make([]string, 0, len(g.types))
	for k := range g.types {
		keys = append(keys, k)
	}
	sortStrings(keys)
	var out []*typeRec
	for _, k := range keys {
		tr := g.types[k]
		if tr == nil || tr.global == "" {
			continue
		}
		out = append(out, tr)
	}
	return out
}

// fillReflectTypeTable implements runtime.ReflectTypeCount / ReflectTypeAt so
// StructOf and friends can reuse a compiled descriptor when the shape matches.
func (g *gen) fillReflectTypeTable() {
	if !g.needsDynReflect() {
		return
	}
	recs := g.compiledTypeGlobals()
	countName := "runtime.ReflectTypeCount"
	if f := g.mod.LookupFunc(countName); f != nil && emptyBody(f) {
		g.replaceBody(countName, nil, []ir.Type{ir.TypeI32}, &ir.Seq{Stmts: []ir.Stmt{
			&ir.Return{Results: []ir.Expr{&ir.Const{Op: ir.OpI32Const, I64: int64(len(recs))}}},
		}})
	}
	atName := "runtime.ReflectTypeAt"
	f := g.mod.LookupFunc(atName)
	if f == nil || !emptyBody(f) {
		return
	}
	typeTy := &ir.Ref{Null: true, Named: "$go.type"}
	iV := &ir.Var{Name: "i", Typ: ir.TypeI32}
	nullT := &ir.Instr{Op: ir.OpRefNull, Type: typeTy}
	ids := make([]int32, len(recs))
	for i := range recs {
		ids[i] = int32(i)
	}
	dispatch := buildIDDispatch(iV, ids, func(id int32) ir.Stmt {
		return &ir.Return{Results: []ir.Expr{
			&ir.Instr{Op: ir.OpGlobalGet, Global: recs[id].global},
		}}
	}, &ir.Return{Results: []ir.Expr{nullT}})
	g.replaceBody(atName, []*ir.Var{iV}, []ir.Type{typeTy}, &ir.Seq{Stmts: []ir.Stmt{
		dispatch,
		&ir.Unreachable{},
	}})
}

// fillReflectCtorByElemID replaces a body-less runtime helper that maps an
// element/key descriptor to a constructed type descriptor by dense id.
func (g *gen) fillReflectCtorByElemID(name string, lookup func(*typeRec) *typeRec) {
	f := g.mod.LookupFunc(name)
	if f == nil || !emptyBody(f) {
		return
	}
	typeTy := &ir.Ref{Null: true, Named: "$go.type"}
	t := &ir.Var{Name: "t", Typ: typeTy}
	nullT := &ir.Instr{Op: ir.OpRefNull, Type: typeTy}
	idV := &ir.Var{Name: "id", Typ: ir.TypeI32}

	// Build id → result global mapping from known descriptors.
	type arm struct {
		id     int32
		global string
	}
	var arms []arm
	keys := make([]string, 0, len(g.types))
	for k := range g.types {
		keys = append(keys, k)
	}
	sortStrings(keys)
	for _, k := range keys {
		elem := g.types[k]
		if elem == nil || elem.id < 0 {
			continue
		}
		res := lookup(elem)
		if res == nil || res.global == "" {
			continue
		}
		arms = append(arms, arm{id: elem.id, global: res.global})
	}

	ids := make([]int32, len(arms))
	globals := make(map[int32]string, len(arms))
	for i, a := range arms {
		ids[i] = a.id
		globals[a.id] = a.global
	}
	dispatch := buildIDDispatch(idV, ids, func(id int32) ir.Stmt {
		return &ir.Return{Results: []ir.Expr{
			&ir.Instr{Op: ir.OpGlobalGet, Global: globals[id]},
		}}
	}, &ir.Return{Results: []ir.Expr{nullT}})

	body := &ir.Seq{Stmts: []ir.Stmt{
		&ir.VarDef{Var: idV},
		&ir.If{
			Cond: &ir.Instr{Op: ir.OpRefIsNull, Args: []ir.Expr{&ir.Name{Raw: "t", Var: t}}},
			Then: &ir.Seq{Stmts: []ir.Stmt{&ir.Return{Results: []ir.Expr{nullT}}}},
			Else: &ir.Seq{Stmts: []ir.Stmt{
				&ir.Assign{Lhs: []ir.Dest{{Name: "id", Var: idV}}, Rhs: &ir.Instr{
					Op: ir.OpStructGet, Type: &ir.Ref{Named: "$go.type"}, Field: "id",
					Args: []ir.Expr{&ir.Name{Raw: "t", Var: t}},
				}},
				dispatch,
			}},
		},
		&ir.Unreachable{},
	}}
	g.replaceBody(name, []*ir.Var{t}, []ir.Type{typeTy}, body)
}

// buildIDDispatch lowers a dense id→action table to Switch (br_table) when the
// id span is compact (same density rule as ir.Verify), otherwise an if-chain.
// Sparse gaps must not explode into a huge br_table.
func buildIDDispatch(idV *ir.Var, ids []int32, thenFor func(id int32) ir.Stmt, fallback ir.Stmt) ir.Stmt {
	if len(ids) == 0 {
		return fallback
	}
	min, max := ids[0], ids[0]
	seen := map[int32]bool{}
	for _, id := range ids {
		seen[id] = true
		if id < min {
			min = id
		}
		if id > max {
			max = id
		}
	}
	width := int64(max) - int64(min) + 1
	dense := width > 0 && width <= 4*int64(len(ids))
	if dense {
		cases := make([]ir.Case, 0, len(ids))
		for id := range seen {
			cases = append(cases, ir.Case{
				Value: int64(id),
				Body:  &ir.Seq{Stmts: []ir.Stmt{thenFor(id)}},
			})
		}
		// Stable order for determinism.
		for i := 0; i < len(cases); i++ {
			for j := i + 1; j < len(cases); j++ {
				if cases[j].Value < cases[i].Value {
					cases[i], cases[j] = cases[j], cases[i]
				}
			}
		}
		return &ir.Switch{
			Tag:     &ir.Name{Raw: idV.Name, Var: idV},
			Cases:   cases,
			Default: &ir.Seq{Stmts: []ir.Stmt{fallback}},
			Dense:   true,
		}
	}
	var chain ir.Stmt = fallback
	for i := len(ids) - 1; i >= 0; i-- {
		id := ids[i]
		chain = &ir.If{
			Cond: &ir.Instr{Op: ir.OpI32Eq, Args: []ir.Expr{
				&ir.Name{Raw: idV.Name, Var: idV},
				&ir.Const{Op: ir.OpI32Const, I64: int64(id)},
			}},
			Then: &ir.Seq{Stmts: []ir.Stmt{thenFor(id)}},
			Else: &ir.Seq{Stmts: []ir.Stmt{chain}},
		}
	}
	return chain
}

// makeSliceBasicChecks emits shared len/cap panics used by ReflectMakeSlice
// once before per-type dispatch: len < 0, cap < 0, or len > cap.
// Intentionally omits maxMakeElems (1<<26): zero-sized element slices may use
// MaxInt (host Go allocates no backing store). Non-zero-size arms still enforce
// the engine limit under Field "nocheck" in RuntimeOps OpMakeSlice.
func makeSliceBasicChecks(ln, cp *ir.Var) []ir.Stmt {
	lenBad := &ir.Instr{Op: ir.OpI32LtS, Args: []ir.Expr{
		&ir.Name{Raw: ln.Name, Var: ln},
		&ir.Const{Op: ir.OpI32Const, I64: 0},
	}}
	capBad := &ir.Instr{Op: ir.OpI32Or, Args: []ir.Expr{
		&ir.Instr{Op: ir.OpI32LtS, Args: []ir.Expr{
			&ir.Name{Raw: cp.Name, Var: cp},
			&ir.Name{Raw: ln.Name, Var: ln},
		}},
		&ir.Instr{Op: ir.OpI32LtS, Args: []ir.Expr{
			&ir.Name{Raw: cp.Name, Var: cp},
			&ir.Const{Op: ir.OpI32Const, I64: 0},
		}},
	}}
	return []ir.Stmt{
		&ir.If{
			Cond: lenBad,
			Then: &ir.Seq{Stmts: []ir.Stmt{
				&ir.ExprStmt{X: &ir.Instr{Op: ir.OpCall, Func: "runtime.panicmakeslicelen"}},
				&ir.Unreachable{},
			}},
		},
		&ir.If{
			Cond: capBad,
			Then: &ir.Seq{Stmts: []ir.Stmt{
				&ir.ExprStmt{X: &ir.Instr{Op: ir.OpCall, Func: "runtime.panicmakeslicecap"}},
				&ir.Unreachable{},
			}},
		},
	}
}

func (g *gen) fillReflectUnboxI32() {
	g.fillReflectUnbox("runtime.ReflectUnboxI32", "$go.box.i32", ir.TypeI32)
}
func (g *gen) fillReflectUnboxI64() {
	g.fillReflectUnbox("runtime.ReflectUnboxI64", "$go.box.i64", ir.TypeI64)
}
func (g *gen) fillReflectUnboxF32() {
	g.fillReflectUnbox("runtime.ReflectUnboxF32", "$go.box.f32", ir.TypeF32)
}
func (g *gen) fillReflectUnboxF64() {
	g.fillReflectUnbox("runtime.ReflectUnboxF64", "$go.box.f64", ir.TypeF64)
}

// ensureReflectUnbox declares+fills a ReflectUnbox* helper for itab wraps.
// ensureWrapper may run without EnsureReflect (method5 / interface tests),
// and fillReflectHelpers runs before emitItab — so wraps must bring the
// helper in themselves rather than calling an unknown function.
func (g *gen) ensureReflectUnbox(name, box string, res ir.Type) {
	if g.mod.LookupFunc(name) == nil {
		anyT := &ir.Ref{Null: true, Heap: ir.HeapAny}
		g.mod.Funcs = append(g.mod.Funcs, &ir.Func{
			Name:    name,
			Params:  []*ir.Var{{Name: "data", Typ: anyT}},
			Results: []ir.Type{res},
			Body:    &ir.Seq{},
		})
	}
	g.fillReflectUnbox(name, box, res)
}

// ensureReflectString declares+fills runtime.ReflectString for *string value
// methods when reflect was never linked.
func (g *gen) ensureReflectString() {
	name := "runtime.ReflectString"
	if g.mod.LookupFunc(name) == nil {
		anyT := &ir.Ref{Null: true, Heap: ir.HeapAny}
		strTy := &ir.Ref{Named: "$go.string"}
		g.mod.Funcs = append(g.mod.Funcs, &ir.Func{
			Name:    name,
			Params:  []*ir.Var{{Name: "data", Typ: anyT}},
			Results: []ir.Type{strTy},
			Body:    &ir.Seq{},
		})
	}
	g.fillReflectString()
}

func (g *gen) ensureComplexTypes() {
	g.mod.InternType(&ir.TypeDef{
		Name: "$go.complex64", Kind: ir.TypeStruct, Super: "$go.object",
		Fields: []ir.Field{
			{Name: "real", Type: ir.TypeF32, Mut: true},
			{Name: "imag", Type: ir.TypeF32, Mut: true},
		},
	})
	g.mod.InternType(&ir.TypeDef{
		Name: "$go.complex128", Kind: ir.TypeStruct, Super: "$go.object",
		Fields: []ir.Field{
			{Name: "real", Type: ir.TypeF64, Mut: true},
			{Name: "imag", Type: ir.TypeF64, Mut: true},
		},
	})
}

func (g *gen) fillReflectComplex64() {
	name := "runtime.ReflectComplex64"
	f := g.mod.LookupFunc(name)
	if f == nil || !emptyBody(f) {
		return
	}
	g.ensureComplexTypes()
	anyT := &ir.Ref{Null: true, Heap: ir.HeapAny}
	c64 := &ir.Ref{Named: "$go.complex64"}
	c128 := &ir.Ref{Null: true, Named: "$go.complex128"}
	data := &ir.Var{Name: "data", Typ: anyT}
	c := &ir.Var{Name: "c", Typ: c64}
	zero := &ir.Instr{Op: ir.OpStructNew, Type: c128, Args: []ir.Expr{
		&ir.Const{Op: ir.OpF64Const, F64: 0},
		&ir.Const{Op: ir.OpF64Const, F64: 0},
	}}
	body := &ir.Seq{Stmts: []ir.Stmt{
		&ir.VarDef{Var: c},
		&ir.If{
			Cond: &ir.Instr{Op: ir.OpRefIsNull, Args: []ir.Expr{&ir.Name{Raw: "data", Var: data}}},
			Then: &ir.Seq{Stmts: []ir.Stmt{&ir.Return{Results: []ir.Expr{zero}}}},
			Else: &ir.Seq{Stmts: []ir.Stmt{
				&ir.If{
					Cond: &ir.Instr{Op: ir.OpRefTest, Type: c64, Args: []ir.Expr{&ir.Name{Raw: "data", Var: data}}},
					Then: &ir.Seq{Stmts: []ir.Stmt{
						&ir.Assign{Lhs: []ir.Dest{{Name: "c", Var: c}}, Rhs: &ir.Instr{
							Op: ir.OpRefCast, Type: c64, Args: []ir.Expr{&ir.Name{Raw: "data", Var: data}},
						}},
						&ir.Return{Results: []ir.Expr{&ir.Instr{
							Op: ir.OpStructNew, Type: c128,
							Args: []ir.Expr{
								&ir.Instr{Op: ir.OpF64PromoteF32, Args: []ir.Expr{&ir.Instr{
									Op: ir.OpStructGet, Type: c64, Field: "real",
									Args: []ir.Expr{&ir.Name{Raw: "c", Var: c}},
								}}},
								&ir.Instr{Op: ir.OpF64PromoteF32, Args: []ir.Expr{&ir.Instr{
									Op: ir.OpStructGet, Type: c64, Field: "imag",
									Args: []ir.Expr{&ir.Name{Raw: "c", Var: c}},
								}}},
							},
						}}},
					}},
					Else: &ir.Seq{Stmts: []ir.Stmt{&ir.Return{Results: []ir.Expr{zero}}}},
				},
			}},
		},
		&ir.Unreachable{},
	}}
	g.replaceBody(name, []*ir.Var{data}, []ir.Type{c128}, body)
}

func (g *gen) fillReflectComplex128() {
	name := "runtime.ReflectComplex128"
	f := g.mod.LookupFunc(name)
	if f == nil || !emptyBody(f) {
		return
	}
	g.ensureComplexTypes()
	anyT := &ir.Ref{Null: true, Heap: ir.HeapAny}
	c128 := &ir.Ref{Null: true, Named: "$go.complex128"}
	c64 := &ir.Ref{Named: "$go.complex64"}
	data := &ir.Var{Name: "data", Typ: anyT}
	c := &ir.Var{Name: "c", Typ: c64}
	zero := &ir.Instr{Op: ir.OpStructNew, Type: c128, Args: []ir.Expr{
		&ir.Const{Op: ir.OpF64Const, F64: 0},
		&ir.Const{Op: ir.OpF64Const, F64: 0},
	}}
	// Prefer ref.test: DeepEqual/Scan may pass complex64 data under a
	// Complex128 kind, or a non-complex leftover — never trap.
	body := &ir.Seq{Stmts: []ir.Stmt{
		&ir.VarDef{Var: c},
		&ir.If{
			Cond: &ir.Instr{Op: ir.OpRefIsNull, Args: []ir.Expr{&ir.Name{Raw: "data", Var: data}}},
			Then: &ir.Seq{Stmts: []ir.Stmt{&ir.Return{Results: []ir.Expr{zero}}}},
			Else: &ir.Seq{Stmts: []ir.Stmt{
				&ir.If{
					Cond: &ir.Instr{Op: ir.OpRefTest, Type: c128, Args: []ir.Expr{&ir.Name{Raw: "data", Var: data}}},
					Then: &ir.Seq{Stmts: []ir.Stmt{&ir.Return{Results: []ir.Expr{&ir.Instr{
						Op: ir.OpRefCast, Type: c128, Args: []ir.Expr{&ir.Name{Raw: "data", Var: data}},
					}}}}},
					Else: &ir.Seq{Stmts: []ir.Stmt{
						&ir.If{
							Cond: &ir.Instr{Op: ir.OpRefTest, Type: c64, Args: []ir.Expr{&ir.Name{Raw: "data", Var: data}}},
							Then: &ir.Seq{Stmts: []ir.Stmt{
								&ir.Assign{Lhs: []ir.Dest{{Name: "c", Var: c}}, Rhs: &ir.Instr{
									Op: ir.OpRefCast, Type: c64, Args: []ir.Expr{&ir.Name{Raw: "data", Var: data}},
								}},
								&ir.Return{Results: []ir.Expr{&ir.Instr{
									Op: ir.OpStructNew, Type: c128,
									Args: []ir.Expr{
										&ir.Instr{Op: ir.OpF64PromoteF32, Args: []ir.Expr{&ir.Instr{
											Op: ir.OpStructGet, Type: c64, Field: "real",
											Args: []ir.Expr{&ir.Name{Raw: "c", Var: c}},
										}}},
										&ir.Instr{Op: ir.OpF64PromoteF32, Args: []ir.Expr{&ir.Instr{
											Op: ir.OpStructGet, Type: c64, Field: "imag",
											Args: []ir.Expr{&ir.Name{Raw: "c", Var: c}},
										}}},
									},
								}}},
							}},
							Else: &ir.Seq{Stmts: []ir.Stmt{&ir.Return{Results: []ir.Expr{zero}}}},
						},
					}},
				},
			}},
		},
		&ir.Unreachable{},
	}}
	g.replaceBody(name, []*ir.Var{data}, []ir.Type{c128}, body)
}

// fillReflectSetComplex mutates dst's real/imag from src. Both args are
// $go.complex64 or $go.complex128 refs (New().Elem() addressable slots).
func (g *gen) fillReflectSetComplex() {
	name := "runtime.ReflectSetComplex"
	f := g.mod.LookupFunc(name)
	if f == nil || !emptyBody(f) {
		return
	}
	g.ensureComplexTypes()
	anyT := &ir.Ref{Null: true, Heap: ir.HeapAny}
	c128 := &ir.Ref{Named: "$go.complex128"}
	c64 := &ir.Ref{Named: "$go.complex64"}
	dst := &ir.Var{Name: "dst", Typ: anyT}
	src := &ir.Var{Name: "src", Typ: anyT}
	d128 := &ir.Var{Name: "d128", Typ: c128}
	s128 := &ir.Var{Name: "s128", Typ: c128}
	d64 := &ir.Var{Name: "d64", Typ: c64}
	s64 := &ir.Var{Name: "s64", Typ: c64}
	body := &ir.Seq{Stmts: []ir.Stmt{
		&ir.VarDef{Var: d128},
		&ir.VarDef{Var: s128},
		&ir.VarDef{Var: d64},
		&ir.VarDef{Var: s64},
		&ir.If{
			Cond: &ir.Instr{Op: ir.OpI32Or, Args: []ir.Expr{
				&ir.Instr{Op: ir.OpRefIsNull, Args: []ir.Expr{&ir.Name{Raw: "dst", Var: dst}}},
				&ir.Instr{Op: ir.OpRefIsNull, Args: []ir.Expr{&ir.Name{Raw: "src", Var: src}}},
			}},
			Then: &ir.Seq{Stmts: []ir.Stmt{&ir.Return{}}},
			Else: &ir.Seq{Stmts: []ir.Stmt{
				&ir.If{
					Cond: &ir.Instr{Op: ir.OpRefTest, Type: c128, Args: []ir.Expr{&ir.Name{Raw: "dst", Var: dst}}},
					Then: &ir.Seq{Stmts: []ir.Stmt{
						&ir.Assign{Lhs: []ir.Dest{{Name: "d128", Var: d128}}, Rhs: &ir.Instr{
							Op: ir.OpRefCast, Type: c128, Args: []ir.Expr{&ir.Name{Raw: "dst", Var: dst}},
						}},
						&ir.If{
							Cond: &ir.Instr{Op: ir.OpRefTest, Type: c128, Args: []ir.Expr{&ir.Name{Raw: "src", Var: src}}},
							Then: &ir.Seq{Stmts: []ir.Stmt{
								&ir.Assign{Lhs: []ir.Dest{{Name: "s128", Var: s128}}, Rhs: &ir.Instr{
									Op: ir.OpRefCast, Type: c128, Args: []ir.Expr{&ir.Name{Raw: "src", Var: src}},
								}},
								&ir.ExprStmt{X: &ir.Instr{
									Op: ir.OpStructSet, Type: c128, Field: "real",
									Args: []ir.Expr{
										&ir.Name{Raw: "d128", Var: d128},
										&ir.Instr{Op: ir.OpStructGet, Type: c128, Field: "real",
											Args: []ir.Expr{&ir.Name{Raw: "s128", Var: s128}}},
									},
								}},
								&ir.ExprStmt{X: &ir.Instr{
									Op: ir.OpStructSet, Type: c128, Field: "imag",
									Args: []ir.Expr{
										&ir.Name{Raw: "d128", Var: d128},
										&ir.Instr{Op: ir.OpStructGet, Type: c128, Field: "imag",
											Args: []ir.Expr{&ir.Name{Raw: "s128", Var: s128}}},
									},
								}},
								&ir.Return{},
							}},
							Else: &ir.Seq{Stmts: []ir.Stmt{
								&ir.If{
									Cond: &ir.Instr{Op: ir.OpRefTest, Type: c64, Args: []ir.Expr{&ir.Name{Raw: "src", Var: src}}},
									Then: &ir.Seq{Stmts: []ir.Stmt{
										&ir.Assign{Lhs: []ir.Dest{{Name: "s64", Var: s64}}, Rhs: &ir.Instr{
											Op: ir.OpRefCast, Type: c64, Args: []ir.Expr{&ir.Name{Raw: "src", Var: src}},
										}},
										&ir.ExprStmt{X: &ir.Instr{
											Op: ir.OpStructSet, Type: c128, Field: "real",
											Args: []ir.Expr{
												&ir.Name{Raw: "d128", Var: d128},
												&ir.Instr{Op: ir.OpF64PromoteF32, Args: []ir.Expr{&ir.Instr{
													Op: ir.OpStructGet, Type: c64, Field: "real",
													Args: []ir.Expr{&ir.Name{Raw: "s64", Var: s64}},
												}}},
											},
										}},
										&ir.ExprStmt{X: &ir.Instr{
											Op: ir.OpStructSet, Type: c128, Field: "imag",
											Args: []ir.Expr{
												&ir.Name{Raw: "d128", Var: d128},
												&ir.Instr{Op: ir.OpF64PromoteF32, Args: []ir.Expr{&ir.Instr{
													Op: ir.OpStructGet, Type: c64, Field: "imag",
													Args: []ir.Expr{&ir.Name{Raw: "s64", Var: s64}},
												}}},
											},
										}},
										&ir.Return{},
									}},
									Else: &ir.Seq{Stmts: []ir.Stmt{&ir.Return{}}},
								},
							}},
						},
					}},
					Else: &ir.Seq{Stmts: []ir.Stmt{
						&ir.If{
							Cond: &ir.Instr{Op: ir.OpRefTest, Type: c64, Args: []ir.Expr{&ir.Name{Raw: "dst", Var: dst}}},
							Then: &ir.Seq{Stmts: []ir.Stmt{
								&ir.Assign{Lhs: []ir.Dest{{Name: "d64", Var: d64}}, Rhs: &ir.Instr{
									Op: ir.OpRefCast, Type: c64, Args: []ir.Expr{&ir.Name{Raw: "dst", Var: dst}},
								}},
								&ir.If{
									Cond: &ir.Instr{Op: ir.OpRefTest, Type: c64, Args: []ir.Expr{&ir.Name{Raw: "src", Var: src}}},
									Then: &ir.Seq{Stmts: []ir.Stmt{
										&ir.Assign{Lhs: []ir.Dest{{Name: "s64", Var: s64}}, Rhs: &ir.Instr{
											Op: ir.OpRefCast, Type: c64, Args: []ir.Expr{&ir.Name{Raw: "src", Var: src}},
										}},
										&ir.ExprStmt{X: &ir.Instr{
											Op: ir.OpStructSet, Type: c64, Field: "real",
											Args: []ir.Expr{
												&ir.Name{Raw: "d64", Var: d64},
												&ir.Instr{Op: ir.OpStructGet, Type: c64, Field: "real",
													Args: []ir.Expr{&ir.Name{Raw: "s64", Var: s64}}},
											},
										}},
										&ir.ExprStmt{X: &ir.Instr{
											Op: ir.OpStructSet, Type: c64, Field: "imag",
											Args: []ir.Expr{
												&ir.Name{Raw: "d64", Var: d64},
												&ir.Instr{Op: ir.OpStructGet, Type: c64, Field: "imag",
													Args: []ir.Expr{&ir.Name{Raw: "s64", Var: s64}}},
											},
										}},
										&ir.Return{},
									}},
									Else: &ir.Seq{Stmts: []ir.Stmt{
										&ir.If{
											Cond: &ir.Instr{Op: ir.OpRefTest, Type: c128, Args: []ir.Expr{&ir.Name{Raw: "src", Var: src}}},
											Then: &ir.Seq{Stmts: []ir.Stmt{
												&ir.Assign{Lhs: []ir.Dest{{Name: "s128", Var: s128}}, Rhs: &ir.Instr{
													Op: ir.OpRefCast, Type: c128, Args: []ir.Expr{&ir.Name{Raw: "src", Var: src}},
												}},
												&ir.ExprStmt{X: &ir.Instr{
													Op: ir.OpStructSet, Type: c64, Field: "real",
													Args: []ir.Expr{
														&ir.Name{Raw: "d64", Var: d64},
														&ir.Instr{Op: ir.OpF32DemoteF64, Args: []ir.Expr{&ir.Instr{
															Op: ir.OpStructGet, Type: c128, Field: "real",
															Args: []ir.Expr{&ir.Name{Raw: "s128", Var: s128}},
														}}},
													},
												}},
												&ir.ExprStmt{X: &ir.Instr{
													Op: ir.OpStructSet, Type: c64, Field: "imag",
													Args: []ir.Expr{
														&ir.Name{Raw: "d64", Var: d64},
														&ir.Instr{Op: ir.OpF32DemoteF64, Args: []ir.Expr{&ir.Instr{
															Op: ir.OpStructGet, Type: c128, Field: "imag",
															Args: []ir.Expr{&ir.Name{Raw: "s128", Var: s128}},
														}}},
													},
												}},
												&ir.Return{},
											}},
											Else: &ir.Seq{Stmts: []ir.Stmt{&ir.Return{}}},
										},
									}},
								},
							}},
							Else: &ir.Seq{Stmts: []ir.Stmt{&ir.Return{}}},
						},
					}},
				},
			}},
		},
		&ir.Return{},
	}}
	g.replaceBody(name, []*ir.Var{dst, src}, nil, body)
}

func (g *gen) fillReflectUnbox(name, box string, res ir.Type) {
	anyT := &ir.Ref{Null: true, Heap: ir.HeapAny}
	data := &ir.Var{Name: "data", Typ: anyT}
	zero := ir.Expr(&ir.Const{Op: ir.OpI32Const, I64: 0})
	kind := "i32"
	switch res {
	case ir.TypeI64:
		zero = &ir.Const{Op: ir.OpI64Const, I64: 0}
		kind = "i64"
	case ir.TypeF32:
		zero = &ir.Const{Op: ir.OpF32Const, F64: 0}
		kind = "f32"
	case ir.TypeF64:
		zero = &ir.Const{Op: ir.OpF64Const, F64: 0}
		kind = "f64"
	}
	g.ensureFatPtrScalarTypes()
	boxTy := &ir.Ref{Named: box}
	ptrTy := &ir.Ref{Named: "$go.ptr." + kind}
	classTy := &ir.Ref{Named: "$go.class." + kind}
	b := &ir.Var{Name: "b", Typ: boxTy}
	p := &ir.Var{Name: "p", Typ: ptrTy}
	cl := &ir.Var{Name: "cl", Typ: classTy}
	// New().Elem() stores $go.box.*; ValueOf(&local).Elem() stores $go.ptr.*.
	body := &ir.Seq{Stmts: []ir.Stmt{
		&ir.VarDef{Var: b},
		&ir.VarDef{Var: p},
		&ir.VarDef{Var: cl},
		&ir.If{
			Cond: &ir.Instr{Op: ir.OpRefIsNull, Args: []ir.Expr{&ir.Name{Raw: "data", Var: data}}},
			Then: &ir.Seq{Stmts: []ir.Stmt{&ir.Return{Results: []ir.Expr{zero}}}},
			Else: &ir.Seq{Stmts: []ir.Stmt{
				&ir.If{
					Cond: &ir.Instr{Op: ir.OpRefTest, Type: boxTy, Args: []ir.Expr{&ir.Name{Raw: "data", Var: data}}},
					Then: &ir.Seq{Stmts: []ir.Stmt{
						&ir.Assign{Lhs: []ir.Dest{{Name: "b", Var: b}}, Rhs: &ir.Instr{
							Op: ir.OpRefCast, Type: boxTy, Args: []ir.Expr{&ir.Name{Raw: "data", Var: data}},
						}},
						&ir.Return{Results: []ir.Expr{&ir.Instr{
							Op: ir.OpStructGet, Type: boxTy, Field: "v",
							Args: []ir.Expr{&ir.Name{Raw: "b", Var: b}},
						}}},
					}},
					Else: &ir.Seq{Stmts: []ir.Stmt{
						&ir.If{
							Cond: &ir.Instr{Op: ir.OpRefTest, Type: ptrTy, Args: []ir.Expr{&ir.Name{Raw: "data", Var: data}}},
							Then: &ir.Seq{Stmts: []ir.Stmt{
								&ir.Assign{Lhs: []ir.Dest{{Name: "p", Var: p}}, Rhs: &ir.Instr{
									Op: ir.OpRefCast, Type: ptrTy, Args: []ir.Expr{&ir.Name{Raw: "data", Var: data}},
								}},
								&ir.Assign{Lhs: []ir.Dest{{Name: "cl", Var: cl}}, Rhs: &ir.Instr{
									Op: ir.OpStructGet, Type: ptrTy, Field: "class",
									Args: []ir.Expr{&ir.Name{Raw: "p", Var: p}},
								}},
								&ir.Return{Results: []ir.Expr{&ir.Instr{
									Op: ir.OpCallRef, Type: &ir.Ref{Named: "$go.get." + kind},
									Args: []ir.Expr{
										&ir.Instr{Op: ir.OpStructGet, Type: ptrTy, Field: "base", Args: []ir.Expr{&ir.Name{Raw: "p", Var: p}}},
										&ir.Instr{Op: ir.OpStructGet, Type: ptrTy, Field: "index", Args: []ir.Expr{&ir.Name{Raw: "p", Var: p}}},
										&ir.Instr{Op: ir.OpStructGet, Type: classTy, Field: "get", Args: []ir.Expr{&ir.Name{Raw: "cl", Var: cl}}},
									},
								}}},
							}},
							Else: &ir.Seq{Stmts: []ir.Stmt{&ir.Return{Results: []ir.Expr{zero}}}},
						},
					}},
				},
			}},
		},
		&ir.Unreachable{},
	}}
	g.replaceBody(name, []*ir.Var{data}, []ir.Type{res}, body)
}
