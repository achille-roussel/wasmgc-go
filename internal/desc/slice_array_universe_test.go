package desc

import (
	"go/types"
	"testing"

	"github.com/achille-roussel/wasmgc-go/internal/ir"
)

func TestCloseUniverseSliceOfArray(t *testing.T) {
	mod := &ir.Module{}
	g := &gen{
		mod:    mod,
		types:  map[string]*typeRec{},
		itabs:  map[string]*itabRec{},
		ifaces: map[string]bool{},
	}
	arr := types.NewArray(types.Typ[types.Int], 2)
	key := TypeKey(arr)
	g.needTypeKey(key)
	g.types[key].goType = arr
	g.closeUniverse()

	want := TypeKey(types.NewSlice(arr)) // [][2]int
	tr := g.types[want]
	if tr == nil {
		t.Fatalf("missing %q after closeUniverse; have %v", want, keysOf(g.types))
	}
	if tr.goType == nil {
		t.Fatalf("%s: nil goType", want)
	}
}

func TestNeedClosedConstructorsFromArrayElem(t *testing.T) {
	mod := &ir.Module{}
	g := &gen{
		mod:    mod,
		types:  map[string]*typeRec{},
		itabs:  map[string]*itabRec{},
		ifaces: map[string]bool{},
	}
	elem := types.NewArray(types.Typ[types.Int], 2)
	outer := types.NewArray(elem, 3)
	ok := TypeKey(outer)
	g.needTypeKey(ok)
	g.types[ok].goType = outer
	g.types[ok].kind = KindArray

	// Simulate post-closeUniverse discovery of the nested elem.
	g.discoverExtraDeps(g.types[ok])

	want := TypeKey(types.NewSlice(elem))
	tr := g.types[want]
	if tr == nil || tr.goType == nil {
		t.Fatalf("missing %q after discoverExtraDeps; have %v", want, keysOf(g.types))
	}
	if g.types[TypeKey(types.NewPointer(elem))] == nil {
		t.Fatalf("missing *elem constructor")
	}
}
