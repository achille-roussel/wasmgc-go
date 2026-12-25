package pipeline_test

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/achille-roussel/wasmgc-go/internal/ir"
	"github.com/achille-roussel/wasmgc-go/internal/pipeline"
)

func jsonRoundtripDir(t *testing.T) string {
	t.Helper()
	_, file, _, _ := runtime.Caller(0)
	root := filepath.Join(filepath.Dir(file), "..", "..")
	return filepath.Join(root, "cmd", "wasmgc-go", "testdata", "json_roundtrip")
}

// TestJsonRoundtripPrunesTimeAndEncodingHooks checks Round 9 closed-world
// Instantiated folds: json_roundtrip (no time, no []byte) must drop time /
// base64 / base32 / hex package functions and fold makeTimeArshaler.
func TestJsonRoundtripPrunesTimeAndEncodingHooks(t *testing.T) {
	r, err := pipeline.Compile(pipeline.Options{Dir: jsonRoundtripDir(t), Package: ".", Names: true})
	if err != nil {
		t.Fatal(err)
	}
	var bad []string
	for _, f := range r.IR.Funcs {
		if f == nil {
			continue
		}
		n := f.Name
		// Error methods may remain for iface assert itabs; the heavy
		// encode/time implementation must be gone.
		if strings.HasSuffix(n, ".Error") || strings.Contains(n, ").Error") {
			continue
		}
		if strings.Contains(n, "quoteGo") {
			continue
		}
		switch {
		case strings.HasPrefix(n, "time.") || strings.HasPrefix(n, "(*time."):
			bad = append(bad, n)
		case strings.HasPrefix(n, "encoding.base64.") || strings.HasPrefix(n, "encoding.base32.") ||
			strings.HasPrefix(n, "encoding.hex."):
			bad = append(bad, n)
		case strings.Contains(n, "TypeFor$time."):
			bad = append(bad, n)
		}
	}
	if len(bad) > 0 {
		t.Fatalf("json_roundtrip still has pruned package funcs: %v", bad)
	}
	// Confirm the large encode/time entry points are gone.
	for _, name := range []string{
		"encoding.base64.NewEncoding", "encoding.base64.(*Encoding).AppendEncode",
		"encoding.base32.NewEncoding", "encoding.hex.Encode",
		"time.Date", "time.Now", "time.(*Time).MarshalJSON",
	} {
		if r.IR.LookupFunc(name) != nil {
			t.Fatalf("expected %s to be pruned", name)
		}
	}
	if f := r.IR.LookupFunc("encoding.json.v2.makeTimeArshaler"); f != nil {
		if n := countRegionStmts(f.Body); n > 2 {
			t.Fatalf("makeTimeArshaler not folded to identity (stmts=%d)", n)
		}
	}
	nSet, nGet := 0, 0
	for _, f := range r.IR.Funcs {
		if f == nil || f.Body == nil {
			continue
		}
		walkInstr(f.Body, func(in *ir.Instr) {
			if !strings.Contains(in.Global, "appendEncode") {
				return
			}
			switch in.Op {
			case ir.OpGlobalSet:
				nSet++
			case ir.OpGlobalGet:
				nGet++
			}
		})
	}
	if nSet != 0 || nGet != 0 {
		t.Fatalf("appendEncode hooks still live: sets=%d gets=%d", nSet, nGet)
	}
	t.Logf("json_roundtrip.wasm size=%d", len(r.Wasm))
}

// TestGOROOTFilesKeepRuntimeDataAfterInstantiatedDCE compiles GOROOT tests
// that keep map/synthaddr runtime live. Instantiated DCE must not drop
// string-literal data that late EnsureSynthAddr reintroduces.
func TestGOROOTFilesKeepRuntimeDataAfterInstantiatedDCE(t *testing.T) {
	srcRoot := os.Getenv("WASMGC_GOROOT")
	if srcRoot == "" {
		srcRoot = "/home/ubuntu/.local/go-src"
	}
	if _, err := os.Stat(filepath.Join(srcRoot, "test")); err != nil {
		t.Skip("Go test sources not available")
	}
	goroot, err := pipeline.Default.Stdlib.GOROOT(t.Context())
	if err != nil {
		t.Skip("materialize GOROOT: " + err.Error())
	}
	for _, rel := range []string{"test/typeparam/settable.go", "test/fixedbugs/bug260.go"} {
		src := filepath.Join(srcRoot, rel)
		if _, err := os.Stat(src); err != nil {
			t.Skip(rel + " missing")
		}
		_, err := pipeline.Compile(pipeline.Options{
			Files:  []string{src},
			Dir:    filepath.Dir(src),
			GOROOT: goroot,
		})
		if err != nil {
			t.Fatalf("%s: %v", rel, err)
		}
	}
}

func walkInstr(r ir.Region, fn func(*ir.Instr)) {
	if r == nil {
		return
	}
	var walkE func(ir.Expr)
	walkE = func(e ir.Expr) {
		in, ok := e.(*ir.Instr)
		if !ok {
			return
		}
		fn(in)
		for _, a := range in.Args {
			walkE(a)
		}
	}
	var walkR func(ir.Region)
	walkR = func(reg ir.Region) {
		if reg == nil {
			return
		}
		switch reg := reg.(type) {
		case *ir.Seq:
			for _, s := range reg.Stmts {
				switch s := s.(type) {
				case *ir.Assign:
					walkE(s.Rhs)
				case *ir.ExprStmt:
					walkE(s.X)
				case *ir.Return:
					for _, e := range s.Results {
						walkE(e)
					}
				case *ir.Br:
					walkE(s.Cond)
					for _, e := range s.Args {
						walkE(e)
					}
				case ir.Region:
					walkR(s)
				}
			}
		case *ir.Block:
			walkR(reg.Body)
		case *ir.Loop:
			walkR(reg.Body)
		case *ir.If:
			walkE(reg.Cond)
			walkR(reg.Then)
			walkR(reg.Else)
		case *ir.Switch:
			walkE(reg.Tag)
			for _, c := range reg.Cases {
				walkR(c.Body)
			}
			walkR(reg.Default)
		case *ir.Try:
			walkR(reg.Body)
			walkR(reg.Handler)
		}
	}
	walkR(r)
}

func countRegionStmts(r ir.Region) int {
	if r == nil {
		return 0
	}
	switch r := r.(type) {
	case *ir.Seq:
		n := 0
		for _, s := range r.Stmts {
			if reg, ok := s.(ir.Region); ok {
				n += countRegionStmts(reg)
			} else {
				n++
			}
		}
		return n
	case *ir.Block:
		return countRegionStmts(r.Body)
	case *ir.If:
		return 1 + countRegionStmts(r.Then) + countRegionStmts(r.Else)
	case *ir.Loop:
		return countRegionStmts(r.Body)
	case *ir.Switch:
		n := 1
		for _, c := range r.Cases {
			n += countRegionStmts(c.Body)
		}
		return n + countRegionStmts(r.Default)
	default:
		return 1
	}
}
