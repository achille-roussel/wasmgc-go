package jsglue_test

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/achille-roussel/wasmgc-go/internal/jsglue"
)

func TestBrowserHasNoNodeImport(t *testing.T) {
	src := jsglue.BrowserSource
	if strings.Contains(src, `from "node:`) || strings.Contains(src, `from 'node:`) ||
		strings.Contains(src, `import("node:`) || strings.Contains(src, `import('node:`) {
		t.Fatal("wasmgc-browser.js must not reference node: modules")
	}
	if strings.Contains(src, "node:fs") || strings.Contains(src, "node:path") {
		t.Fatal("wasmgc-browser.js must not mention node builtins")
	}
}

func TestNodeImportsBrowser(t *testing.T) {
	if !strings.Contains(jsglue.NodeSource, `from "./wasmgc-browser.js"`) {
		t.Fatal("wasmgc.js should import ./wasmgc-browser.js")
	}
	if !strings.Contains(jsglue.NodeSource, `from "node:fs"`) {
		t.Fatal("wasmgc.js should statically import node:fs")
	}
}

func TestMatchesLib(t *testing.T) {
	_, thisFile, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("runtime.Caller failed")
	}
	libDir := filepath.Join(filepath.Dir(thisFile), "..", "..", "lib")
	for _, name := range []string{"wasmgc-browser.js", "wasmgc.js"} {
		want, err := os.ReadFile(filepath.Join(libDir, name))
		if err != nil {
			t.Fatal(err)
		}
		var got string
		switch name {
		case "wasmgc-browser.js":
			got = jsglue.BrowserSource
		case "wasmgc.js":
			got = jsglue.NodeSource
		}
		if string(want) != got {
			t.Fatalf("embedded %s diverged from lib/%s (%d vs %d bytes)", name, name, len(got), len(want))
		}
	}
}

func TestPath(t *testing.T) {
	t.Setenv("WASMGC_JS", "")
	p, err := jsglue.Path()
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != jsglue.NodeSource {
		t.Fatal("materialized wasmgc.js does not match embed")
	}
	browser := filepath.Join(filepath.Dir(p), "wasmgc-browser.js")
	bdata, err := os.ReadFile(browser)
	if err != nil {
		t.Fatal(err)
	}
	if string(bdata) != jsglue.BrowserSource {
		t.Fatal("materialized wasmgc-browser.js does not match embed")
	}
}
