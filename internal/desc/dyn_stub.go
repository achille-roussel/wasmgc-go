package desc

import (
	"github.com/achille-roussel/wasmgc-go/internal/ir"
)

// dynMintFuncs are the reflect entry points that can produce a type or value
// whose rtype.dyn / dynVal container is non-nil. fmt.Println never calls them,
// so unused-dyn stubbing keeps hello-size programs off the generic containers.
var dynMintFuncs = []string{
	"reflect.StructOf", "reflect.ArrayOf", "reflect.SliceOf",
	"reflect.PointerTo", "reflect.PtrTo", "reflect.MapOf",
	"reflect.ChanOf", "reflect.FuncOf",
	"reflect.MakeChan", "reflect.Select",
	"reflect.internDyn", "reflect.matchCompiled",
}

// dynHelperFuncs implement the generic []any containers and dynBox unwrap.
// When no minting constructor is call-reachable, their bodies are replaced
// with zero-returning stubs so DCE can drop dynVal / dynPtr / dynBox.
var dynHelperFuncs = []string{
	"reflect.isDyn", "reflect.dynInfo",
	"reflect.dynTypeOf", "reflect.dynValueOf", "reflect.dynInterface",
	"reflect.dynIsNil", "reflect.dynNumField", "reflect.dynField",
	"reflect.dynLen", "reflect.dynCap", "reflect.dynIndex",
	"reflect.dynDataWord", "reflect.dynBytes", "reflect.dynAddr",
	"reflect.dynSetSlot", "reflect.dynSet", "reflect.dynSetLen",
	"reflect.dynSlice", "reflect.dynMakeSlice",
	"reflect.dynElem", "reflect.dynZero", "reflect.dynNew",
	"reflect.valueFromAny", "reflect.dynValOf", "reflect.dynPtrOf",
	"reflect.dynZeroSlots", "reflect.newDynVal", "reflect.zeroAny",
	"reflect.dynTypeEqual", "reflect.dynContainerOf", "reflect.copyDynAggregate",
	"reflect.cloneDynAny", "reflect.cloneDynValue", "reflect.cloneDynVal",
	"reflect.Value.dynParent", "reflect.Value.dynLoadSlot", "reflect.Value.dynStoreSlot",
	"reflect.internDyn", "reflect.matchCompiled",
	"reflect.chanLenImpl", "reflect.chanCapImpl",
	"reflect.(*rtype).elemDyn", "reflect.(*rtype).keyDyn", "reflect.(*rtype).lenTypeDyn",
	"reflect.(*rtype).numFieldDyn", "reflect.(*rtype).fieldDyn",
	"reflect.(*rtype).assignableToDyn", "reflect.(*rtype).convertibleToDyn",
	"reflect.typeOfDyn", "reflect.valueOfDyn", "reflect.zeroDyn",
	"reflect.newDynType", "reflect.makeSliceDyn",
	"reflect.Value.isNilDyn", "reflect.Value.interfaceDyn", "reflect.Value.elemDyn",
	"reflect.Value.numFieldValueDyn", "reflect.Value.fieldValueDyn",
	"reflect.Value.lenDyn", "reflect.Value.capDyn", "reflect.Value.indexDyn",
	"reflect.Value.dataWordDyn", "reflect.Value.bytesDyn", "reflect.Value.addrDyn",
	"reflect.Value.setSlotDyn", "reflect.Value.setDyn", "reflect.Value.setLenDyn",
	"reflect.Value.slice3Dyn",
	"reflect.PointerTo", "reflect.PtrTo", "reflect.SliceOf", "reflect.ArrayOf",
	"reflect.MapOf", "reflect.ChanOf", "reflect.FuncOf", "reflect.StructOf",
	"reflect.MakeChan", "reflect.Select",
	"reflect.Value.Send", "reflect.Value.Recv", "reflect.Value.TrySend",
	"reflect.Value.TryRecv", "reflect.Value.Close",
}

func (g *gen) needsDynReflect() bool {
	if g.dynReflectSet {
		return g.dynReflect
	}
	g.dynReflectSet = true
	live := g.reachableFuncs()
	for _, name := range dynMintFuncs {
		if live[name] {
			g.dynReflect = true
			return true
		}
	}
	return false
}

// stubUnusedDynReflect replaces generic-container helpers with zero stubs when
// the program never mints a dynamic type. Live Value.Field / TypeOf still call
// the helpers, but the stub bodies do not mention dynVal, so DCE drops them.
// A later Populate may discover a constructor after RuntimeOps; restore the
// saved bodies before rewriting public methods onto those helpers.
func (g *gen) stubUnusedDynReflect() {
	if g.needsDynReflect() {
		return
	}
	g.saveDynHelpers()
	for _, name := range dynHelperFuncs {
		g.stubFuncZero(name)
	}
}

func (g *gen) saveDynHelpers() {
	if g.mod.DynHelperBodies != nil {
		return
	}
	saved := map[string]*ir.Func{}
	for _, name := range dynHelperFuncs {
		f := g.mod.LookupFunc(name)
		if f == nil {
			continue
		}
		cp := *f
		saved[name] = &cp
	}
	g.mod.DynHelperBodies = saved
}

func (g *gen) restoreDynHelpers() {
	if g.mod.DynHelperBodies == nil {
		return
	}
	for name, src := range g.mod.DynHelperBodies {
		f := g.mod.LookupFunc(name)
		if f == nil || src == nil {
			continue
		}
		f.Params = src.Params
		f.Results = src.Results
		f.Locals = src.Locals
		f.Body = src.Body
	}
}

func (g *gen) stubFuncZero(name string) {
	f := g.mod.LookupFunc(name)
	if f == nil {
		return
	}
	var results []ir.Expr
	for _, t := range f.Results {
		results = append(results, zeroIR(t))
	}
	g.forceReplaceBody(name, f.Params, f.Results, &ir.Seq{Stmts: []ir.Stmt{
		&ir.Return{Results: results},
	}})
}

func zeroIR(t ir.Type) ir.Expr {
	if t == nil {
		return &ir.Instr{Op: ir.OpRefNull, Type: &ir.Ref{Null: true, Heap: ir.HeapAny}}
	}
	switch t := t.(type) {
	case *ir.NumType:
		switch t.Kind {
		case ir.I64:
			return &ir.Const{Op: ir.OpI64Const, I64: 0}
		case ir.F32:
			return &ir.Const{Op: ir.OpF32Const}
		case ir.F64:
			return &ir.Const{Op: ir.OpF64Const}
		default:
			return &ir.Const{Op: ir.OpI32Const, I64: 0}
		}
	case *ir.Ref:
		nt := *t
		nt.Null = true
		return &ir.Instr{Op: ir.OpRefNull, Type: &nt}
	default:
		return &ir.Instr{Op: ir.OpRefNull, Type: &ir.Ref{Null: true, Heap: ir.HeapAny}}
	}
}
