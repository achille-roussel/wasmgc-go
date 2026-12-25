package jsglue_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/achille-roussel/wasmgc-go/internal/jsglue"
)

func TestMinifyBrowser(t *testing.T) {
	out, err := jsglue.BrowserMinified()
	if err != nil {
		t.Fatal(err)
	}
	if len(out) == 0 {
		t.Fatal("empty minify output")
	}
	if len(out) >= len(jsglue.BrowserSource) {
		t.Fatalf("minified (%d) not smaller than source (%d)", len(out), len(jsglue.BrowserSource))
	}
	for _, name := range []string{
		"runWasm", "buildImports", "createScheduler", "runInstance",
		"zoneYearText", "SUSPENDING_IMPORTS", "setHostInstaller",
		"hostEnvObject", "errnoResult", "noFS", "isNode",
	} {
		if !strings.Contains(out, name) {
			t.Fatalf("minified glue missing export %q", name)
		}
	}
	if strings.Contains(out, "function requireJSPI") {
		t.Fatal("expected requireJSPI to be mangled")
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "wasmgc-browser.min.js")
	if err := os.WriteFile(path, []byte(out), 0o644); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("node", "--check", path)
	if b, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("node --check: %v\n%s", err, b)
	}
	// Determinism: three runs, identical bytes.
	for i := 0; i < 2; i++ {
		again, err := jsglue.BrowserMinified()
		if err != nil {
			t.Fatal(err)
		}
		if again != out {
			t.Fatal("BrowserMinified is not deterministic")
		}
	}
	t.Logf("browser source=%d minified=%d", len(jsglue.BrowserSource), len(out))
}

func TestMinifyPreservesRegexAndStrings(t *testing.T) {
	src := `
// comment
function hello(x) {
  const re = /GMT(?:([+-])(\d{1,2})(?::(\d{2}))?)?/i;
  return "a" + 'b' + ` + "`c${x}d`" + ` + re.test(x);
}
export { hello };
`
	out, err := jsglue.MinifyJS(src, map[string]bool{"hello": true})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, `/GMT(?:([+-])(\d{1,2})(?::(\d{2}))?)?/i`) {
		t.Fatalf("regex mangled: %s", out)
	}
	if strings.Contains(out, "comment") {
		t.Fatalf("comment not stripped: %s", out)
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "t.js")
	if err := os.WriteFile(path, []byte(out), 0o644); err != nil {
		t.Fatal(err)
	}
	if b, err := exec.Command("node", "--check", path).CombinedOutput(); err != nil {
		t.Fatalf("node --check: %v\n%s\n%s", err, b, out)
	}
}
