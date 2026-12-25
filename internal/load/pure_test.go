package load_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/achille-roussel/wasmgc-go/internal/load"
)

func TestLoadPureEmptyMain(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "main.go"), []byte("package main\n\nfunc main() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module example.com/empty\n\ngo 1.27\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	prog, err := load.Load(load.Config{Dir: dir, Pattern: ".", Pure: true})
	if err != nil {
		t.Fatal(err)
	}
	if prog.Main == nil || prog.Main.Name != "main" {
		t.Fatalf("main: %+v", prog.Main)
	}
	if len(prog.Main.GoFiles) != 1 {
		t.Fatalf("GoFiles: %v", prog.Main.GoFiles)
	}
}

func TestLoadPureMatchesGoList(t *testing.T) {
	dir := t.TempDir()
	files := map[string]string{
		"go.mod":  "module example.com/tags\n\ngo 1.27\n",
		"main.go": "package main\nfunc main() { _ = Y }\n",
		"helper_wasm.go": `//go:build wasm

package main
var X = 1
`,
		"helper_wasmgc.go": "package main\nvar Y = 2\n",
	}
	for name, body := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	goListProg, err := load.Load(load.Config{Dir: dir, Pattern: "."})
	if err != nil {
		t.Fatal(err)
	}
	pureProg, err := load.Load(load.Config{Dir: dir, Pattern: ".", Pure: true})
	if err != nil {
		t.Fatal(err)
	}

	bases := func(p *load.Program) map[string]bool {
		m := map[string]bool{}
		for _, f := range p.Main.GoFiles {
			m[filepath.Base(f)] = true
		}
		return m
	}
	want := bases(goListProg)
	got := bases(pureProg)
	for b := range want {
		if !got[b] {
			t.Errorf("pure missing %s (go list had %v, pure %v)", b, want, got)
		}
	}
	for b := range got {
		if !want[b] {
			t.Errorf("pure extra %s (go list had %v, pure %v)", b, want, got)
		}
	}
	if got["helper_wasm.go"] {
		t.Fatal("pure kept helper_wasm.go")
	}
}

func TestLoadPureWithFakeRuntime(t *testing.T) {
	goroot, err := load.WriteFakeGOROOT(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module example.com/rt\n\ngo 1.27\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "main.go"), []byte("package main\nimport _ \"runtime\"\nfunc main() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	prog, err := load.Load(load.Config{Dir: dir, Pattern: ".", GOROOT: goroot, Pure: true})
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, p := range prog.Packages {
		if p.PkgPath == "runtime" {
			found = true
			if !p.Standard {
				t.Fatal("runtime should be Standard")
			}
		}
	}
	if !found {
		t.Fatal("runtime package missing")
	}
}
