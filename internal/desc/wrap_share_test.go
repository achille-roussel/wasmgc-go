package desc

import (
	"go/types"
	"strings"
	"testing"

	"github.com/achille-roussel/wasmgc-go/internal/ir"
)

func TestWrapThunkNameOmitsIface(t *testing.T) {
	got := wrapThunkName("main.T", "main.T.M")
	if got != "$go.wrap.main_T.main_T_M" {
		t.Fatalf("wrapThunkName = %q", got)
	}
	if strings.Contains(got, "I1") || strings.Contains(got, "I2") {
		t.Fatalf("wrap name must not include iface: %q", got)
	}
}

func TestEnsureWrapperSharesAcrossIfaces(t *testing.T) {
	mod := &ir.Module{}
	g := &gen{
		mod:      mod,
		types:    map[string]*typeRec{},
		itabs:    map[string]*itabRec{},
		ifaces:   map[string]bool{},
		wrappers: map[string]bool{},
	}
	g.ensurePreludeShapes()

	pkg := types.NewPackage("main", "main")
	tname := types.NewTypeName(0, pkg, "T", nil)
	named := types.NewNamed(tname, types.NewStruct(nil, nil), nil)
	recv := types.NewVar(0, pkg, "t", named)
	sig := types.NewSignatureType(recv, nil, nil, nil, types.NewTuple(types.NewVar(0, pkg, "", types.Typ[types.Int])), false)
	fn := types.NewFunc(0, pkg, "M", sig)
	named.AddMethod(fn)

	i1 := types.NewInterfaceType([]*types.Func{
		types.NewFunc(0, pkg, "M", types.NewSignatureType(nil, nil, nil, nil, types.NewTuple(types.NewVar(0, pkg, "", types.Typ[types.Int])), false)),
	}, nil)
	i1.Complete()
	i2 := types.NewInterfaceType([]*types.Func{
		types.NewFunc(0, pkg, "M", types.NewSignatureType(nil, nil, nil, nil, types.NewTuple(types.NewVar(0, pkg, "", types.Typ[types.Int])), false)),
		types.NewFunc(0, pkg, "N", types.NewSignatureType(nil, nil, nil, nil, types.NewTuple(types.NewVar(0, pkg, "", types.Typ[types.Int])), false)),
	}, nil)
	i2.Complete()

	// Concrete method N so I2 is implementable when we only ask for M.
	nsig := types.NewSignatureType(recv, nil, nil, nil, types.NewTuple(types.NewVar(0, pkg, "", types.Typ[types.Int])), false)
	named.AddMethod(types.NewFunc(0, pkg, "N", nsig))

	it1 := &itabRec{ifaceKey: "main.I1", concKey: "main.T", iface: i1, concrete: named}
	it2 := &itabRec{ifaceKey: "main.I2", concKey: "main.T", iface: i2, concrete: named}
	w1, err := g.ensureWrapper(it1, i1.Method(0), 0)
	if err != nil {
		t.Fatal(err)
	}
	w2, err := g.ensureWrapper(it2, i2.Method(0), 0)
	if err != nil {
		t.Fatal(err)
	}
	if w1 != w2 {
		t.Fatalf("expected shared wrap, got %q vs %q", w1, w2)
	}
	n := 0
	for _, f := range mod.Funcs {
		if f != nil && f.Name == w1 {
			n++
		}
	}
	if n != 1 {
		t.Fatalf("expected one wrap body, found %d", n)
	}
}
