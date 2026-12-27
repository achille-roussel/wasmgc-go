package pipeline_test

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/achille-roussel/wasmgc-go/internal/ir"
	"github.com/achille-roussel/wasmgc-go/internal/pipeline"
	"github.com/achille-roussel/wasmgc-go/internal/stdlib"
)

func compileTestdata(t *testing.T, name string) *ir.Module {
	t.Helper()
	root, err := stdlib.CompilerModuleRoot()
	if err != nil {
		t.Fatal(err)
	}
	p, err := stdlib.DefaultPaths(root)
	if err != nil {
		t.Fatal(err)
	}
	mat, err := stdlib.Materialize(p)
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(root, "cmd/wasmgc-go/testdata", name)
	res, err := pipeline.Compile(pipeline.Options{
		Package: ".",
		Dir:     dir,
		GOROOT:  mat.GOROOT,
	})
	if err != nil {
		t.Fatal(err)
	}
	return res.IR
}

func TestMethodByNameConstPrunesDrop(t *testing.T) {
	m := compileTestdata(t, "reflect_methodbyname_const")
	if m.LookupFunc("main.T.Keep") == nil {
		t.Fatal("Keep must remain")
	}
	if m.LookupFunc("main.T.Drop") != nil {
		t.Fatal("Drop should be pruned when only MethodByName(\"Keep\") is reachable")
	}
	// Reflect helpers must not ref.func Drop wrappers.
	for _, f := range m.Funcs {
		if f == nil || f.Body == nil {
			continue
		}
		s := ir.Format(&ir.Module{Funcs: []*ir.Func{f}})
		if strings.Contains(s, "main.T.Drop") || strings.Contains(s, "main_T_Drop") {
			t.Fatalf("%s still references Drop", f.Name)
		}
	}
}

func TestMethodByNameDynKeepsDrop(t *testing.T) {
	m := compileTestdata(t, "reflect_methodbyname_dyn")
	if m.LookupFunc("main.T.Drop") == nil {
		t.Fatal("Drop must remain for dynamic MethodByName")
	}
	if m.LookupFunc("main.T.Keep") == nil {
		t.Fatal("Keep must remain")
	}
}

func TestMethodByNameEscapeKeepsDrop(t *testing.T) {
	m := compileTestdata(t, "reflect_methodbyname_escape")
	if m.LookupFunc("main.T.Drop") == nil {
		t.Fatal("Drop must remain when MethodByName escapes")
	}
}

func TestMethodNumKeepsDrop(t *testing.T) {
	m := compileTestdata(t, "reflect_method_num")
	if m.LookupFunc("main.T.Drop") == nil {
		t.Fatal("Drop must remain for Method(i)/NumMethod enumeration")
	}
}

func TestMethodByNamePlusNumMethodKeepsDrop(t *testing.T) {
	m := compileTestdata(t, "reflect_methodbyname_nummethod")
	if m.LookupFunc("main.T.Drop") == nil {
		t.Fatal("Drop must remain when MethodByName(\"Keep\") is combined with NumMethod")
	}
	if m.LookupFunc("main.T.Keep") == nil {
		t.Fatal("Keep must remain")
	}
}

func TestHelloDropsFieldNamesAndReflectlite(t *testing.T) {
	m := compileTestdata(t, "m8_fmt_hello")
	if m.LookupFunc("reflect.(*rtype).Field") != nil {
		t.Fatal("Type.Field should be DCE'd for Println(string)")
	}
	if m.LookupFunc("runtime.ReflectStructFieldName") != nil {
		t.Fatal("ReflectStructFieldName should be DCE'd when Field is unused")
	}
	for _, f := range m.Funcs {
		if f == nil {
			continue
		}
		if strings.HasPrefix(f.Name, "$go.fieldName.") && f.Name != "$go.fieldName.empty" &&
			f.Name != "$go.fieldName.shared" && f.Name != "$go.fieldName.at" {
			t.Fatalf("per-type fieldName %s should be stubbed/pruned", f.Name)
		}
		if strings.HasPrefix(f.Name, "internal/reflectlite.") &&
			f.Name != "internal/reflectlite.init.0" {
			// init may remain empty; no TypeOf/Field from package init.
			if strings.Contains(f.Name, "TypeOf") || strings.Contains(f.Name, "Field") {
				t.Fatalf("unexpected live reflectlite func %s", f.Name)
			}
		}
	}
	for _, d := range m.Data {
		if d != nil && strings.HasPrefix(d.Name, "$go.fieldNameData.") {
			t.Fatalf("field name blob %s should be pruned when Field is unused", d.Name)
		}
	}
	if d := m.LookupData("$go.fieldName.tab"); d != nil && len(d.Bytes) > 4 {
		// nEntries should be 0 after prune (header only or empty).
		n := uint32(d.Bytes[0]) | uint32(d.Bytes[1])<<8 | uint32(d.Bytes[2])<<16 | uint32(d.Bytes[3])<<24
		if n != 0 {
			t.Fatalf("fieldName.tab should be emptied when Field is unused; nEntries=%d", n)
		}
	}
}
