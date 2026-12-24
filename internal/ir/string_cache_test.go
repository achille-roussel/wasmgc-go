package ir

import (
	"strings"
	"testing"
)

func TestCacheRepeatedStringLits(t *testing.T) {
	src := `
type $go.bytes array mut i8
type $go.string struct {
  data ref $go.bytes
  off i32
  len i32
}

func main.main() {
  var a ref $go.string
  var b ref $go.string
  a = string "hello"
  b = string "hello"
  return
}
`
	m, err := Parse("t.ir", src)
	if err != nil {
		t.Fatal(err)
	}
	CacheRepeatedStringLits(m)
	text := Format(m)
	if !strings.Contains(text, "$go.strlit.0") {
		t.Fatalf("expected strlit global:\n%s", text)
	}
	if !strings.Contains(text, "func $go.initStrLits") {
		t.Fatalf("expected initStrLits:\n%s", text)
	}
	if strings.Count(text, `string "hello"`) != 0 {
		t.Fatalf("expected string lits rewritten to global.get:\n%s", text)
	}
	if strings.Count(text, "global.get $go.strlit.0") < 2 {
		t.Fatalf("expected two global.get uses:\n%s", text)
	}
}

func TestOrderFuncsByCallFrequency(t *testing.T) {
	src := `
func cold() { return }
func hot() { return }
func main.main() {
  call hot()
  call hot()
  call hot()
  call cold()
  return
}
`
	m, err := Parse("t.ir", src)
	if err != nil {
		t.Fatal(err)
	}
	OrderFuncsByCallFrequency(m)
	if len(m.Funcs) < 2 {
		t.Fatal("expected funcs")
	}
	if m.Funcs[0].Name != "hot" {
		t.Fatalf("hottest func should be first, got order: %v", funcNames(m))
	}
}

func funcNames(m *Module) []string {
	out := make([]string, len(m.Funcs))
	for i, f := range m.Funcs {
		out[i] = f.Name
	}
	return out
}
