package load

import (
	"os"
	"path/filepath"
	"testing"
)

func TestEvalTagsWasmgc(t *testing.T) {
	c := DefaultFilter()
	cases := []struct {
		line string
		want bool
	}{
		{"//go:build !wasm", true},
		{"//go:build wasm", false},
		{"//go:build js && wasm", false},
		{"//go:build js && wasmgc", true},
		{"//go:build ignore", false},
		{"//go:build !amd64 && !wasm", true},
		{"//go:build 386 || amd64 || wasm", false},
		{"//go:build goexperiment.jsonv2", true},
		{"//go:build goexperiment.dwarf5", true},
		{"//go:build goexperiment.regabiargs", false},
		{"//go:build goexperiment.regabiwrappers", false},
		{"//go:build gc", true},
		{"//go:build unix", false},
		{"//go:build go1.22", true},
		{"//go:build go1.28", false},
	}
	for _, tc := range cases {
		got, err := c.EvalTags(tc.line)
		if err != nil {
			t.Fatalf("%s: %v", tc.line, err)
		}
		if got != tc.want {
			t.Errorf("%s: got %v want %v", tc.line, got, tc.want)
		}
	}
}

func TestMatchGoFileSuffixes(t *testing.T) {
	dir := t.TempDir()
	files := map[string]string{
		"plain.go":          "package p\n",
		"foo_js.go":         "package p\n",
		"foo_wasm.go":       "package p\n",
		"foo_wasmgc.go":     "package p\n",
		"foo_amd64.go":      "package p\n",
		"tagged_wasm.go":    "//go:build wasm\n\npackage p\n",
		"tagged_notwasm.go": "//go:build !wasm\n\npackage p\n",
		"ignored.go":        "//go:build ignore\n\npackage p\n",
		"plain_test.go":     "package p\n",
		"regabi.go":         "//go:build goexperiment.regabiargs\n\npackage p\n",
		"dwarf5.go":         "//go:build goexperiment.dwarf5\n\npackage p\n",
		"compiler_gc.go":    "//go:build gc\n\npackage p\n",
	}
	for name, body := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	c := DefaultFilter()
	want := map[string]bool{
		"plain.go":          true,
		"foo_js.go":         true,
		"foo_wasm.go":       false,
		"foo_wasmgc.go":     true,
		"foo_amd64.go":      false,
		"tagged_wasm.go":    false,
		"tagged_notwasm.go": true,
		"ignored.go":        false,
		"regabi.go":         false,
		"dwarf5.go":         true,
		"compiler_gc.go":    true,
	}
	for _, tag := range c.Context().ToolTags {
		if tag == "goexperiment.regabiargs" || tag == "goexperiment.regabiwrappers" {
			t.Errorf("Context ToolTags leaked host register ABI tag %s", tag)
		}
	}
	for name, keep := range want {
		ok, err := c.MatchGoFile(dir, name)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if ok != keep {
			t.Errorf("%s: got %v want %v", name, ok, keep)
		}
	}
	for name, keep := range want {
		ok, err := matchGoFileFS(c, ".", name, os.DirFS(dir))
		if err != nil {
			t.Fatalf("fs %s: %v", name, err)
		}
		if ok != keep {
			t.Errorf("fs %s: got %v want %v", name, ok, keep)
		}
	}
	list, err := c.ListGoFiles(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range list {
		base := filepath.Base(f)
		if base == "plain_test.go" {
			t.Errorf("ListGoFiles included test file")
		}
		if !want[base] {
			t.Errorf("ListGoFiles kept %s", base)
		}
	}
}

func TestMatchGoFileAgreesOnExperimentFiles(t *testing.T) {
	goroot := os.Getenv("WASMGC_GOROOT")
	if goroot == "" {
		goroot = filepath.Join(os.Getenv("HOME"), ".cache", "wasmgc-go", "goroot-go1.27.4")
	}
	dir := filepath.Join(goroot, "src", "internal", "goexperiment")
	if _, err := os.Stat(dir); err != nil {
		t.Skip("wasmgc GOROOT is not materialized")
	}
	c := DefaultFilter()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	fsys := os.DirFS(dir)
	sawRegabi, sawDwarf := false, false
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || filepath.Ext(name) != ".go" {
			continue
		}
		osOK, err := c.MatchGoFile(dir, name)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		fsOK, err := matchGoFileFS(c, ".", name, fsys)
		if err != nil {
			t.Fatalf("fs %s: %v", name, err)
		}
		if osOK != fsOK {
			t.Errorf("%s: MatchGoFile=%v fs=%v", name, osOK, fsOK)
		}
		switch name {
		case "exp_regabiargs_on.go", "exp_regabiwrappers_on.go":
			sawRegabi = true
			if osOK {
				t.Errorf("%s selected; register ABI is off for wasmgc", name)
			}
		case "exp_dwarf5_on.go":
			sawDwarf = true
			if !osOK {
				t.Errorf("%s dropped; dwarf5 is a wasmgc baseline experiment", name)
			}
		}
	}
	if !sawRegabi || !sawDwarf {
		t.Fatalf("expected regabi and dwarf5 experiment files in %s", dir)
	}
}
