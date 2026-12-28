package rtlink

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/achille-roussel/wasmgc-go/internal/ir"
	"github.com/achille-roussel/wasmgc-go/internal/lower"
)

// EnsureMaps links runtime map.go (+ rand for seeds) when the module uses
// map ops or calls runtime.map*. Fills body-less f32bits/f64bits with
// reinterpret IR (design 12 nosuspend intrinsic stand-in).
func EnsureMaps(mod *ir.Module, rewriteDir string) error {
	if mod == nil {
		return nil
	}
	if !scanMapNeeds(mod) {
		return nil
	}
	if mod.LookupFunc("runtime.makemap") != nil && mod.LookupFunc("runtime.mapAccess") != nil {
		fillFloatBits(mod)
		return nil
	}
	if rewriteDir == "" {
		return fmt.Errorf("rtlink: rewrite dir unset; cannot link runtime maps")
	}
	// TypeCheckFiles is isolated — include every dep map.go needs even when
	// those symbols are already linked into the module (sched/select/print).
	// rtype.go: mapKeyHash uses ReflectType/ReflectTypeName for unhashable keys.
	// panic.go: mapKeyHash uses throwPanic/panicErr (and panic_index may need it).
	files := []string{"map.go", "rand.go", "fatal.go", "bridge.go", "print.go", "stringeq.go", "rtype.go", "panic.go"}
	needPanic := mod.LookupFunc("runtime.panicUncomparable") == nil &&
		mod.LookupFunc("runtime.deferRun") == nil
	needPanicIndex := mod.LookupFunc("runtime.panicIndex") == nil
	// panic.go is always typechecked with map.go; if panic symbols are already
	// in the module, drop re-linked panic funcs after AppendFiles (keep index).
	panicTypecheckOnly := !needPanic
	if needPanicIndex {
		files = append(files, "panic_index.go")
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
		return fmt.Errorf("rtlink: typecheck map runtime: %w", err)
	}
	stripMapFuncs(mod)
	stripMapRand(mod)
	stripPrintFuncs(mod)
	stripMapSupport(mod)
	stripReflectDecls(mod)
	prior := append([]*ir.Func(nil), mod.Funcs...)
	if err := lower.AppendFiles(mod, fset, astFiles, pkg, info); err != nil {
		return fmt.Errorf("rtlink: lower map runtime: %w", err)
	}
	if panicTypecheckOnly {
		// panic.go was typecheck-only: drop its re-linked symbols, restore the
		// prior copies, and keep panic_index helpers from the append.
		index := map[string]*ir.Func{}
		for _, f := range mod.Funcs {
			switch f.Name {
			case "runtime.panicIndex", "runtime.panicIndexU", "runtime.panicBounds",
				"runtime.panicSliceToArray", "runtime.itoa", "runtime.itoa64",
				"runtime.uitoa", "runtime.digit":
				index[f.Name] = f
			}
		}
		stripPanicFuncs(mod)
		for _, f := range prior {
			if mod.LookupFunc(f.Name) == nil {
				mod.Funcs = append(mod.Funcs, f)
			}
		}
		for _, name := range []string{
			"runtime.panicIndex", "runtime.panicIndexU", "runtime.panicBounds",
			"runtime.panicSliceToArray", "runtime.itoa", "runtime.itoa64",
			"runtime.uitoa", "runtime.digit",
		} {
			if f := index[name]; f != nil && mod.LookupFunc(name) == nil {
				mod.Funcs = append(mod.Funcs, f)
			}
		}
	}
	fillFloatBits(mod)
	return nil
}

var mapSyms = append([]string{
	"runtime.makemap", "runtime.mapAccess", "runtime.mapAssign", "runtime.mapDelete",
	"runtime.mapClear", "runtime.mapLen", "runtime.mapIterStart", "runtime.mapIterNext",
	"runtime.mapKeyHash", "runtime.ctrlFull", "runtime.h2Tag",
}, mapHashHelpers...)

// mapHashHelpers are called only from the desc-generated runtime.mapKeyHash
// body, so HoldMapRuntime must root them explicitly.
var mapHashHelpers = []string{
	"runtime.mix32", "runtime.hashI64", "runtime.hashF32", "runtime.hashF64",
	"runtime.hashC64", "runtime.hashC128", "runtime.f32hash", "runtime.f64hash",
	"runtime.f32bits", "runtime.f64bits", "runtime.strhash",
	"runtime.hashPtrIdentity", "runtime.hashObjIdentity", "runtime.objId",
	"runtime.panicUnhashable", "runtime.panicUnhashableName",
}

func scanMapNeeds(mod *ir.Module) bool {
	for _, f := range mod.Funcs {
		need := false
		walkCalls(f.Body, func(name string) {
			switch name {
			case "runtime.makemap", "runtime.mapAccess", "runtime.mapAssign",
				"runtime.mapDelete", "runtime.mapClear", "runtime.mapLen",
				"runtime.mapIterStart", "runtime.mapIterNext", "runtime.mapKeyHash":
				need = true
			}
		})
		walkHighOps(f.Body, func(op ir.Op) {
			switch op {
			case ir.OpMapMake, ir.OpMapGet, ir.OpMapSet, ir.OpMapDelete,
				ir.OpMapLen, ir.OpMapIter, ir.OpMapNext:
				need = true
			}
		})
		if need {
			return true
		}
	}
	// Also detect $go.hmap types in the module (make already emits OpMapMake).
	return false
}

func stripMapFuncs(mod *ir.Module) {
	names := map[string]bool{}
	for _, s := range mapSyms {
		names[s] = true
	}
	// Helpers and methods from map.go not in mapSyms.
	for _, s := range []string{
		"runtime.mapCapForHint",
		"runtime.mapCheckWrite",
		"runtime.(*hmap).growTo",
		"runtime.(*hmap).insertNew",
		"runtime.(*hmap).maybeGrow",
	} {
		names[s] = true
	}
	out := mod.Funcs[:0]
	for _, f := range mod.Funcs {
		if names[f.Name] {
			continue
		}
		out = append(out, f)
	}
	mod.Funcs = out
}

// stripMapRand drops fastrand symbols so AppendFiles can re-emit rand.go
// (already linked by sched/select) without duplicate func/global errors.
func stripMapRand(mod *ir.Module) {
	drop := map[string]bool{
		"runtime.fastrand":  true,
		"runtime.fastrandn": true,
	}
	out := mod.Funcs[:0]
	for _, f := range mod.Funcs {
		if drop[f.Name] {
			continue
		}
		out = append(out, f)
	}
	mod.Funcs = out
	gOut := mod.Globals[:0]
	for _, g := range mod.Globals {
		if g.Name == "runtime.fastrandState" {
			continue
		}
		gOut = append(gOut, g)
	}
	mod.Globals = gOut
}

// stripMapSupport drops fatal/exit/throw so AppendFiles can re-emit them.
func stripMapSupport(mod *ir.Module) {
	drop := map[string]bool{
		"runtime.throw": true,
		"runtime.fatal": true,
		"runtime.exit":  true,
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

// stripReflectDecls drops Reflect* / Rtype methods so EnsureMaps can re-link
// rtype.go (mapKeyHash needs ReflectTypeName) without duplicate funcs.
func stripReflectDecls(mod *ir.Module) {
	out := mod.Funcs[:0]
	for _, f := range mod.Funcs {
		if len(f.Name) >= 16 && f.Name[:16] == "runtime.Reflect" {
			continue
		}
		if f.Name == "runtime.(*Rtype).Kind" || f.Name == "runtime.(*Rtype).ID" {
			continue
		}
		out = append(out, f)
	}
	mod.Funcs = out
}

// EnsureFloatBits rewrites math.Float*bits / Float*frombits (and runtime /
// internal/strconv helpers) to Wasm reinterpret ops. The std math bodies use
// unsafe.Pointer casts that lower to fat-pointer loads and trap with
// "illegal cast" on Wasm GC when maps/reflect were never linked — so this
// must run for every program that imports math, not only EnsureMaps/Reflect.
func EnsureFloatBits(mod *ir.Module) {
	fillFloatBits(mod)
}

// fillFloatBits replaces empty f32bits/f64bits bodies with reinterpret.
// Also fills internal.strconv.float*bits / float*frombits (deps.go overlay)
// and math.Float*bits / Float*frombits (unsafe pointer cast is not valid on
// Wasm GC — those bodies become f64.reinterpret_i64 / i64.reinterpret_f64).
func fillFloatBits(mod *ir.Module) {
	fillReinterpret := func(name string, op ir.Op, force bool) {
		f := mod.LookupFunc(name)
		if f == nil || len(f.Params) != 1 {
			return
		}
		if !force && !emptyBody(f) {
			return
		}
		p := f.Params[0]
		f.Body = &ir.Seq{Stmts: []ir.Stmt{
			&ir.Return{Results: []ir.Expr{
				&ir.Instr{Op: op, Args: []ir.Expr{&ir.Name{Raw: p.Name, Var: p}}},
			}},
		}}
	}
	fillReinterpret("runtime.f32bits", ir.OpI32ReinterpretF32, false)
	fillReinterpret("runtime.f64bits", ir.OpI64ReinterpretF64, false)
	fillReinterpret("internal.strconv.float32bits", ir.OpI32ReinterpretF32, false)
	fillReinterpret("internal.strconv.float64bits", ir.OpI64ReinterpretF64, false)
	fillReinterpret("internal.strconv.float32frombits", ir.OpF32ReinterpretI32, false)
	fillReinterpret("internal.strconv.float64frombits", ir.OpF64ReinterpretI64, false)
	fillReinterpret("math.Float32bits", ir.OpI32ReinterpretF32, true)
	fillReinterpret("math.Float64bits", ir.OpI64ReinterpretF64, true)
	fillReinterpret("math.Float32frombits", ir.OpF32ReinterpretI32, true)
	fillReinterpret("math.Float64frombits", ir.OpF64ReinterpretI64, true)
}
