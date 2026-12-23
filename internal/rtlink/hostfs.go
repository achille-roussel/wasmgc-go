package rtlink

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/achille-roussel/wasmgc-go/internal/ir"
	"github.com/achille-roussel/wasmgc-go/internal/lower"
)

// EnsureHostFS links runtime/hostfs.go when the module calls a HostFS bridge.
// PackageHigh skips GOROOT runtime, so os file APIs would otherwise miss these.
func EnsureHostFS(mod *ir.Module, rewriteDir string) error {
	if mod == nil {
		return nil
	}
	if !scanHostFSCalls(mod) {
		return nil
	}
	if mod.LookupFunc("runtime.HostHasFS") != nil {
		return nil
	}
	if rewriteDir == "" {
		return fmt.Errorf("rtlink: rewrite dir unset; cannot link runtime hostfs")
	}
	path := filepath.Join(rewriteDir, "runtime", "hostfs.go")
	src, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("rtlink: read %s: %w", path, err)
	}
	fset, files, pkg, info, err := lower.TypeCheckFiles([]string{path}, []string{string(src)})
	if err != nil {
		return fmt.Errorf("rtlink: typecheck hostfs: %w", err)
	}
	if err := lower.AppendFiles(mod, fset, files, pkg, info); err != nil {
		return fmt.Errorf("rtlink: lower hostfs: %w", err)
	}
	return nil
}

func scanHostFSCalls(mod *ir.Module) bool {
	need := false
	for _, f := range mod.Funcs {
		walkCalls(f.Body, func(name string) {
			switch name {
			case "runtime.HostHasFS", "runtime.HostOpen", "runtime.HostClose",
				"runtime.HostRead", "runtime.HostWrite", "runtime.HostStat",
				"runtime.HostFstat", "runtime.HostReadDir", "runtime.HostMkdir",
				"runtime.HostMkdirAll", "runtime.HostRemove", "runtime.HostRemoveAll",
				"runtime.HostRename", "runtime.HostGetwd", "runtime.HostChdir",
				"runtime.HostTempDir", "runtime.HostMkdtemp", "runtime.HostMktemp",
				"runtime.HostReadlink", "runtime.HostEnvList", "runtime.HostStdinRead",
				"runtime.fsHas", "runtime.fsOpen", "runtime.envList", "runtime.stdinReadHost":
				need = true
			}
		})
	}
	return need
}
