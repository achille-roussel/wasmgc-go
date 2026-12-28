package rtlink

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/achille-roussel/wasmgc-go/internal/ir"
	"github.com/achille-roussel/wasmgc-go/internal/lower"
)

// EnsureReflect links runtime/rtype.go with map.go (ReflectMap* needs hmap)
// when the module calls runtime.Reflect*. PackageHigh skips GOROOT runtime,
// so reflect's import "runtime" does not lower these helpers otherwise.
func EnsureReflect(mod *ir.Module, rewriteDir string) error {
	if mod == nil {
		return nil
	}
	if !scanReflectNeeds(mod) {
		return nil
	}
	if mod.LookupFunc("runtime.ReflectType") != nil {
		return nil
	}
	if rewriteDir == "" {
		return fmt.Errorf("rtlink: rewrite dir unset; cannot link runtime reflect helpers")
	}

	// synthaddr.go is linked separately via EnsureSynthAddr after DCE so fmt
	// programs that never look up packed %p addresses do not keep map[unsafe.Pointer]
	// tables live through NoteElemAddr call sites.
	files := []string{
		"rtype.go", "map.go", "rand.go",
		"fatal.go", "bridge.go", "print.go", "stringeq.go", "panic.go",
	}

	var filenames []string
	var srcs []string
	seen := map[string]bool{}
	for _, name := range files {
		if seen[name] {
			continue
		}
		seen[name] = true
		path := filepath.Join(rewriteDir, "runtime", name)
		src, err := os.ReadFile(path)
		if err != nil {
			return fmt.Errorf("rtlink: read %s: %w", path, err)
		}
		filenames = append(filenames, path)
		srcs = append(srcs, string(src))
	}
	fset, astFiles, pkg, info, err := lower.TypeCheckFiles(filenames, srcs)
	if err != nil {
		return fmt.Errorf("rtlink: typecheck reflect runtime: %w", err)
	}
	stripMapFuncs(mod)
	stripPrintFuncs(mod)
	stripReflectSupport(mod)
	stripReflectDecls(mod)
	stripPanicFuncs(mod)
	if err := lower.AppendFiles(mod, fset, astFiles, pkg, info); err != nil {
		return fmt.Errorf("rtlink: lower reflect runtime: %w", err)
	}
	fillFloatBits(mod)
	return nil
}

func stripReflectSupport(mod *ir.Module) {
	names := map[string]bool{
		"runtime.fastrand":  true,
		"runtime.fastrandn": true,
		"runtime.throw":     true,
		"runtime.fatal":     true,
		"runtime.exit":      true,
	}
	out := mod.Funcs[:0]
	for _, f := range mod.Funcs {
		if names[f.Name] || strings.HasPrefix(f.Name, "runtime.init.") {
			continue
		}
		out = append(out, f)
	}
	mod.Funcs = out
	gout := mod.Globals[:0]
	for _, g := range mod.Globals {
		if g.Name == "runtime.fastrandState" {
			continue
		}
		gout = append(gout, g)
	}
	mod.Globals = gout
}

func scanReflectNeeds(mod *ir.Module) bool {
	need := false
	for _, f := range mod.Funcs {
		walkCalls(f.Body, func(name string) {
			if strings.HasPrefix(name, "runtime.Reflect") || strings.HasPrefix(name, "runtime.(*Rtype).") {
				need = true
			}
			if name == "runtime.FatPtrBaseIndex" {
				need = true
			}
		})
	}
	return need
}

// EnsureNoteElemNop installs an IR no-op NoteElemAddr when lower injected calls.
func EnsureNoteElemNop(mod *ir.Module) error {
	return ensureNoteElemNop(mod)
}

// MapHold is a snapshot of map-runtime funcs/globals taken before DCE so a
// late EnsureSynthAddr can restore them without a full EnsureMaps re-link
// (which duplicates Reflect* symbols).
type MapHold struct {
	Funcs   []*ir.Func
	Globals []*ir.Global
}

// HoldMapRuntime snapshots the map-runtime call graph while it is still
// linked (before PruneUnreachable), including ref.func closures. Call after
// EnsureReflect.
func HoldMapRuntime(mod *ir.Module) *MapHold {
	if mod == nil || mod.LookupFunc("runtime.makemap") == nil {
		return nil
	}
	keep := map[string]bool{}
	var queue []string
	roots := []string{
		"runtime.makemap", "runtime.mapAccess", "runtime.mapAssign",
		"runtime.mapDelete", "runtime.mapClear", "runtime.mapLen",
		"runtime.mapIterStart", "runtime.mapIterNext", "runtime.mapKeyHash",
		"runtime.ReflectString", "runtime.ReflectUnboxI32", "runtime.ReflectUnboxI64",
		"runtime.ReflectUnboxF32", "runtime.ReflectUnboxF64",
		"runtime.ReflectComplex64", "runtime.ReflectComplex128",
	}
	roots = append(roots, mapHashHelpers...)
	for _, e := range roots {
		if mod.LookupFunc(e) != nil && !keep[e] {
			keep[e] = true
			queue = append(queue, e)
		}
	}
	for len(queue) > 0 {
		name := queue[0]
		queue = queue[1:]
		f := mod.LookupFunc(name)
		if f == nil || f.Body == nil {
			continue
		}
		walkCallsAndRefFuncs(f.Body, func(callee string) {
			if callee == "" || keep[callee] || mod.LookupFunc(callee) == nil {
				return
			}
			keep[callee] = true
			queue = append(queue, callee)
		})
	}
	h := &MapHold{}
	for _, f := range mod.Funcs {
		if keep[f.Name] {
			h.Funcs = append(h.Funcs, f)
		}
	}
	for _, g := range mod.Globals {
		if g.Name == "runtime.fastrandState" || g.Name == "runtime.emptyMap" ||
			strings.HasPrefix(g.Name, "runtime.map") || keep[g.Name] {
			h.Globals = append(h.Globals, g)
		}
	}
	return h
}

func walkCallsAndRefFuncs(r ir.Region, fn func(string)) {
	walkCalls(r, fn)
	walkRefFuncs(r, fn)
}

func walkRefFuncs(r ir.Region, fn func(string)) {
	if r == nil {
		return
	}
	switch r := r.(type) {
	case *ir.Seq:
		for _, s := range r.Stmts {
			walkStmtRefFuncs(s, fn)
		}
	case *ir.Block:
		walkRefFuncs(r.Body, fn)
	case *ir.Loop:
		walkRefFuncs(r.Body, fn)
	case *ir.If:
		walkRefFuncs(r.Then, fn)
		walkRefFuncs(r.Else, fn)
	case *ir.Try:
		walkRefFuncs(r.Body, fn)
		walkRefFuncs(r.Handler, fn)
	case *ir.Switch:
		for _, c := range r.Cases {
			walkRefFuncs(c.Body, fn)
		}
		walkRefFuncs(r.Default, fn)
	}
}

func walkStmtRefFuncs(s ir.Stmt, fn func(string)) {
	switch s := s.(type) {
	case *ir.ExprStmt:
		walkExprRefFuncs(s.X, fn)
	case *ir.Assign:
		walkExprRefFuncs(s.Rhs, fn)
	case *ir.Return:
		for _, e := range s.Results {
			walkExprRefFuncs(e, fn)
		}
	case *ir.If:
		walkExprRefFuncs(s.Cond, fn)
		walkRefFuncs(s.Then, fn)
		walkRefFuncs(s.Else, fn)
	case ir.Region:
		walkRefFuncs(s, fn)
	}
}

func walkExprRefFuncs(e ir.Expr, fn func(string)) {
	if e == nil {
		return
	}
	in, ok := e.(*ir.Instr)
	if !ok {
		return
	}
	if in.Op == ir.OpRefFunc && in.Func != "" {
		fn(in.Func)
	}
	for _, a := range in.Args {
		walkExprRefFuncs(a, fn)
	}
}

// RestoreMapRuntime re-attaches held map helpers if DCE removed them.
func RestoreMapRuntime(mod *ir.Module, hold *MapHold) {
	if mod == nil || hold == nil {
		return
	}
	for _, f := range hold.Funcs {
		if mod.LookupFunc(f.Name) == nil {
			mod.Funcs = append(mod.Funcs, f)
		}
	}
	have := map[string]bool{}
	for _, g := range mod.Globals {
		have[g.Name] = true
	}
	for _, g := range hold.Globals {
		if !have[g.Name] {
			mod.Globals = append(mod.Globals, g)
		}
	}
}

// EnsureSynthAddr links LookupSynthAddr / NoteElemAddr tables when still
// reachable after DCE. hold restores map runtime pruned while only the nop
// NoteElemAddr was live. When lookup is not reachable, strips nop calls.
func EnsureSynthAddr(mod *ir.Module, rewriteDir string, hold *MapHold) error {
	if mod == nil {
		return nil
	}
	return ensureSynthAddr(mod, rewriteDir, hold)
}

// EnsureSynth is the combined early path kept for tests.
func EnsureSynth(mod *ir.Module, rewriteDir string) error {
	if mod == nil {
		return nil
	}
	if err := ensureNoteElemNop(mod); err != nil {
		return err
	}
	return ensureSynthAddr(mod, rewriteDir, HoldMapRuntime(mod))
}

func scanSynthNeeds(mod *ir.Module) bool {
	need := false
	for _, f := range mod.Funcs {
		walkCalls(f.Body, func(name string) {
			switch name {
			case "runtime.LookupSynthAddr",
				"runtime.SynthPtrAddr", "runtime.SynthBaseID":
				need = true
			}
		})
	}
	return need
}

func scanNoteElemCalls(mod *ir.Module) bool {
	need := false
	for _, f := range mod.Funcs {
		walkCalls(f.Body, func(name string) {
			if name == "runtime.NoteElemAddr" {
				need = true
			}
		})
	}
	return need
}

func ensureNoteElemNop(mod *ir.Module) error {
	if mod == nil || !scanNoteElemCalls(mod) || mod.LookupFunc("runtime.NoteElemAddr") != nil {
		return nil
	}
	anyT := &ir.Ref{Null: true, Heap: ir.HeapAny}
	mod.Funcs = append(mod.Funcs, &ir.Func{
		Name: "runtime.NoteElemAddr",
		Params: []*ir.Var{
			{Name: "elem", Typ: anyT},
			{Name: "base", Typ: anyT},
			{Name: "index", Typ: ir.TypeI32},
			{Name: "elemSize", Typ: ir.TypeI32},
		},
		Body: &ir.Seq{Stmts: []ir.Stmt{&ir.Return{}}},
	})
	return nil
}

func ensureSynthAddr(mod *ir.Module, rewriteDir string, hold *MapHold) error {
	if !scanSynthNeeds(mod) {
		stripNoteElemNopCalls(mod)
		return nil
	}
	if mod.LookupFunc("runtime.LookupSynthAddr") != nil {
		return nil
	}
	if !scanNoteElemCalls(mod) {
		// No &arr[i] notes: make SynthAddr a pure 0 so LookupSynthAddr dies
		// (fmt float keeps %p via conservative verb prune but needs no tables).
		rewriteSynthAddrNop(mod)
		return nil
	}
	if rewriteDir == "" {
		return fmt.Errorf("rtlink: rewrite dir unset; cannot link runtime synthaddr")
	}
	RestoreMapRuntime(mod, hold)
	if mod.LookupFunc("runtime.makemap") == nil {
		if err := EnsureMaps(mod, rewriteDir); err != nil {
			return err
		}
	}
	path := filepath.Join(rewriteDir, "runtime", "synthaddr.go")
	src, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("rtlink: read %s: %w", path, err)
	}
	fset, astFiles, pkg, info, err := lower.TypeCheckFiles([]string{path}, []string{string(src)})
	if err != nil {
		return fmt.Errorf("rtlink: typecheck synthaddr runtime: %w", err)
	}
	stripSynthDecls(mod)
	if err := lower.AppendFiles(mod, fset, astFiles, pkg, info); err != nil {
		return fmt.Errorf("rtlink: lower synthaddr runtime: %w", err)
	}
	return nil
}




// rewriteSynthAddrNop replaces reflect.Value.SynthAddr with `return 0` so
// LookupSynthAddr is unreferenced when no NoteElemAddr call sites remain.
func rewriteSynthAddrNop(mod *ir.Module) {
	f := mod.LookupFunc("reflect.Value.SynthAddr")
	if f == nil {
		return
	}
	f.Body = &ir.Seq{Stmts: []ir.Stmt{
		&ir.Return{Results: []ir.Expr{&ir.Const{Op: ir.OpI32Const, I64: 0}}},
	}}
}


func stripNoteElemNopCalls(mod *ir.Module) {
	if mod == nil {
		return
	}
	for _, f := range mod.Funcs {
		if f.Body != nil {
			f.Body = stripNoteElemRegion(f.Body)
		}
	}
	out := mod.Funcs[:0]
	for _, f := range mod.Funcs {
		if f.Name == "runtime.NoteElemAddr" {
			continue
		}
		out = append(out, f)
	}
	mod.Funcs = out
}

func stripNoteElemRegion(r ir.Region) ir.Region {
	if r == nil {
		return nil
	}
	switch r := r.(type) {
	case *ir.Seq:
		out := make([]ir.Stmt, 0, len(r.Stmts))
		for _, s := range r.Stmts {
			if es, ok := s.(*ir.ExprStmt); ok && isNoteElemCall(es.X) {
				continue
			}
			if a, ok := s.(*ir.Assign); ok && len(a.Lhs) == 0 && isNoteElemCall(a.Rhs) {
				continue
			}
			if reg, ok := s.(ir.Region); ok {
				out = append(out, stripNoteElemRegion(reg).(ir.Stmt))
				continue
			}
			out = append(out, s)
		}
		r.Stmts = out
		return r
	case *ir.Block:
		r.Body = stripNoteElemRegion(r.Body)
		return r
	case *ir.Loop:
		r.Body = stripNoteElemRegion(r.Body)
		return r
	case *ir.If:
		r.Then = stripNoteElemRegion(r.Then)
		r.Else = stripNoteElemRegion(r.Else)
		return r
	case *ir.Switch:
		for i := range r.Cases {
			r.Cases[i].Body = stripNoteElemRegion(r.Cases[i].Body)
		}
		r.Default = stripNoteElemRegion(r.Default)
		return r
	case *ir.Try:
		r.Body = stripNoteElemRegion(r.Body)
		r.Handler = stripNoteElemRegion(r.Handler)
		return r
	case *ir.Dispatch:
		for i := range r.Arms {
			r.Arms[i] = stripNoteElemRegion(r.Arms[i])
		}
		return r
	}
	return r
}

func isNoteElemCall(e ir.Expr) bool {
	in, ok := e.(*ir.Instr)
	return ok && in.Op == ir.OpCall && in.Func == "runtime.NoteElemAddr"
}

func stripSynthDecls(mod *ir.Module) {
	names := map[string]bool{
		"runtime.SynthBaseID":     true,
		"runtime.SynthPtrAddr":    true,
		"runtime.NoteElemAddr":    true,
		"runtime.LookupSynthAddr": true,
	}
	out := mod.Funcs[:0]
	for _, f := range mod.Funcs {
		if names[f.Name] {
			continue
		}
		out = append(out, f)
	}
	mod.Funcs = out
	gout := mod.Globals[:0]
	for _, g := range mod.Globals {
		switch g.Name {
		case "runtime.synthBaseIDs", "runtime.synthElemAddrs", "runtime.nextSynthBase":
			continue
		}
		gout = append(gout, g)
	}
	mod.Globals = gout
}
