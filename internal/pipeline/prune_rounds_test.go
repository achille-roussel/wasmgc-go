package pipeline_test

import (
	"path/filepath"
	"testing"

	"github.com/achille-roussel/wasmgc-go/internal/ir"
	"github.com/achille-roussel/wasmgc-go/internal/pipeline"
	"github.com/achille-roussel/wasmgc-go/internal/stdlib"
)

func TestPruneNonInstantiatedRoundsBounded(t *testing.T) {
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
	for _, prog := range []string{"m8_fmt_hello", "go_types_check", "json_roundtrip"} {
		t.Run(prog, func(t *testing.T) {
			dir := filepath.Join(root, "cmd/wasmgc-go/testdata", prog)
			_, err := pipeline.Compile(pipeline.Options{
				Package: ".",
				Dir:     dir,
				GOROOT:  mat.GOROOT,
				Names:   false,
			})
			if err != nil {
				t.Fatal(err)
			}
			rounds := ir.LastPruneNonInstantiatedRounds()
			if rounds < 1 || rounds > 4 {
				t.Fatalf("PruneNonInstantiatedTypes rounds=%d, want 1..4", rounds)
			}
			t.Logf("rounds=%d", rounds)
		})
	}
}
