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

func main.run() {
  call main.main()
  return
}
`
	m, err := Parse("t.ir", src)
	if err != nil {
		t.Fatal(err)
	}
	// Mark export so findStrLitEntryPoint accepts it.
	for _, f := range m.Funcs {
		if f.Name == "main.run" {
			f.Export = "run"
		}
	}
	CacheRepeatedStringLits(m)
	text := Format(m)
	if !strings.Contains(text, "$go.strlit.0") {
		t.Fatalf("expected strlit global:\n%s", text)
	}
	if !strings.Contains(text, "func $go.initStrLits") {
		t.Fatalf("expected initStrLits:\n%s", text)
	}
	if !strings.Contains(text, "call $go.initStrLits") {
		t.Fatalf("expected init hook on main.run:\n%s", text)
	}
	if strings.Count(text, `string "hello"`) != 0 {
		t.Fatalf("expected string lits rewritten to global.get:\n%s", text)
	}
	if strings.Count(text, "global.get $go.strlit.0") < 2 {
		t.Fatalf("expected two global.get uses:\n%s", text)
	}
	if !strings.Contains(text, "$go.strlit.pool") {
		t.Fatalf("expected concatenated strlit pool data:\n%s", text)
	}
	if !strings.Contains(text, "func $go.stringFromPool") {
		t.Fatalf("expected stringFromPool helper:\n%s", text)
	}
	if strings.Contains(text, `data $lit`) && strings.Contains(text, `"hello"`) {
		t.Fatalf("expected hello in pool not per-lit segment:\n%s", text)
	}
}

func TestCacheRepeatedStringLitsSkipsWithoutEntryPoint(t *testing.T) {
	src := `
type $go.bytes array mut i8
type $go.string struct {
  data ref $go.bytes
  off i32
  len i32
}

func helper() {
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
	if strings.Contains(text, "$go.strlit.") {
		t.Fatalf("expected no caching without entry point:\n%s", text)
	}
	if strings.Count(text, `string "hello"`) < 2 {
		t.Fatalf("expected inline string lits preserved:\n%s", text)
	}
}

func TestCacheRepeatedStringLitsLeavesGlobalInit(t *testing.T) {
	src := `
type $go.bytes array mut i8
type $go.string struct {
  data ref $go.bytes
  off i32
  len i32
}

	global mut $g refnull $go.string = string "hello"

func main.main() {
  var a ref $go.string
  a = string "hello"
  return
}

func main.run() {
  call main.main()
  return
}
`
	m, err := Parse("t.ir", src)
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range m.Funcs {
		if f.Name == "main.run" {
			f.Export = "run"
		}
	}
	CacheRepeatedStringLits(m)
	for _, g := range m.Globals {
		if g == nil || g.Name != "$g" {
			continue
		}
		text := Format(&Module{Globals: []*Global{g}})
		if strings.Contains(text, "ref.as_non_null") || strings.Contains(text, "global.get $go.strlit") {
			t.Fatalf("Global.Init must stay a plain string lit:\n%s", text)
		}
	}
}

func TestCacheRepeatedStringLitsPoolUTF8AndNUL(t *testing.T) {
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
  var c ref $go.string
  a = string ""
  b = string "a\x00b"
  c = string "a\x00b"
  return
}

func main.run() {
  call main.main()
  return
}
`
	m, err := Parse("t.ir", src)
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range m.Funcs {
		if f.Name == "main.run" {
			f.Export = "run"
		}
	}
	CacheRepeatedStringLits(m)
	d := m.LookupData("$go.strlit.pool")
	if d == nil {
		t.Fatal("missing strlit pool")
	}
	if string(d.Bytes) != "a\x00b" {
		t.Fatalf("pool bytes %q", d.Bytes)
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
