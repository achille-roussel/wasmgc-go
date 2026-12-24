package rtlink

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/achille-roussel/wasmgc-go/internal/ir"
	"github.com/achille-roussel/wasmgc-go/internal/lower"
)

// EnsureJSCallbacks links runtime/jscb.go when syscall/js registers host
// callbacks or the scheduler asks whether any callback is still live.
// Sched linking already includes jscb.go with proc.go; this covers FuncOf
// programs that never park.
func EnsureJSCallbacks(mod *ir.Module, rewriteDir string) error {
	if mod == nil {
		return nil
	}
	if !scanJSCallbackNeeds(mod) {
		return nil
	}
	if mod.LookupFunc("runtime.JSCallbackAdd") != nil && mod.LookupFunc("runtime.jsCallbacksLive") != nil {
		return nil
	}
	if rewriteDir == "" {
		return fmt.Errorf("rtlink: rewrite dir unset; cannot link runtime jscb")
	}
	path := filepath.Join(rewriteDir, "runtime", "jscb.go")
	src, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("rtlink: read %s: %w", path, err)
	}
	fset, files, pkg, info, err := lower.TypeCheckFiles([]string{path}, []string{string(src)})
	if err != nil {
		return fmt.Errorf("rtlink: typecheck jscb: %w", err)
	}
	if err := lower.AppendFiles(mod, fset, files, pkg, info); err != nil {
		return fmt.Errorf("rtlink: lower jscb: %w", err)
	}
	return nil
}

func scanJSCallbackNeeds(mod *ir.Module) bool {
	need := false
	for _, f := range mod.Funcs {
		if f.Name == "syscall.js.FuncOf" || f.Name == "syscall.js.jsMakeFunc" ||
			f.Name == "runtime.jsCallbacksLive" || f.Name == "runtime.JSCallbackAdd" {
			need = true
			break
		}
		walkCalls(f.Body, func(name string) {
			switch name {
			case "syscall.js.FuncOf", "syscall.js.jsMakeFunc",
				"runtime.JSCallbackAdd", "runtime.JSCallbackDrop",
				"runtime.jsCallbacksLive":
				need = true
			}
		})
		if need {
			break
		}
	}
	return need
}
