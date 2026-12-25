package pipeline_test

import (
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/achille-roussel/wasmgc-go/internal/pipeline"
)

// TestReflectReachableFoldsJsonArshalers checks Round 11 Kind folds on
// json_roundtrip: no map/array/interface/time arshaler bodies remain.
func TestReflectReachableFoldsJsonArshalers(t *testing.T) {
	_, file, _, _ := runtime.Caller(0)
	root := filepath.Join(filepath.Dir(file), "..", "..")
	r, err := pipeline.Compile(pipeline.Options{
		Dir: filepath.Join(root, "cmd/wasmgc-go/testdata/json_roundtrip"), Package: ".", Names: false,
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, fn := range r.IR.Funcs {
		if fn == nil || fn.Body == nil {
			continue
		}
		for _, frag := range []string{"makeMapArshaler", "makeArrayArshaler", "makeInterfaceArshaler", "makeTimeArshaler"} {
			if strings.Contains(fn.Name, frag) && !strings.Contains(fn.Name, "makeDefault") {
				n := countRegionStmts(fn.Body)
				if n > 3 {
					t.Errorf("%s still has %d stmts (expected identity stub)", fn.Name, n)
				}
			}
		}
	}
}

// TestReflectReachableKeepsTimeWhenMarshaled ensures time arshaler stays when
// time.Time is json-marshaled (r9_time_instantiated).
func TestReflectReachableKeepsTimeWhenMarshaled(t *testing.T) {
	_, file, _, _ := runtime.Caller(0)
	root := filepath.Join(filepath.Dir(file), "..", "..")
	r, err := pipeline.Compile(pipeline.Options{
		Dir: filepath.Join(root, "cmd/wasmgc-go/testdata/r9_time_instantiated"), Package: ".", Names: false,
	})
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, fn := range r.IR.Funcs {
		if fn == nil {
			continue
		}
		if strings.Contains(fn.Name, "makeTimeArshaler") && !strings.Contains(fn.Name, "makeDefault") {
			if countRegionStmts(fn.Body) > 3 {
				found = true
			}
		}
	}
	if !found {
		t.Fatal("expected live makeTimeArshaler when time.Time is json-marshaled")
	}
}
