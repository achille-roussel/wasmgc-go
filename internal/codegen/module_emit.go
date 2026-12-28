package codegen

import (
	"fmt"
	"sort"

	"github.com/achille-roussel/wasmgc-go/internal/ir"
	"github.com/achille-roussel/wasmgc-go/internal/wasm"
)

func (g *gen) emitImports() error {
	if g.needsMemory {
		// go.runtime.write (fd i32, ptr i32, n i32) -> i32
		writeTy := g.internFuncType(
			[]wasm.ValType{wasm.I32(), wasm.I32(), wasm.I32()},
			[]wasm.ValType{wasm.I32()},
		)
		g.importWrite = g.wm.ImportFunc("go", "runtime.write", writeTy)
		g.hasWrite = true
		g.funcs["go.runtime.write"] = g.importWrite
	}
	needExit := g.ehNeeded || g.callsHost("runtime.exit")
	if needExit {
		exitTy := g.internFuncType([]wasm.ValType{wasm.I32()}, nil)
		g.exitIdx = g.wm.ImportFunc("go", "runtime.exit", exitTy)
		g.funcs["go.runtime.exit"] = g.exitIdx
		g.funcs["runtime.exit"] = g.exitIdx
		g.hasExit = true
		g.hostImported["runtime.exit"] = true
	}
	if err := g.emitSchedImports(); err != nil {
		return err
	}
	return nil
}

// hostImportIR maps IR func names to Wasm import names under module "go".
// park/ready/spawn are always imported (JSPI required, no opt-out); the rest
// stay reachability-gated.
var hostImportIR = []struct {
	irName     string
	importName string
	always     bool
}{
	{"runtime.park", "runtime.park", true},
	{"runtime.ready", "runtime.ready", true},
	{"runtime.spawn", "runtime.spawn", true},
	{"runtime.goschedImport", "runtime.gosched", false},
	{"runtime.gcGosched", "runtime.gosched", false}, // public_stubs GC yield
	{"runtime.scheduleTimer", "runtime.scheduleTimer", false},
	{"runtime.clearTimer", "runtime.clearTimer", false},
	{"runtime.walltime", "runtime.walltime", false},
	{"runtime.nanotime", "runtime.nanotime", false},
	{"runtime.getArgc", "runtime.getArgc", false},
	{"runtime.getArg", "runtime.getArg", false},
	{"runtime.getEnv", "runtime.getEnv", false},
	{"runtime.readFile", "runtime.readFile", false},
	{"runtime.zoneDump", "runtime.zoneDump", false},
	{"runtime.fsHas", "runtime.fsHas", false},
	{"runtime.fsOpen", "runtime.fsOpen", false},
	{"runtime.fsClose", "runtime.fsClose", false},
	{"runtime.fsRead", "runtime.fsRead", false},
	{"runtime.fsWrite", "runtime.fsWrite", false},
	{"runtime.fsStat", "runtime.fsStat", false},
	{"runtime.fsFstat", "runtime.fsFstat", false},
	{"runtime.fsReadDir", "runtime.fsReadDir", false},
	{"runtime.fsMkdir", "runtime.fsMkdir", false},
	{"runtime.fsMkdirAll", "runtime.fsMkdirAll", false},
	{"runtime.fsRemove", "runtime.fsRemove", false},
	{"runtime.fsRemoveAll", "runtime.fsRemoveAll", false},
	{"runtime.fsRename", "runtime.fsRename", false},
	{"runtime.fsGetwd", "runtime.fsGetwd", false},
	{"runtime.fsChdir", "runtime.fsChdir", false},
	{"runtime.fsTempDir", "runtime.fsTempDir", false},
	{"runtime.fsMkdtemp", "runtime.fsMkdtemp", false},
	{"runtime.fsMktemp", "runtime.fsMktemp", false},
	{"runtime.fsReadlink", "runtime.fsReadlink", false},
	{"runtime.envList", "runtime.envList", false},
	{"runtime.stdinReadHost", "runtime.stdinRead", false},
	// syscall/js host imports (07); reachability-gated like clocks/args.
	{"syscall.js.jsGet", "js.get", false},
	{"syscall.js.jsSet", "js.set", false},
	{"syscall.js.jsCall", "js.call", false},
	{"syscall.js.jsNew", "js.new", false},
	{"syscall.js.jsValue", "js.value", false},
	{"syscall.js.jsAwait", "js.await", false},
	{"syscall.js.jsHTTPGet", "js.httpGet", false},
	{"syscall.js.jsStringCopy", "js.stringCopy", false},
	{"syscall.js.jsNumber", "js.number", false},
	{"syscall.js.jsTruthy", "js.truthy", false},
	{"syscall.js.jsTypeof", "js.typeof", false},
	{"syscall.js.jsEqual", "js.equal", false},
	{"syscall.js.jsInstanceOf", "js.instanceOf", false},
	{"syscall.js.jsMakeFunc", "js.makeFunc", false},
	// Lazy Error.stack + pclntab traceback (reachability-gated).
	{"runtime.stackWalk", "runtime.stackWalk", false},
	{"runtime.stackPC", "runtime.stackPC", false},
	{"runtime.stackLine", "runtime.stackLine", false},
	{"runtime.stackEntry", "runtime.stackEntry", false},
	{"runtime.stackNameBytes", "runtime.stackNameBytes", false},
	{"runtime.stackFileBytes", "runtime.stackFileBytes", false},
	{"runtime.stackLookupLine", "runtime.stackLookupLine", false},
	{"runtime.stackLookupEntry", "runtime.stackLookupEntry", false},
	{"runtime.stackLookupNameBytes", "runtime.stackLookupNameBytes", false},
	{"runtime.stackLookupFileBytes", "runtime.stackLookupFileBytes", false},
	{"runtime.notePanicStack", "runtime.notePanicStack", false},
	{"runtime.clearPanicStack", "runtime.clearPanicStack", false},
}

// alwaysSchedImportSigs are Wasm types for the always-on scheduler imports
// when the IR has not linked empty bodies yet (e.g. empty_main).
var alwaysSchedImportSigs = map[string]struct {
	params  []wasm.ValType
	results []wasm.ValType
}{
	"runtime.park":  {params: []wasm.ValType{wasm.I32()}, results: []wasm.ValType{wasm.I32()}},
	"runtime.ready": {params: []wasm.ValType{wasm.I32()}},
	"runtime.spawn": {},
}

func (g *gen) emitSchedImports() error {
	for _, h := range hostImportIR {
		if !h.always && !g.needsHostImport(h.irName) {
			continue
		}
		if g.hostImported[h.irName] {
			continue
		}
		f := g.m.LookupFunc(h.irName)
		var ty uint32
		if f != nil && emptyPrintBody(f) {
			params, err := g.valTypes(paramTypes(f))
			if err != nil {
				return fmt.Errorf("codegen: import %s params: %w", h.irName, err)
			}
			results, err := g.valTypes(f.Results)
			if err != nil {
				return fmt.Errorf("codegen: import %s results: %w", h.irName, err)
			}
			ty = g.internFuncType(params, results)
		} else if h.always {
			sig := alwaysSchedImportSigs[h.irName]
			ty = g.internFuncType(sig.params, sig.results)
		} else {
			continue
		}
		idx := g.wm.ImportFunc("go", h.importName, ty)
		g.funcs[h.irName] = idx
		g.hostImported[h.irName] = true
	}
	return nil
}

func (g *gen) needsHostImport(irName string) bool {
	f := g.m.LookupFunc(irName)
	if f == nil || !emptyPrintBody(f) {
		return false
	}
	if g.callsHost(irName) {
		return true
	}
	// getArg is only invoked from the getArgString codegen fill (reverse bridge).
	if irName == "runtime.getArg" {
		gs := g.m.LookupFunc("runtime.getArgString")
		return gs != nil && emptyPrintBody(gs) && g.callsHost("runtime.getArgString")
	}
	// getEnv is only invoked from the getEnvString codegen fill.
	if irName == "runtime.getEnv" {
		gs := g.m.LookupFunc("runtime.getEnvString")
		return gs != nil && emptyPrintBody(gs) && g.callsHost("runtime.getEnvString")
	}
	if irName == "runtime.readFile" {
		gs := g.m.LookupFunc("runtime.HostReadFile")
		return gs != nil && emptyPrintBody(gs) && g.callsHost("runtime.HostReadFile")
	}
	if irName == "runtime.zoneDump" {
		gs := g.m.LookupFunc("runtime.HostZoneYear")
		return gs != nil && emptyPrintBody(gs) && g.callsHost("runtime.HostZoneYear")
	}
	for _, fill := range hostFSFillNames {
		if g.hostFSImportFor(fill) == irName && g.hostFSFill(fill) && g.callsHost(fill) {
			return true
		}
	}
	// js.value / js.stringCopy are called from string-bridge fills.
	if irName == "syscall.js.jsValue" {
		vs := g.m.LookupFunc("syscall.js.valueOfString")
		return vs != nil && emptyPrintBody(vs) && g.callsHost("syscall.js.valueOfString")
	}
	if irName == "syscall.js.jsStringCopy" {
		vs := g.m.LookupFunc("syscall.js.valueToString")
		return vs != nil && emptyPrintBody(vs) && g.callsHost("syscall.js.valueToString")
	}
	// stack*Bytes helpers are invoked from codegen string fills.
	if fill := stackBytesFillFor(irName); fill != "" {
		gs := g.m.LookupFunc(fill)
		return gs != nil && emptyPrintBody(gs)
	}
	// throwPanic / gorecover fills call these when pclntab is emitted.
	if irName == "runtime.notePanicStack" || irName == "runtime.clearPanicStack" {
		return g.needPCLN
	}
	return false
}

func stackBytesFillFor(irName string) string {
	switch irName {
	case "runtime.stackNameBytes":
		return "runtime.stackName"
	case "runtime.stackFileBytes":
		return "runtime.stackFile"
	case "runtime.stackLookupNameBytes":
		return "runtime.stackLookupName"
	case "runtime.stackLookupFileBytes":
		return "runtime.stackLookupFile"
	}
	return ""
}

func (g *gen) callsHost(name string) bool {
	for _, f := range g.m.Funcs {
		if f.Name == name {
			continue
		}
		found := false
		walkExprs(f.Body, func(e ir.Expr) {
			in, ok := e.(*ir.Instr)
			if ok && in.Op == ir.OpCall && in.Func == name {
				found = true
			}
		})
		if found {
			return true
		}
	}
	return false
}

func (g *gen) emitMemory() {
	g.wm.AddMemory(wasm.Limits{Min: 1})
	g.hasMemory = true
	// Global bump pointer for the linear bridge (docs/design/07).
	g.memBumpIdx = g.wm.AddGlobal(
		wasm.GlobalType{Type: wasm.I32(), Mutable: true},
		wasm.ConstI32(0),
	)
	g.hasMemBump = true
	g.globals["$memBump"] = g.memBumpIdx
}

func (g *gen) emitGlobals() error {
	// Pre-register indices for globals we are about to emit so const exprs
	// can global.get siblings later in the list and self-refs for recursive
	// types (encoding/json RecursiveSlice). Indices match AddGlobal order.
	var pending []*ir.Global
	for _, gl := range g.m.Globals {
		if _, exists := g.globals[gl.Name]; exists {
			continue // e.g. $memBump already added
		}
		pending = append(pending, gl)
	}
	base := g.wm.NextGlobalIndex()
	for i, gl := range pending {
		g.globals[gl.Name] = base + uint32(i)
	}
	for _, gl := range pending {
		vt, err := g.valType(gl.Typ)
		if err != nil {
			return fmt.Errorf("codegen: global %s: %w", gl.Name, err)
		}
		init, err := g.constExpr(gl.Init, gl.Typ)
		if err != nil {
			return fmt.Errorf("codegen: global %s init: %w", gl.Name, err)
		}
		idx := g.wm.AddGlobal(wasm.GlobalType{Type: vt, Mutable: gl.Mut}, init)
		if idx != g.globals[gl.Name] {
			return fmt.Errorf("codegen: global %s index mismatch (got %d want %d)", gl.Name, idx, g.globals[gl.Name])
		}
	}
	return nil
}

func (g *gen) constExpr(e ir.Expr, typ ir.Type) ([]byte, error) {
	if e == nil {
		// Zero value.
		switch t := typ.(type) {
		case *ir.NumType:
			switch t.Kind {
			case ir.I32:
				return wasm.ConstI32(0), nil
			case ir.I64:
				enc := wasm.NewEncoder()
				enc.I64Const(0)
				enc.End()
				return enc.Bytes(), nil
			case ir.F32:
				enc := wasm.NewEncoder()
				enc.F32Const(0)
				enc.End()
				return enc.Bytes(), nil
			case ir.F64:
				enc := wasm.NewEncoder()
				enc.F64Const(0)
				enc.End()
				return enc.Bytes(), nil
			}
		case *ir.Ref:
			// Non-nullable string globals cannot be ref.null (Wasm rejects the
			// constant expression). Emit the Go zero: empty $go.string header
			// over a zero-length $go.bytes array (docs/design/03).
			if !t.Null && t.Named == "$go.string" {
				bytesIdx, err := g.typeIndexOf(&ir.Ref{Named: "$go.bytes"})
				if err != nil {
					return nil, err
				}
				strIdx, err := g.typeIndexOf(t)
				if err != nil {
					return nil, err
				}
				enc := wasm.NewEncoder()
				enc.I32Const(0)
				enc.ArrayNewDefault(bytesIdx)
				enc.I32Const(0)
				enc.I32Const(0)
				enc.StructNew(strIdx)
				enc.End()
				return enc.Bytes(), nil
			}
			ht, err := g.heapType(t)
			if err != nil {
				return nil, err
			}
			return wasm.ConstRefNull(ht), nil
		case *ir.Extern:
			return wasm.ConstRefNull(wasm.HeapTypeExtern()), nil
		}
		return nil, fmt.Errorf("no zero init for %s", typ)
	}
	enc := wasm.NewEncoder()
	fe := &funcEmitter{g: g, enc: enc}
	if err := fe.emitExpr(e); err != nil {
		return nil, err
	}
	enc.End()
	return enc.Bytes(), nil
}

func (g *gen) emitData() error {
	if len(g.m.Data) == 0 {
		return nil
	}
	// One passive segment for all literals / packed tables: drops per-segment
	// header tax, enables substring sharing, and keeps array.new_data indices
	// as a single-byte LEB (0). data.drop is never emitted by this backend.
	pool := buildDataPoolWithFreq(g.m.Data, countDataRefs(g.m))
	idx := g.wm.AddPassiveData(pool.bytes)
	for _, d := range g.m.Data {
		if d == nil {
			continue
		}
		g.data[d.Name] = idx
		g.dataOff[d.Name] = pool.off[d.Name]
	}
	return nil
}

func (g *gen) declareFuncs() error {
	for _, f := range g.m.Funcs {
		if g.hostImported[f.Name] {
			continue // already ImportFunc'd
		}
		params, err := g.valTypes(paramTypes(f))
		if err != nil {
			return fmt.Errorf("codegen: func %s params: %w", f.Name, err)
		}
		results, err := g.valTypes(f.Results)
		if err != nil {
			return fmt.Errorf("codegen: func %s results: %w", f.Name, err)
		}
		ty := g.internFuncType(params, results)
		idx := g.wm.AddFunc(ty)
		g.funcs[f.Name] = idx
	}
	return nil
}

func paramTypes(f *ir.Func) []ir.Type {
	out := make([]ir.Type, len(f.Params))
	for i, p := range f.Params {
		out[i] = p.Typ
	}
	return out
}

func (g *gen) emitFuncBodies() error {
	for _, f := range g.m.Funcs {
		if g.hostImported[f.Name] {
			continue // imports have no code section entry
		}
		g.recordFuncEntry(f.Name, f.Pos)
		switch {
		case f.Name == "runtime.printstring" && g.fillPrintString:
			g.wm.AddCode(g.bodyPrintString())
			continue
		case f.Name == "runtime.printint" && g.fillPrintInt:
			g.wm.AddCode(g.bodyPrintInt())
			continue
		case f.Name == "runtime.printnl" && g.fillPrintNL:
			g.wm.AddCode(g.bodyPrintNL())
			continue
		case f.Name == "syscall.writeHost" && g.fillWriteHost:
			g.wm.AddCode(g.bodyWriteHost())
			continue
		case f.Name == "runtime.getArgString" && g.fillGetArgString:
			g.wm.AddCode(g.bodyGetArgString())
			continue
		case f.Name == "runtime.getEnvString" && g.fillGetEnvString:
			g.wm.AddCode(g.bodyGetEnvString())
			continue
		case f.Name == "runtime.stackName" && g.fillStackName:
			g.wm.AddCode(g.bodyStackName())
			continue
		case f.Name == "runtime.stackFile" && g.fillStackFile:
			g.wm.AddCode(g.bodyStackFile())
			continue
		case f.Name == "runtime.stackLookupName" && g.fillStackLookupName:
			g.wm.AddCode(g.bodyStackLookupName())
			continue
		case f.Name == "runtime.stackLookupFile" && g.fillStackLookupFile:
			g.wm.AddCode(g.bodyStackLookupFile())
			continue
		case f.Name == "runtime.HostReadFile" && g.fillHostReadFile:
			g.wm.AddCode(g.bodyHostReadFile())
			continue
		case f.Name == "runtime.HostZoneYear" && g.fillHostZoneYear:
			g.wm.AddCode(g.bodyHostZoneYear())
			continue
		case f.Name == "runtime.HostHasFS" && g.hostFSFill(f.Name):
			g.wm.AddCode(g.bodyHostHasFS())
			continue
		case f.Name == "runtime.HostOpen" && g.hostFSFill(f.Name):
			g.wm.AddCode(g.bodyHostOpen())
			continue
		case f.Name == "runtime.HostClose" && g.hostFSFill(f.Name):
			g.wm.AddCode(g.bodyHostClose())
			continue
		case f.Name == "runtime.HostRead" && g.hostFSFill(f.Name):
			g.wm.AddCode(g.bodyHostRW(false))
			continue
		case f.Name == "runtime.HostWrite" && g.hostFSFill(f.Name):
			g.wm.AddCode(g.bodyHostRW(true))
			continue
		case f.Name == "runtime.HostStdinRead" && g.hostFSFill(f.Name):
			g.wm.AddCode(g.bodyHostStdinRead())
			continue
		case f.Name == "runtime.HostStat" && g.hostFSFill(f.Name):
			g.wm.AddCode(g.bodyHostQueryPath("runtime.fsStat", true))
			continue
		case f.Name == "runtime.HostReadDir" && g.hostFSFill(f.Name):
			g.wm.AddCode(g.bodyHostQueryPath("runtime.fsReadDir", false))
			continue
		case f.Name == "runtime.HostReadlink" && g.hostFSFill(f.Name):
			g.wm.AddCode(g.bodyHostQueryPath("runtime.fsReadlink", false))
			continue
		case f.Name == "runtime.HostFstat" && g.hostFSFill(f.Name):
			g.wm.AddCode(g.bodyHostQueryFD())
			continue
		case f.Name == "runtime.HostGetwd" && g.hostFSFill(f.Name):
			g.wm.AddCode(g.bodyHostQuery0("runtime.fsGetwd"))
			continue
		case f.Name == "runtime.HostTempDir" && g.hostFSFill(f.Name):
			g.wm.AddCode(g.bodyHostQuery0("runtime.fsTempDir"))
			continue
		case f.Name == "runtime.HostEnvList" && g.hostFSFill(f.Name):
			g.wm.AddCode(g.bodyHostQuery0("runtime.envList"))
			continue
		case f.Name == "runtime.HostMkdir" && g.hostFSFill(f.Name):
			g.wm.AddCode(g.bodyHostPathPerm("runtime.fsMkdir"))
			continue
		case f.Name == "runtime.HostMkdirAll" && g.hostFSFill(f.Name):
			g.wm.AddCode(g.bodyHostPathPerm("runtime.fsMkdirAll"))
			continue
		case f.Name == "runtime.HostRemove" && g.hostFSFill(f.Name):
			g.wm.AddCode(g.bodyHostPathErr("runtime.fsRemove"))
			continue
		case f.Name == "runtime.HostRemoveAll" && g.hostFSFill(f.Name):
			g.wm.AddCode(g.bodyHostPathErr("runtime.fsRemoveAll"))
			continue
		case f.Name == "runtime.HostChdir" && g.hostFSFill(f.Name):
			g.wm.AddCode(g.bodyHostPathErr("runtime.fsChdir"))
			continue
		case f.Name == "runtime.HostRename" && g.hostFSFill(f.Name):
			g.wm.AddCode(g.bodyHostRename())
			continue
		case f.Name == "runtime.HostMkdtemp" && g.hostFSFill(f.Name):
			g.wm.AddCode(g.bodyHostTwoPath("runtime.fsMkdtemp"))
			continue
		case f.Name == "runtime.HostMktemp" && g.hostFSFill(f.Name):
			g.wm.AddCode(g.bodyHostMktemp())
			continue
		case f.Name == "syscall.js.valueOfString" && g.fillJSValueOfString:
			g.wm.AddCode(g.bodyJSValueOfString())
			continue
		case f.Name == "syscall.js.valueToString" && g.fillJSValueToString:
			g.wm.AddCode(g.bodyJSValueToString())
			continue
		case f.Name == "runtime.panicIndex" && g.fillPanicIndex:
			if g.hasEH {
				g.wm.AddCode(g.bodyPanicMsg("runtime error: index out of range"))
			} else {
				g.wm.AddCode(bodyUnreachable())
			}
			continue
		case f.Name == "runtime.panicSliceB" && g.fillPanicSliceB:
			if g.hasEH {
				g.wm.AddCode(g.bodyPanicMsg("runtime error: slice bounds out of range"))
			} else {
				g.wm.AddCode(bodyUnreachable())
			}
			continue
		case f.Name == "runtime.panicrangestate" && g.fillPanicRange:
			if g.hasEH {
				g.wm.AddCode(g.bodyPanicMsg("range function continued iteration after loop body panic"))
			} else {
				g.wm.AddCode(bodyUnreachable())
			}
			continue
		case f.Name == "runtime.panicNil" && g.fillPanicNil:
			if g.hasEH {
				g.wm.AddCode(g.bodyPanicMsg("runtime error: invalid memory address or nil pointer dereference"))
			} else {
				g.wm.AddCode(bodyUnreachable())
			}
			continue
		case g.ehFill[f.Name]:
			switch f.Name {
			case "runtime.throwPanic":
				g.wm.AddCode(g.bodyThrowPanic())
			case "runtime.gorecover":
				g.wm.AddCode(g.bodyGorecover())
			case "runtime.deferRun":
				g.wm.AddCode(g.bodyDeferRun())
			case "runtime.unrecoveredPanic":
				g.wm.AddCode(g.bodyUnrecoveredPanic())
			case "runtime.goexit", "runtime.Goexit":
				g.wm.AddCode(g.bodyGoexit())
			case "runtime.concatstrings":
				g.wm.AddCode(g.bodyConcatStrings())
			case "runtime.semaPtrSame":
				g.wm.AddCode(g.bodySemaPtrSame())
			default:
				g.wm.AddCode(bodyUnreachable())
			}
			continue
		}
		body, err := g.emitFunc(f)
		if err != nil {
			return err
		}
		g.wm.AddCode(body)
	}
	return nil
}

func (g *gen) emitExports() {
	for _, f := range g.m.Funcs {
		if f.Export == "" {
			continue
		}
		idx, ok := g.funcs[f.Name]
		if !ok {
			continue
		}
		g.wm.ExportFunc(f.Export, idx)
	}
	if g.hasMemory {
		g.wm.ExportMemory("memory", 0)
	}
}

func (g *gen) emitNames() {
	ns := &wasm.NameSection{ModuleName: "wasmgc"}
	// Sort by index for deterministic name sections.
	type pair struct {
		idx  uint32
		name string
	}
	var fns []pair
	for name, idx := range g.funcs {
		fns = append(fns, pair{idx, name})
	}
	sort.Slice(fns, func(i, j int) bool { return fns[i].idx < fns[j].idx })
	for _, p := range fns {
		ns.Functions = append(ns.Functions, wasm.FuncName{Index: p.idx, Name: p.name})
	}
	var tys []pair
	for name, idx := range g.types.ByName {
		tys = append(tys, pair{idx, name})
	}
	sort.Slice(tys, func(i, j int) bool { return tys[i].idx < tys[j].idx })
	for _, p := range tys {
		ns.Types = append(ns.Types, wasm.TypeName{Index: p.idx, Name: p.name})
	}
	g.wm.Names = ns
}

func (g *gen) emitFunc(f *ir.Func) (wasm.Code, error) {
	fe := newFuncEmitter(g, f)
	if err := fe.emit(); err != nil {
		return wasm.Code{}, fmt.Errorf("codegen: func %s: %w", f.Name, err)
	}
	return wasm.CodeFrom(fe.locals, fe.enc), nil
}

func (g *gen) addDeclarativeRefFuncs() {
	// Only ref.func in function bodies needs an explicit declarative
	// element entry. ref.func in global (constant) initializers
	// implicitly declares its target (Wasm function-references rule);
	// listing those too inflates the element section ~4 B per index
	// under the old flags=7 encoding.
	seen := map[uint32]bool{}
	var idxs []uint32
	add := func(name string) {
		idx, ok := g.funcs[name]
		if !ok || seen[idx] {
			return
		}
		seen[idx] = true
		idxs = append(idxs, idx)
	}
	for _, f := range g.m.Funcs {
		walkExprs(f.Body, func(e ir.Expr) {
			if in, ok := e.(*ir.Instr); ok && in.Op == ir.OpRefFunc {
				add(in.Func)
			}
		})
	}
	if len(idxs) > 0 {
		g.wm.AddDeclarativeFuncs(idxs...)
	}
}
