package rtlink

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/achille-roussel/wasmgc-go/internal/ir"
	"github.com/achille-roussel/wasmgc-go/internal/lower"
)

// Public runtime symbols that PackageHigh never lowers from GOROOT runtime.
// Linked from std/src/runtime/public_stubs.go when a module calls them.
var publicStubSyms = []string{
	"runtime.GC",
	"runtime.GOMAXPROCS",
	"runtime.KeepAlive",
	"runtime.SetFinalizer",
	"runtime.registerFinalizer",
	"runtime.clearFinalizer",
	"runtime.FuncForPC",
	"runtime.registerFuncPC",
	"runtime.ClosFuncPC",
	"runtime.Caller",
	"runtime.Callers",
	"runtime.CallersFrames",
	"runtime.Stack",
	"runtime.stackWalk",
	"runtime.stackPC",
	"runtime.stackLine",
	"runtime.stackEntry",
	"runtime.stackNameBytes",
	"runtime.stackFileBytes",
	"runtime.stackName",
	"runtime.stackFile",
	"runtime.stackLookupLine",
	"runtime.stackLookupEntry",
	"runtime.stackLookupNameBytes",
	"runtime.stackLookupFileBytes",
	"runtime.stackLookupName",
	"runtime.stackLookupFile",
	"runtime.notePanicStack",
	"runtime.clearPanicStack",
	"runtime.NumCPU",
	"runtime.Breakpoint",
	"runtime.ReadMemStats",
	"runtime.MemProfile",
	"runtime.Goexit",
	"runtime.goexitDone",
	"runtime.GOROOT",
	"runtime.Version",
	"runtime.(*Func).Name",
	"runtime.(*Func).Entry",
	"runtime.(*Func).FileLine",
	"runtime.(*Frames).Next",
	"runtime.(*MemProfileRecord).InUseBytes",
	"runtime.(*MemProfileRecord).InUseObjects",
	"runtime.(*MemProfileRecord).Stack",
}

// EnsurePublic links thin public runtime stubs (GC, Caller, Stack, …) when
// the module calls them. Bodies are no-ops / zeros so language tests that
// only need the symbols to resolve can compile and run.
func EnsurePublic(mod *ir.Module, rewriteDir string) error {
	if mod == nil {
		return nil
	}
	need := scanPublicCalls(mod)
	if len(need) == 0 {
		return nil
	}
	needFin := need["runtime.registerFinalizer"] || need["runtime.clearFinalizer"] || need["runtime.SetFinalizer"]
	// Already linked if the primary entry points exist with bodies.
	if hasPrintBody(mod, "runtime.GC") || hasPrintBody(mod, "runtime.Caller") {
		if needFin {
			return EnsureFinRoots(mod, rewriteDir)
		}
		return nil
	}
	if rewriteDir == "" {
		return fmt.Errorf("rtlink: rewrite dir unset; cannot link runtime public stubs")
	}
	path := filepath.Join(rewriteDir, "runtime", "public_stubs.go")
	src, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("rtlink: read %s: %w", path, err)
	}
	srcText := string(src)
	filenames := []string{path}
	srcs := []string{srcText}
	// stack_host.go declares Error.stack / pclntab host imports used by Caller.
	stackPath := filepath.Join(rewriteDir, "runtime", "stack_host.go")
	if stackSrc, err := os.ReadFile(stackPath); err == nil {
		filenames = append(filenames, stackPath)
		srcs = append(srcs, string(stackSrc))
	}
	if needFin {
		// Drop no-op fin root stubs; real bodies come from finroots.go.
		srcText = stripFinRootStubs(srcText)
		srcs[0] = srcText
		finPath := filepath.Join(rewriteDir, "runtime", "finroots.go")
		finSrc, err := os.ReadFile(finPath)
		if err != nil {
			return fmt.Errorf("rtlink: read %s: %w", finPath, err)
		}
		filenames = append(filenames, finPath)
		srcs = append(srcs, string(finSrc))
	}
	fset, files, pkg, info, err := lower.TypeCheckFiles(filenames, srcs)
	if err != nil {
		return fmt.Errorf("rtlink: typecheck public stubs: %w", err)
	}
	if err := lower.AppendFiles(mod, fset, files, pkg, info); err != nil {
		return fmt.Errorf("rtlink: lower public stubs: %w", err)
	}
	return nil
}

// EnsureFinRoots replaces no-op fin-root stubs with finroots.go bodies when
// public stubs were already linked without finalizer support.
func EnsureFinRoots(mod *ir.Module, rewriteDir string) error {
	if mod == nil {
		return nil
	}
	if !isFinRootStub(mod) {
		return nil
	}
	if rewriteDir == "" {
		return fmt.Errorf("rtlink: rewrite dir unset; cannot link runtime finroots")
	}
	finPath := filepath.Join(rewriteDir, "runtime", "finroots.go")
	finSrc, err := os.ReadFile(finPath)
	if err != nil {
		return fmt.Errorf("rtlink: read %s: %w", finPath, err)
	}
	stripFinRootFuncs(mod)
	fset, files, pkg, info, err := lower.TypeCheckFiles([]string{finPath}, []string{string(finSrc)})
	if err != nil {
		return fmt.Errorf("rtlink: typecheck finroots: %w", err)
	}
	if err := lower.AppendFiles(mod, fset, files, pkg, info); err != nil {
		return fmt.Errorf("rtlink: lower finroots: %w", err)
	}
	return nil
}

func isFinRootStub(mod *ir.Module) bool {
	f := mod.LookupFunc("runtime.noteRoot")
	if f == nil || f.Body == nil {
		return true
	}
	seq, ok := f.Body.(*ir.Seq)
	if !ok {
		return false
	}
	// Real noteRoot has several stmts; stub is `return -1`.
	return len(seq.Stmts) <= 2
}

func stripFinRootFuncs(mod *ir.Module) {
	drop := map[string]bool{
		"runtime.finRootsKeep": true, "runtime.finRootsActive": true,
		"runtime.finRootsBeginGC": true, "runtime.finRootsEndGC": true,
		"runtime.keepAliveFin":   true,
		"runtime.enterRootFrame": true, "runtime.leaveRootFrame": true,
		"runtime.noteRoot": true, "runtime.setRoot": true, "runtime.setRoot2": true,
		"runtime.clearRoot": true, "runtime.noteGlobal": true,
		"runtime.rootBundleStart": true, "runtime.rootBundleAdd": true,
		"runtime.setGlobalRoot": true, "runtime.clearGlobalRoot": true,
		"runtime.clearGlobal":         true,
		"runtime.registerFinEdge":     true,
		"runtime.registerFinSlotEdge": true,
	}
	out := mod.Funcs[:0]
	for _, f := range mod.Funcs {
		if drop[f.Name] {
			continue
		}
		out = append(out, f)
	}
	mod.Funcs = out
}

// stripFinRootStubs removes the no-op fin-root function stubs from public_stubs
// source so finroots.go can define the real bodies in the same typecheck.
func stripFinRootStubs(src string) string {
	names := []string{
		"finRootsKeep", "finRootsActive", "finRootsBeginGC", "finRootsEndGC", "keepAliveFin",
		"enterRootFrame", "leaveRootFrame",
		"noteRoot", "setRoot2", "setRoot", "clearRoot", "noteGlobal",
		"rootBundleStart", "rootBundleAdd", "setGlobalRoot", "clearGlobalRoot", "clearGlobal", "registerFinEdge", "registerFinSlotEdge",
	}
	for _, name := range names {
		src = stripGoFunc(src, name)
	}
	return src
}

func stripGoFunc(src, name string) string {
	// Match "func name(" or "func name "
	sig := "func " + name
	for {
		i := strings.Index(src, sig)
		if i < 0 {
			return src
		}
		// Ensure it is exactly this function name (next rune is '(' or space).
		rest := src[i+len(sig):]
		if len(rest) == 0 || (rest[0] != '(' && rest[0] != ' ') {
			// false hit; skip past
			src = src[:i] + src[i+1:]
			continue
		}
		// Find opening brace of body.
		brace := strings.Index(src[i:], "{")
		if brace < 0 {
			return src
		}
		brace += i
		depth := 0
		end := -1
		for j := brace; j < len(src); j++ {
			switch src[j] {
			case '{':
				depth++
			case '}':
				depth--
				if depth == 0 {
					end = j + 1
					break
				}
			}
			if end >= 0 {
				break
			}
		}
		if end < 0 {
			return src
		}
		src = src[:i] + src[end:]
		return src
	}
}

func scanPublicCalls(mod *ir.Module) map[string]bool {
	want := make(map[string]bool, len(publicStubSyms))
	for _, s := range publicStubSyms {
		want[s] = true
	}
	found := map[string]bool{}
	for _, f := range mod.Funcs {
		walkCalls(f.Body, func(name string) {
			if want[name] {
				found[name] = true
			}
		})
	}
	return found
}
