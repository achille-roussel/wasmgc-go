package lower_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/achille-roussel/wasmgc-go/internal/pipeline"
	"github.com/achille-roussel/wasmgc-go/internal/stdlib"
)

func frameposDump(t *testing.T) string {
	t.Helper()
	if !pipeline.Default.Real() {
		t.Fatal("expected real pipeline")
	}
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
	dir := filepath.Join(root, "cmd/wasmgc-go/testdata/framepos_lines")
	if _, err := os.Stat(dir); err != nil {
		t.Fatal(err)
	}
	text, _, err := pipeline.DumpIR(pipeline.Options{Dir: dir, GOROOT: mat.GOROOT})
	if err != nil {
		t.Fatal(err)
	}
	return text
}

func countCall(text, name string) int {
	return strings.Count(text, "call "+name+"(")
}

func TestFramePosElisionIR(t *testing.T) {
	text := frameposDump(t)

	if !strings.Contains(text, "func runtime.setFrameLine(") {
		t.Fatal("expected runtime.setFrameLine to be linked")
	}

	pure := extractFunc(text, "main.pureLeaf")
	if pure == "" {
		t.Fatal("main.pureLeaf missing from IR")
	}
	if strings.Contains(pure, "runtime.pushFrame") || strings.Contains(pure, "runtime.popFrame") {
		t.Fatalf("pure leaf must skip push/pop:\n%s", pure)
	}
	if strings.Contains(pure, "setFramePos") || strings.Contains(pure, "setFrameLine") {
		t.Fatalf("pure leaf must skip setFrame*:\n%s", pure)
	}

	multi := extractFunc(text, "main.multiStmtCaller")
	if multi == "" {
		t.Fatal("main.multiStmtCaller missing from IR")
	}
	nPos := countCall(multi, "runtime.setFramePos")
	nLine := countCall(multi, "runtime.setFrameLine")
	// Three pure assigns + one Caller call: only the call (and maybe println)
	// need frame updates — far fewer than one-per-statement.
	if nPos+nLine > 4 {
		t.Fatalf("multiStmtCaller too many frame updates (%d+%d):\n%s", nPos, nLine, multi)
	}
	if nPos+nLine < 1 {
		t.Fatalf("multiStmtCaller missing frame update for Caller:\n%s", multi)
	}

	loop := extractFunc(text, "main.loopHeaderLine")
	if loop == "" {
		t.Fatal("main.loopHeaderLine missing from IR")
	}
	loopIdx := strings.Index(loop, "loop $")
	if loopIdx < 0 {
		t.Fatalf("expected loop:\n%s", loop)
	}
	nLoop := countCall(loop[loopIdx:], "runtime.setFramePos") + countCall(loop[loopIdx:], "runtime.setFrameLine")
	if nLoop < 2 {
		t.Fatalf("loop needs header rebind + body Caller site (got %d):\n%s", nLoop, loop)
	}

	iface := extractFunc(text, "main.ifaceEq")
	if iface == "" {
		t.Fatal("main.ifaceEq missing from IR")
	}
	if !strings.Contains(iface, "runtime.pushFrame") {
		t.Fatalf("interface == can panic; ifaceEq must keep a frame:\n%s", iface)
	}

	sw := extractFunc(text, "main.ifaceSwitchLeaf")
	if sw == "" {
		t.Fatal("main.ifaceSwitchLeaf missing from IR")
	}
	if !strings.Contains(sw, "runtime.pushFrame") {
		t.Fatalf("tagged switch on interface can panic; ifaceSwitchLeaf must keep a frame:\n%s", sw)
	}
}

func extractFunc(text, name string) string {
	marker := "func " + name + "("
	start := strings.Index(text, marker)
	if start < 0 {
		return ""
	}
	rest := text[start:]
	// Next top-level func or end.
	depth := 0
	for i := 0; i < len(rest); i++ {
		switch rest[i] {
		case '{':
			depth++
		case '}':
			depth--
			if depth == 0 {
				return rest[:i+1]
			}
		}
	}
	return rest
}
