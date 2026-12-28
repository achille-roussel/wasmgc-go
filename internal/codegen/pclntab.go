package codegen

import (
	"fmt"
	"strings"

	"github.com/achille-roussel/wasmgc-go/internal/ir"
	"github.com/achille-roussel/wasmgc-go/internal/pclntab"
	"github.com/achille-roussel/wasmgc-go/internal/wasm"
)

type pclnState struct {
	funcs     []*pcFunc
	strImport bool
	walk      bool
}

type pcFunc struct {
	fn    *ir.Func
	flags uint32
	marks []pcMark
}

type pcMark struct {
	off    uint32 // relative to the first instruction
	pos    ir.Pos
	flags  uint32
	callee string // empty for indirect calls
}

func (g *gen) detectPCLN() {
	want := map[string]bool{"runtime.stackLookup": true, "runtime.stackWalk": true}
	for _, name := range pclntab.StackIntrospectionFuncs {
		want[name] = true
	}
	found, walk := false, false
	visit := func(e ir.Expr) {
		in, ok := e.(*ir.Instr)
		if !ok || (in.Op != ir.OpCall && in.Op != ir.OpRefFunc) || !want[in.Func] {
			return
		}
		found = true
		if in.Func == "runtime.stackWalk" {
			walk = true
		}
	}
	for _, f := range g.m.Funcs {
		walkExprs(f.Body, visit)
	}
	for _, gl := range g.m.Globals {
		if in, ok := gl.Init.(*ir.Instr); ok {
			walkExprTree(in, visit)
		}
	}
	if found {
		g.pcln = &pclnState{walk: walk}
	}
}

// emitStackImports adds the host imports only called from codegen fills.
func (g *gen) emitStackImports() {
	if g.pcln == nil {
		return
	}
	if f := g.m.LookupFunc("runtime.stackStr"); f != nil && emptyPrintBody(f) {
		i32 := wasm.I32()
		ty := g.internFuncType([]wasm.ValType{i32, i32, i32}, []wasm.ValType{i32})
		g.funcs["runtime.stackStrBytes"] = g.wm.ImportFunc("go", "runtime.stackStrBytes", ty)
		g.pcln.strImport = true
	}
	if _, ok := g.funcs["runtime.stackLookup"]; !ok && g.m.LookupFunc("runtime.registerFuncPC") != nil {
		i32 := wasm.I32()
		ty := g.internFuncType([]wasm.ValType{i32}, []wasm.ValType{i32})
		g.funcs["runtime.stackLookup"] = g.wm.ImportFunc("go", "runtime.stackLookup", ty)
		g.hostImported["runtime.stackLookup"] = true
	}
	if g.pcln.walk && g.ehNeeded {
		ty := g.internFuncType(nil, nil)
		g.funcs["runtime.notePanicStack"] = g.wm.ImportFunc("go", "runtime.notePanicStack", ty)
	}
}

// bodyRegisterFuncPC resolves a function-value reference to its entry PC.
func (g *gen) bodyRegisterFuncPC() wasm.Code {
	enc := wasm.NewEncoder()
	enc.LocalGet(0)
	enc.I32Const(1)
	enc.I32Shl()
	enc.I32Const(pclntab.FuncRefBase)
	enc.I32Add()
	enc.Call(g.funcs["runtime.stackLookup"])
	return wasm.CodeFrom(nil, enc)
}

func (p *pclnState) begin(f *ir.Func) *pcFunc {
	name := f.GoName
	if name == "" {
		return nil
	}
	var flags uint32
	if strings.HasPrefix(name, "runtime.") {
		switch name {
		case "runtime.Caller", "runtime.Callers", "runtime.Stack":
			flags = pclntab.FuncHidden | pclntab.FuncKeep
		default:
			return nil
		}
	}
	pf := &pcFunc{fn: f, flags: flags}
	p.funcs = append(p.funcs, pf)
	return pf
}

func (fe *funcEmitter) markCall(in *ir.Instr) {
	pos := in.Pos
	var flags uint32
	switch in.Func {
	case "runtime.deferRun":
		if fe.inPanicHdl {
			flags = pclntab.PCPanicDefer
		}
	case "runtime.throwPanic":
		flags = pclntab.PCPanic
	}
	if pos.Line <= 0 {
		pos = fe.fn.Pos
	}
	m := pcMark{off: uint32(len(fe.enc.Bytes())), pos: pos, flags: flags}
	if in.Op == ir.OpCall {
		m.callee = in.Func
	}
	fe.pc.marks = append(fe.pc.marks, m)
}

func (g *gen) appendPCLN(raw []byte) ([]byte, error) {
	ranges, nImport, err := wasm.CodeFuncRanges(raw)
	if err != nil {
		return nil, fmt.Errorf("codegen: pclntab: %w", err)
	}
	keep := g.stackObservingFuncs()
	// Only calls that can lead to a stack capture are ever observed.
	leaf := map[string]bool{}
	for _, f := range g.m.Funcs {
		if !keep[f.Name] && !emptyPrintBody(f) && !g.hostImported[f.Name] {
			leaf[f.Name] = true
		}
	}
	for _, pf := range g.pcln.funcs {
		marks := pf.marks[:0]
		for _, m := range pf.marks {
			if m.flags == 0 && m.callee != "" && leaf[m.callee] {
				continue
			}
			marks = append(marks, m)
		}
		pf.marks = marks
	}
	t := &pclntab.Table{}
	byName := map[string]int{}
	refs := make(map[string]bool, len(g.m.FuncPCRefs))
	for _, name := range g.m.FuncPCRefs {
		refs[name] = true
	}
	recorded := map[string]bool{}
	for _, pf := range g.pcln.funcs {
		if len(pf.marks) > 0 || refs[pf.fn.GoName] {
			recorded[pf.fn.Name] = true
		}
	}
	// A function inlined into an unrecorded helper would lend its identity
	// to that helper's frames.
	for _, f := range g.m.Funcs {
		if recorded[f.Name] {
			continue
		}
		walkExprs(f.Body, func(e ir.Expr) {
			if in, ok := e.(*ir.Instr); ok && in.Op == ir.OpCall && recorded[in.Func] {
				keep[in.Func] = true
			}
		})
	}
	for _, pf := range g.pcln.funcs {
		if len(pf.marks) == 0 && !refs[pf.fn.GoName] {
			continue // a function without calls never appears on a stack
		}
		idx, ok := g.funcs[pf.fn.Name]
		if !ok || idx < nImport || int(idx-nImport) >= len(ranges) {
			continue
		}
		r := ranges[idx-nImport]
		flags := pf.flags
		if keep[pf.fn.Name] {
			flags |= pclntab.FuncKeep
		}
		fi := len(t.Funcs)
		if _, dup := byName[pf.fn.GoName]; !dup {
			byName[pf.fn.GoName] = fi
		}
		pos := pf.fn.Pos
		entry := r.InstrStart - 1
		t.Funcs = append(t.Funcs, pclntab.Func{Name: pf.fn.GoName, Entry: entry, File: pos.File, Line: pos.Line, Flags: flags})
		t.Ranges = append(t.Ranges, pclntab.Range{Start: entry, End: r.InstrEnd})
		t.PCs = append(t.PCs, pclntab.PCEntry{Offset: entry, Func: fi, File: pos.File, Line: pos.Line})
		for _, m := range pf.marks {
			e := pclntab.PCEntry{Offset: r.InstrStart + m.off, Func: fi, File: m.pos.File, Line: m.pos.Line, Flags: m.flags}
			if last := t.PCs[len(t.PCs)-1]; last.File == e.File && last.Line == e.Line && last.Flags == e.Flags {
				continue
			}
			t.PCs = append(t.PCs, e)
		}
	}

	rtFile := func(name string) string { return "runtime/" + name }
	if g.pcln.walk {
		callers := pclntab.Func{Name: "runtime.Callers", File: rtFile("extern.go"), Line: 1, Flags: pclntab.FuncCallers}
		if f := g.m.LookupFunc("runtime.Callers"); f != nil && f.Pos.Line > 0 {
			callers.File, callers.Line = f.Pos.File, f.Pos.Line
		}
		t.AddSynthetic(callers)
		t.AddSynthetic(pclntab.Func{Name: "runtime.main", File: rtFile("proc.go"), Line: 1, Flags: pclntab.FuncMain})
		t.AddSynthetic(pclntab.Func{Name: "runtime.goexit", File: rtFile("asm_wasm.s"), Line: 1, Flags: pclntab.FuncGoexit})
		t.AddSynthetic(pclntab.Func{Name: "runtime.gopanic", File: rtFile("panic.go"), Line: 1, Flags: pclntab.FuncPanic})
	}
	for _, name := range g.m.FuncPCRefs {
		fi, ok := byName[name]
		if !ok {
			fi = t.AddSynthetic(pclntab.Func{Name: name, File: "?", Line: 1})
			byName[name] = fi
		}
		t.Refs = append(t.Refs, fi)
	}
	return wasm.AppendCustomSection(raw, pclntab.SectionName, pclntab.Encode(t)), nil
}

// stackObservingFuncs returns the functions that may transitively capture a
// call stack. wasm-opt must not inline them, or their frames would vanish.
func (g *gen) stackObservingFuncs() map[string]bool {
	callers := map[string][]string{}
	indirect := []string{}
	var refs []string
	for _, f := range g.m.Funcs {
		name := f.Name
		walkExprs(f.Body, func(e ir.Expr) {
			in, ok := e.(*ir.Instr)
			if !ok {
				return
			}
			switch in.Op {
			case ir.OpCall:
				callers[in.Func] = append(callers[in.Func], name)
			case ir.OpCallRef:
				indirect = append(indirect, name)
			case ir.OpRefFunc:
				refs = append(refs, in.Func)
			}
		})
	}
	for _, gl := range g.m.Globals {
		if gl.Init != nil {
			walkExprTree(gl.Init, func(e ir.Expr) {
				if in, ok := e.(*ir.Instr); ok && in.Op == ir.OpRefFunc {
					refs = append(refs, in.Func)
				}
			})
		}
	}
	// Codegen-filled bodies have no IR call edges.
	for _, name := range []string{"runtime.panicIndex", "runtime.panicSliceB", "runtime.panicrangestate", "runtime.panicNil"} {
		callers["runtime.throwPanic"] = append(callers["runtime.throwPanic"], name)
	}
	callers["runtime.panicmakeslicelen"] = append(callers["runtime.panicmakeslicelen"], "runtime.concatstrings")
	seen := map[string]bool{}
	work := append([]string{"runtime.stackWalk", "runtime.throwPanic"}, pclntab.StackIntrospectionFuncs...)
	isRef := map[string]bool{}
	for _, r := range refs {
		isRef[r] = true
	}
	// deferRun invokes deferred closures indirectly.
	indirect = append(indirect, "runtime.deferRun")
	indirectDone := false
	for len(work) > 0 {
		n := work[len(work)-1]
		work = work[:len(work)-1]
		if seen[n] {
			continue
		}
		seen[n] = true
		work = append(work, callers[n]...)
		if isRef[n] && !indirectDone {
			indirectDone = true
			work = append(work, indirect...)
		}
	}
	return seen
}
