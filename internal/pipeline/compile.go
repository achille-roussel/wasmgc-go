package pipeline

import (
	"context"
	"fmt"
	"path/filepath"

	"github.com/achille-roussel/wasmgc-go/internal/check"
	"github.com/achille-roussel/wasmgc-go/internal/desc"
	"github.com/achille-roussel/wasmgc-go/internal/ir"
	"github.com/achille-roussel/wasmgc-go/internal/load"
	"github.com/achille-roussel/wasmgc-go/internal/lower"
	"github.com/achille-roussel/wasmgc-go/internal/mono"
	"github.com/achille-roussel/wasmgc-go/internal/rtlink"
	"github.com/achille-roussel/wasmgc-go/internal/stdlib"
)

// Options controls a compile.
type Options struct {
	Package  string
	Tags     []string
	Names    bool
	VetFail  bool
	GOROOT   string
	Dir      string
	Backends Backends
	// Files, if non-empty, compiles these .go files as package main (single-file
	// / $GOROOT/test mode) instead of resolving Package via go list.
	Files []string
	// SkipStdlib skips materializing GOROOT when the program needs no std.
	SkipStdlib bool
	// SynthPrintRuntime synthesizes print* when rtlink did not link them
	// (unit tests). Drivers default this off; rtlink supplies std/src/runtime.
	SynthPrintRuntime bool
	// ModuleRoot is the wasmgc-go repo root (for std/src rewrites). Empty =
	// discover via FindModuleRoot.
	ModuleRoot string
	// Pure forces the pure-Go package loader (no go list / os/exec). Also
	// enabled automatically under GOOS=js. Required for Stage-2 self-host.
	Pure bool
}

// Result is the output of a compile.
type Result struct {
	Program  *load.Program
	IR       *ir.Module
	Wasm     []byte
	Warnings []check.Diagnostic
}

func resolveBackends(b Backends) Backends {
	if b.Lower == nil {
		b.Lower = Default.Lower
	}
	if b.Codegen == nil {
		b.Codegen = Default.Codegen
	}
	if b.Stdlib == nil {
		b.Stdlib = Default.Stdlib
	}
	return b
}

func resolveGOROOT(opts Options, b Backends) (string, error) {
	if opts.GOROOT != "" {
		return opts.GOROOT, nil
	}
	if opts.SkipStdlib {
		return "", nil
	}
	if b.Stdlib == nil {
		return "", nil
	}
	return b.Stdlib.GOROOT(context.Background())
}

// Compile loads, checks, lowers, and codegens a package.
func Compile(opts Options) (*Result, error) {
	b := resolveBackends(opts.Backends)
	pkg := opts.Package
	if pkg == "" {
		pkg = "."
	}
	goroot, err := resolveGOROOT(opts, b)
	if err != nil {
		return nil, fmt.Errorf("pipeline: stdlib GOROOT: %w", err)
	}
	prog, err := load.Load(load.Config{
		Dir:     opts.Dir,
		Pattern: pkg,
		Tags:    opts.Tags,
		GOROOT:  goroot,
		Files:   opts.Files,
		Pure:    opts.Pure,
	})
	if err != nil {
		return nil, err
	}
	diags, err := check.Check(prog, check.Options{VetFail: opts.VetFail})
	if err != nil {
		return nil, err
	}
	var warnings []check.Diagnostic
	for _, d := range diags {
		if d.Severity == check.SeverityError {
			return nil, d
		}
		warnings = append(warnings, d)
	}
	tab, err := mono.Program(prog)
	if err != nil {
		return nil, err
	}
	prog.Mono = tab
	mod, err := lowerProgram(b, prog, opts)
	if err != nil {
		return nil, err
	}
	if err := ir.Verify(mod); err != nil {
		return nil, fmt.Errorf("pipeline: IR verify: %w", err)
	}
	wasmBytes, err := b.Codegen.Module(mod, CodegenOptions{
		Names:             opts.Names,
		SynthPrintRuntime: opts.SynthPrintRuntime,
	})
	if err != nil {
		return nil, err
	}
	return &Result{Program: prog, IR: mod, Wasm: wasmBytes, Warnings: warnings}, nil
}

// DumpIR loads, checks, and lowers a package, returning the IR text.
func DumpIR(opts Options) (string, *Result, error) {
	b := resolveBackends(opts.Backends)
	pkg := opts.Package
	if pkg == "" {
		pkg = "."
	}
	goroot, err := resolveGOROOT(opts, b)
	if err != nil {
		return "", nil, fmt.Errorf("pipeline: stdlib GOROOT: %w", err)
	}
	prog, err := load.Load(load.Config{
		Dir:     opts.Dir,
		Pattern: pkg,
		Tags:    opts.Tags,
		GOROOT:  goroot,
		Files:   opts.Files,
		Pure:    opts.Pure,
	})
	if err != nil {
		return "", nil, err
	}
	diags, err := check.Check(prog, check.Options{VetFail: opts.VetFail})
	if err != nil {
		return "", nil, err
	}
	var warnings []check.Diagnostic
	for _, d := range diags {
		if d.Severity == check.SeverityError {
			return "", nil, d
		}
		warnings = append(warnings, d)
	}
	tab, err := mono.Program(prog)
	if err != nil {
		return "", nil, err
	}
	prog.Mono = tab
	mod, err := lowerProgram(b, prog, opts)
	if err != nil {
		return "", nil, err
	}
	if err := ir.Verify(mod); err != nil {
		// Still return IR so callers can dump on failure.
		return ir.Format(mod), &Result{Program: prog, IR: mod, Warnings: warnings}, fmt.Errorf("pipeline: IR verify: %w", err)
	}
	return ir.Format(mod), &Result{Program: prog, IR: mod, Warnings: warnings}, nil
}

// lowerProgram runs PackageHigh, links rewrite runtime print/slice panics
// (stream F), then RuntimeOps. Stub lowerers skip rtlink.
func lowerProgram(b Backends, prog *load.Program, opts Options) (*ir.Module, error) {
	if isStubLowerer(b.Lower) {
		return b.Lower.Package(prog.Packages, prog.Main)
	}
	var tab *mono.Table
	if prog.Mono != nil {
		tab, _ = prog.Mono.(*mono.Table)
	}
	if tab == nil {
		// Ensure FileSet reaches lower for Caller frame file:line even when
		// monomorphization produced no table.
		tab = &mono.Table{Fset: prog.Fset}
	} else if tab.Fset == nil {
		tab.Fset = prog.Fset
	}
	mod, err := lower.PackageHighMono(prog.Packages, prog.Main, tab)
	if err != nil {
		return nil, err
	}
	rewriteDir, err := rewriteDir(opts)
	if err != nil {
		return nil, err
	}
	if err := rtlink.EnsurePrint(mod, rewriteDir); err != nil {
		return nil, err
	}
	if err := rtlink.EnsureSlice(mod, rewriteDir); err != nil {
		return nil, err
	}
	if err := rtlink.EnsureStringConv(mod, rewriteDir); err != nil {
		return nil, err
	}
	if err := rtlink.EnsureUTF8(mod, rewriteDir); err != nil {
		return nil, err
	}
	if err := rtlink.EnsurePanic(mod, rewriteDir); err != nil {
		return nil, err
	}
	if err := rtlink.EnsureSched(mod, rewriteDir); err != nil {
		return nil, err
	}
	if err := rtlink.EnsureJSCallbacks(mod, rewriteDir); err != nil {
		return nil, err
	}
	if err := rtlink.EnsureArgs(mod, rewriteDir); err != nil {
		return nil, err
	}
	if err := rtlink.EnsureHostFS(mod, rewriteDir); err != nil {
		return nil, err
	}
	if err := rtlink.EnsureMaps(mod, rewriteDir); err != nil {
		return nil, err
	}
	rtlink.EnsurePool(mod)
	if err := rtlink.EnsurePublic(mod, rewriteDir); err != nil {
		return nil, err
	}
	// Finroots (linked by EnsurePublic when SetFinalizer is live) may introduce
	// make(map) for the O(n) keep-set; ensure map runtime is present. No-op for
	// fmt hello — finroots stays gated out.
	if err := rtlink.EnsureMaps(mod, rewriteDir); err != nil {
		return nil, err
	}
	if err := rtlink.EnsureComplexDiv(mod, rewriteDir); err != nil {
		return nil, err
	}
	// Reflect helpers (runtime.Reflect*) before desc fills their body-less IR.
	if err := rtlink.EnsureReflect(mod, rewriteDir); err != nil {
		return nil, err
	}
	// reflect.MakeChan / Select may introduce chan/select calls after the first
	// EnsureSched (which ran before rewrite reflect was fully visible).
	if err := rtlink.EnsureSched(mod, rewriteDir); err != nil {
		return nil, err
	}
	if err := rtlink.EnsureJSCallbacks(mod, rewriteDir); err != nil {
		return nil, err
	}
	// NoteElemAddr nop only — full synthaddr tables wait until after DCE.
	if err := rtlink.EnsureNoteElemNop(mod); err != nil {
		return nil, err
	}
	mapHold := rtlink.HoldMapRuntime(mod)
	// Sched/maps may introduce printstring / printnl via fatal; link if still missing.
	if err := rtlink.EnsurePrint(mod, rewriteDir); err != nil {
		return nil, err
	}
	// Stream G: descriptors and itables before RuntimeOps expands iface ops.
	if err := desc.Populate(mod, prog); err != nil {
		return nil, err
	}
	// Round 7: cache multi-use string literals as globals before RuntimeOps
	// expands OpStringLit into array.new_data + struct.new.
	ir.CacheRepeatedStringLits(mod)
	if err := lower.RuntimeOps(mod); err != nil {
		return nil, err
	}
	// RuntimeOps may introduce panicTypeAssert / panicNil via iface asserts
	// in linked chan ops closures; link any newly referenced panic/print
	// symbols and expand again.
	if err := rtlink.EnsurePanic(mod, rewriteDir); err != nil {
		return nil, err
	}
	if err := rtlink.EnsurePrint(mod, rewriteDir); err != nil {
		return nil, err
	}
	// Second EnsurePanic may append throwPanic("…string…") helpers whose
	// OpIfaceMake needs $go.itab.any.@.string. Re-scan so those itabs exist
	// before RuntimeOps expands the new boxing (ken/interfun, convert1/2).
	if err := desc.Populate(mod, prog); err != nil {
		return nil, err
	}
	if err := lower.RuntimeOps(mod); err != nil {
		return nil, err
	}
	// AppendFiles from Ensure* may have registered package inits (e.g.
	// runtime.init for gp/ngo) after Finish already built main.run.
	lower.LinkPendingInits(mod)
	// Math Float*bits bodies are unsafe pointer casts; rewrite to reinterpret
	// even when EnsureMaps/EnsureReflect did not run (Signbit-only programs).
	rtlink.EnsureFloatBits(mod)
	// Drop RegisterPoolCleanup calls (no-op) so sync.poolCleanup can die.
	ir.PruneNoopCalls(mod)
	// Blank fmt type-switch arms for types never boxed as any in this
	// program so float/complex strconv paths die before DCE (M8 size).
	ir.PruneDeadFmtTypeCases(mod)
	// Blank fmt verb arms unused by Print/Println-only programs.
	ir.PruneDeadFmtVerbs(mod)
	// Remove write-only package globals (pow10Tab, math tables) and their
	// init stores, then drop empty inits / unused data.
	ir.PruneDeadInits(mod)
	// Drop Goexit handlers when no live call remains (dead iter.Pull).
	ir.PruneUnusedGoexit(mod)
	// Round 9: closed-world instantiated-type analysis — fold TypeFor token
	// equality / Elem().Kind()==Uint8 when no matching values exist, then DCE
	// (drops ~time and encoding/base64|base32|hex from json_roundtrip).
	ir.PruneNonInstantiatedTypes(mod)
	// Drop funcs not reachable from exports / ref.func sites.
	// Not skippable after PruneNonInstantiatedTypes: that pass may call
	// dropUnreferencedTypeGlobals after its last PruneUnreachable, which
	// can expose further dead funcs/globals.
	ir.PruneUnreachable(mod)
	// Stub itab slots no remaining function loads so unused interface
	// methods (reflect.Type.FieldByName, …) can DCE.
	ir.PruneUnusedItabMethods(mod)
	ir.PruneUnreachable(mod)
	// After Field/FieldByName DCE, replace per-type $go.fieldName.* with a
	// shared empty stub so name blobs die (fmt %v does not need names).
	desc.PruneUnusedFieldNames(mod)
	ir.PruneUnreachable(mod)
	// LookupSynthAddr tables only if still reachable (bug260). Else strip nop calls.
	hadLookup := mod.LookupFunc("runtime.LookupSynthAddr") != nil
	if err := rtlink.EnsureSynthAddr(mod, rewriteDir, mapHold); err != nil {
		return nil, err
	}
	linkedSynth := !hadLookup && mod.LookupFunc("runtime.LookupSynthAddr") != nil
	if linkedSynth {
		lower.LinkPendingInits(mod)
		if err := desc.Populate(mod, prog); err != nil {
			return nil, err
		}
		if err := lower.RuntimeOps(mod); err != nil {
			return nil, err
		}
	}
	// Second scrub after late synthaddr / restored maps / note stripping.
	ir.PruneDeadInits(mod)
	ir.PruneUnreachable(mod)
	ir.PruneUnusedItabMethods(mod)
	ir.PruneUnreachable(mod)
	desc.PruneUnusedFieldNames(mod)
	ir.PruneUnreachable(mod)
	// Drop TypeDefs only interned by dead bodies (Call's $go.func.* sigs).
	ir.PruneUnusedTypes(mod)
	// Drop packed type-name / Implements records for descriptors DCE removed.
	desc.PruneDeadTypeNameTable(mod)
	desc.PruneDeadImplementsTable(mod)
	// Round 10: replace ReflectTypeAt / ReflectPointerTo br_tables with dense
	// array lookups; pack large $go.fieldType.* if-chains into a shared table.
	desc.CompactReflectTables(mod)
	// Pack remaining live const struct tables (e.g. pow10Tab when floats are
	// printed) after dead-init scrub so we do not keep side-effecting fill
	// loops for write-only tables.
	ir.PackConstStructArrays(mod)
	ir.PruneUnusedData(mod)
	// Collapse identical passive data payloads (digit alphabets, "<nil>",
	// kind-name blobs) onto one segment after unused-data scrub.
	ir.InternDuplicateData(mod)
	// Round 7: hottest defined funcs get the lowest Wasm indices (1-byte LEB).
	ir.OrderFuncsByCallFrequency(mod)
	// Round 10: hottest globals get lower indices; respect init global.get deps.
	ir.OrderGlobalsByReferenceFrequency(mod)
	return mod, nil
}

func rewriteDir(opts Options) (string, error) {
	root := opts.ModuleRoot
	if root == "" {
		var err error
		root, err = stdlib.CompilerModuleRoot()
		if err != nil {
			return "", fmt.Errorf("pipeline: compiler module root: %w", err)
		}
	}
	return filepath.Join(root, "std", "src"), nil
}
