// Package jsglue embeds the wasmgc-go JS host glue so wasmgc-go run/build work
// outside the source tree without WASMGC_JS.
//
// Layout (mirrors Go's wasm_exec.js / wasm_exec_node.js split):
//
//   lib/wasmgc-browser.js  — browser runtime (no Node fs/CLI)
//   lib/wasmgc.js          — Node/CLI entry (imports the browser module)
//
// Keep embedded bytes in sync with lib/ (TestMatchesLib enforces this).
// Browser builds emit MinifyJS(BrowserSource) as wasmgc.js beside the Wasm.
package jsglue

import (
	_ "embed"
	"fmt"
	"os"
	"path/filepath"
	"sync"
)

//go:embed wasmgc-browser.js
var BrowserSource string

//go:embed wasmgc.js
var NodeSource string

// Source is the Node/CLI glue (lib/wasmgc.js). Prefer BrowserSource for
// browser-facing copies.
var Source string

func init() {
	Source = NodeSource
}

// BrowserKeepNames are export names that must survive MinifyJS mangling so
// pages and Node can import them.
var BrowserKeepNames = map[string]bool{
	"buildImports":       true,
	"createScheduler":    true,
	"runInstance":        true,
	"runWasm":            true,
	"zoneYearText":       true,
	"SUSPENDING_IMPORTS": true,
	"setHostInstaller":   true,
	"hostEnvObject":      true,
	"errnoResult":        true,
	"noFS":               true,
	"isNode":             true,
	"installMemFS":       true,
	"memFSRead":          true,
}

// BrowserMinified returns the deterministic minified browser glue.
func BrowserMinified() (string, error) {
	return MinifyJS(BrowserSource, BrowserKeepNames)
}

var (
	materializeOnce sync.Once
	materializePath string
	materializeErr  error
)

// Path returns a filesystem path to the Node/CLI glue (wasmgc.js), with
// wasmgc-browser.js written beside it so the relative import resolves.
// Prefer WASMGC_JS when set by the caller; otherwise write the embedded
// sources to a per-process temp directory once and reuse it.
func Path() (string, error) {
	if p := os.Getenv("WASMGC_JS"); p != "" {
		return p, nil
	}
	materializeOnce.Do(func() {
		dir, err := os.MkdirTemp("", "wasmgc-js-*")
		if err != nil {
			materializeErr = err
			return
		}
		browserPath := filepath.Join(dir, "wasmgc-browser.js")
		if err := os.WriteFile(browserPath, []byte(BrowserSource), 0o644); err != nil {
			materializeErr = err
			return
		}
		path := filepath.Join(dir, "wasmgc.js")
		if err := os.WriteFile(path, []byte(NodeSource), 0o644); err != nil {
			materializeErr = err
			return
		}
		materializePath = path
	})
	if materializeErr != nil {
		return "", fmt.Errorf("jsglue: materialize embedded wasmgc.js: %w", materializeErr)
	}
	return materializePath, nil
}
