package ir

import "strings"

// PruneUnusedGoexit drops $go.goexit handlers when no live function calls
// runtime.Goexit. slices imports iter, and iter.Pull calls Goexit, so a
// package scan marks every fmt program as a Goexit user even when Pull is
// dead. The defer pass then plants a rethrow in every deferred function and
// DCE keeps the Goexit runtime. Reachability here ignores those rethrow
// edges so a dead Pull does not pin the handlers.
func PruneUnusedGoexit(m *Module) {
	if m == nil || len(m.Funcs) == 0 {
		return
	}
	if goexitCalledFromLive(m) {
		return
	}
	for _, f := range m.Funcs {
		if f == nil || f.Body == nil {
			continue
		}
		f.Body = stripGoexitRegion(f.Body)
	}
}

func goexitCalledFromLive(m *Module) bool {
	byName := make(map[string]*Func, len(m.Funcs))
	for _, f := range m.Funcs {
		byName[f.Name] = f
	}
	byGlobal := make(map[string]*Global, len(m.Globals))
	for _, g := range m.Globals {
		byGlobal[g.Name] = g
	}
	live := map[string]bool{}
	liveGl := map[string]bool{}
	var q, gq []string
	mark := func(name string) {
		if name == "" || live[name] {
			return
		}
		switch name {
		case "runtime.Goexit", "runtime.goexit", "runtime.goexitDone":
			return
		}
		if _, ok := byName[name]; !ok {
			return
		}
		live[name] = true
		q = append(q, name)
	}
	markGl := func(name string) {
		if name == "" || liveGl[name] {
			return
		}
		if _, ok := byGlobal[name]; !ok {
			return
		}
		liveGl[name] = true
		gq = append(gq, name)
	}
	for _, f := range m.Funcs {
		if f.Export != "" {
			mark(f.Name)
		}
	}
	drain := func() {
		for len(q) > 0 || len(gq) > 0 {
			for len(q) > 0 {
				name := q[0]
				q = q[1:]
				f := byName[name]
				if f == nil || f.Body == nil {
					continue
				}
				collectRefsRegion(f.Body, mark, markGl)
			}
			for len(gq) > 0 {
				name := gq[0]
				gq = gq[1:]
				g := byGlobal[name]
				if g == nil {
					continue
				}
				collectRefsExpr(g.Init, mark, markGl)
			}
		}
	}
	drain()
	// Same implicit seeds as PruneUnreachable. A missed seed would hide a
	// live Goexit call and drop the handlers.
	printLive := false
	for _, n := range []string{"runtime.printstring", "runtime.printint", "runtime.printnl", "runtime.printuint"} {
		if live[n] {
			printLive = true
			break
		}
	}
	if printLive {
		for _, n := range []string{"runtime.printstring", "runtime.printint", "runtime.printnl", "runtime.printuint"} {
			mark(n)
		}
	}
	if live["runtime.getArgString"] {
		mark("runtime.getArg")
	}
	if live["runtime.getEnvString"] {
		mark("runtime.getEnv")
	}
	if live["runtime.HostReadFile"] {
		mark("runtime.readFile")
	}
	if live["runtime.HostZoneYear"] {
		mark("runtime.zoneDump")
	}
	if live["runtime.HostHasFS"] {
		mark("runtime.fsHas")
	}
	if live["runtime.HostOpen"] {
		mark("runtime.fsOpen")
	}
	if live["runtime.HostClose"] {
		mark("runtime.fsClose")
	}
	if live["runtime.HostRead"] {
		mark("runtime.fsRead")
	}
	if live["runtime.HostWrite"] {
		mark("runtime.fsWrite")
	}
	if live["runtime.HostStat"] {
		mark("runtime.fsStat")
	}
	if live["runtime.HostFstat"] {
		mark("runtime.fsFstat")
	}
	if live["runtime.HostReadDir"] {
		mark("runtime.fsReadDir")
	}
	if live["runtime.HostMkdir"] {
		mark("runtime.fsMkdir")
	}
	if live["runtime.HostMkdirAll"] {
		mark("runtime.fsMkdirAll")
	}
	if live["runtime.HostRemove"] {
		mark("runtime.fsRemove")
	}
	if live["runtime.HostRemoveAll"] {
		mark("runtime.fsRemoveAll")
	}
	if live["runtime.HostRename"] {
		mark("runtime.fsRename")
	}
	if live["runtime.HostGetwd"] {
		mark("runtime.fsGetwd")
	}
	if live["runtime.HostChdir"] {
		mark("runtime.fsChdir")
	}
	if live["runtime.HostTempDir"] {
		mark("runtime.fsTempDir")
	}
	if live["runtime.HostMkdtemp"] {
		mark("runtime.fsMkdtemp")
	}
	if live["runtime.HostMktemp"] {
		mark("runtime.fsMktemp")
	}
	if live["runtime.HostReadlink"] {
		mark("runtime.fsReadlink")
	}
	if live["runtime.HostEnvList"] {
		mark("runtime.envList")
	}
	if live["runtime.HostStdinRead"] {
		mark("runtime.stdinReadHost")
	}
	if live["syscall.js.valueOfString"] {
		mark("syscall.js.jsValue")
	}
	if live["syscall.js.valueToString"] {
		mark("syscall.js.jsStringCopy")
	}
	if live["syscall.js.FuncOf"] || live["syscall.js.jsMakeFunc"] {
		mark("syscall.js._jsCallback")
	}
	drain()
	for name := range live {
		f := byName[name]
		if f == nil || f.Body == nil {
			continue
		}
		called := false
		collectRefsRegion(f.Body, func(n string) {
			if n == "runtime.Goexit" {
				called = true
			}
		}, func(string) {})
		if called {
			return true
		}
	}
	return false
}

func stripGoexitRegion(r Region) Region {
	if r == nil {
		return nil
	}
	switch r := r.(type) {
	case *Seq:
		for i, s := range r.Stmts {
			r.Stmts[i] = stripGoexitStmt(s)
		}
		return r
	case *Block:
		r.Body = stripGoexitRegion(r.Body)
		return r
	case *Loop:
		r.Body = stripGoexitRegion(r.Body)
		return r
	case *If:
		r.Then = stripGoexitRegion(r.Then)
		r.Else = stripGoexitRegion(r.Else)
		return r
	case *Switch:
		for i := range r.Cases {
			r.Cases[i].Body = stripGoexitRegion(r.Cases[i].Body)
		}
		r.Default = stripGoexitRegion(r.Default)
		return r
	case *Try:
		r.Body = stripGoexitRegion(r.Body)
		r.Handler = stripGoexitRegion(r.Handler)
		if r.Tag == "$go.goexit" {
			return r.Body
		}
		return r
	case *Dispatch:
		for i, arm := range r.Arms {
			r.Arms[i] = stripGoexitRegion(arm)
		}
		return r
	}
	return r
}

func stripGoexitStmt(s Stmt) Stmt {
	if r, ok := s.(Region); ok {
		return stripGoexitRegion(r)
	}
	return s
}

// liveAnyItabGlobals returns $go.itab.any.@.* globals that PruneUnreachable
// would keep. Used by PruneDeadFmtTypeCases so dead Scan/time itabs do not
// count as boxed, while Stringer methods kept only via itab RefFunc still do.
func liveAnyItabGlobals(m *Module) map[string]bool {
	_, liveGl := reachableWalk(m, fmtSwitchFuncs)
	out := map[string]bool{}
	const p = "$go.itab.any.@."
	for name := range liveGl {
		if strings.HasPrefix(name, p) {
			out[name] = true
		}
	}
	return out
}

// liveItabTypeKeys returns concrete type keys from every live itab loaded
// outside fmt type-switch compares. Passing an interface to ...any keeps the
// original itab (Println(fmt.Errorf(...)) stays an error itab; Printf("%v",
// reflect.TypeOf(0)) stays a reflect.Type itab). Those concretes must count
// as boxed so handleMethods keeps Stringer/error/Formatter assert arms.
func liveItabTypeKeys(m *Module) map[string]bool {
	_, liveGl := reachableWalk(m, fmtSwitchFuncs)
	out := map[string]bool{}
	for name := range liveGl {
		if !strings.HasPrefix(name, "$go.itab.") {
			continue
		}
		rest := strings.TrimPrefix(name, "$go.itab.")
		i := strings.Index(rest, ".@.")
		if i < 0 {
			continue
		}
		out[rest[i+3:]] = true
	}
	return out
}

// PruneUnreachable removes functions and globals that are not reachable from
// exports. Reachability is a fixpoint over:
//
//   - call / ref.func edges from live function bodies
//   - global.get from live function bodies → live globals
//   - ref.func / call in live global initializers (itabs, type extras)
//
// Starting from every global init (the previous approach) kept every itab's
// method wrappers alive even when no live code loaded that itab — bloating
// fmt.Println("hello") well past the M8 128 KiB budget.
//
// ref.func into reflect.Value.Call / CallSlice does not keep those methods
// live (cmd/link-style): every reflect.Value itab lists Call, but fmt only
// needs Interface/Kind/etc. An actual call still marks them reachable.
func PruneUnreachable(m *Module) {
	if m == nil || len(m.Funcs) == 0 {
		return
	}
	liveFn, liveGl := reachableFromExports(m)
	// FuncOf registers callbacks the host invokes via export _jsCallback
	// (docs/design/07); keep it live and exported when makeFunc is used.
	if liveFn["syscall.js.FuncOf"] || liveFn["syscall.js.jsMakeFunc"] {
		if f := m.LookupFunc("syscall.js._jsCallback"); f != nil {
			f.Export = "_jsCallback"
			liveFn[f.Name] = true
		}
	}
	out := m.Funcs[:0]
	for _, f := range m.Funcs {
		if liveFn[f.Name] {
			out = append(out, f)
		}
	}
	m.Funcs = out

	gout := m.Globals[:0]
	for _, g := range m.Globals {
		if liveGl[g.Name] {
			gout = append(gout, g)
		}
	}
	m.Globals = gout
}

func reachableFromExports(m *Module) (liveFn, liveGl map[string]bool) {
	return reachableWalk(m, nil)
}

// fmtSwitchFuncs are fmt printers whose type-switch arms global.get itabs
// only to compare dynamic types. Counting those loads as liveness kept
// every error/Stringer itab — and strconv.Quote via ParseError.Error —
// alive in fmt.Println("hello").
var fmtSwitchFuncs = map[string]bool{
	"fmt.(*pp).printArg":      true,
	"fmt.(*pp).handleMethods": true,
	"fmt.(*pp).printValue":    true,
}

func reachableWalk(m *Module, skipItabFrom map[string]bool) (liveFn, liveGl map[string]bool) {
	liveFn = map[string]bool{}
	liveGl = map[string]bool{}
	if m == nil || len(m.Funcs) == 0 {
		return liveFn, liveGl
	}
	byName := make(map[string]*Func, len(m.Funcs))
	for _, f := range m.Funcs {
		byName[f.Name] = f
	}
	byGlobal := make(map[string]*Global, len(m.Globals))
	for _, g := range m.Globals {
		byGlobal[g.Name] = g
	}
	var fnQ, glQ []string
	var markFn, markGl func(string)

	markFn = func(name string) {
		if name == "" || liveFn[name] {
			return
		}
		if _, ok := byName[name]; !ok {
			return
		}
		liveFn[name] = true
		fnQ = append(fnQ, name)
		// Field-type IDs live in $go.fieldType.tab, not as global.get edges.
		// Once inspection is reachable, keep every live struct's field types.
		if name == fieldTypeAtFn || name == reflectFieldTy {
			markLiveStructFieldTypes(m, liveGl, byGlobal, markGl)
		}
	}
	markGl = func(name string) {
		if name == "" || liveGl[name] {
			return
		}
		g, ok := byGlobal[name]
		if !ok {
			return
		}
		liveGl[name] = true
		glQ = append(glQ, name)
		if fieldInspectHelperLive(m, liveFn) {
			markStructFieldTypeGlobals(m, g, markGl)
		}
	}

	for _, f := range m.Funcs {
		if f.Export != "" {
			markFn(f.Name)
		}
	}

	// Keep the whole print cluster if any print helper is live so println's
	// size golden stays stable across EnsurePrint linking whole print.go.
	printCluster := []string{
		"runtime.printstring", "runtime.printint", "runtime.printnl", "runtime.printuint",
		// printuint64 is linked with print.go but kept only when referenced
		// (issue 21887); seeding it here bloated println.wasm.
	}
	seedPrint := false
	seedGetArg := false

	for len(fnQ) > 0 || len(glQ) > 0 {
		for len(fnQ) > 0 {
			name := fnQ[0]
			fnQ = fnQ[1:]
			f := byName[name]
			if f == nil || f.Body == nil {
				continue
			}
			markG := markGl
			if skipItabFrom[name] {
				markG = func(g string) {
					if strings.HasPrefix(g, "$go.itab.") {
						return
					}
					markGl(g)
				}
			}
			collectRefsRegion(f.Body, markFn, markG)
		}
		for len(glQ) > 0 {
			name := glQ[0]
			glQ = glQ[1:]
			g := byGlobal[name]
			if g == nil {
				continue
			}
			collectRefsExpr(g.Init, markFn, markGl)
		}
		if !seedPrint {
			for _, n := range printCluster {
				if liveFn[n] {
					seedPrint = true
					break
				}
			}
			if seedPrint {
				for _, n := range printCluster {
					markFn(n)
				}
			}
		}
		// getArgString's body is filled by codegen and calls getArg; keep the
		// body-less host import alive when the fill target is reachable.
		if !seedGetArg && liveFn["runtime.getArgString"] {
			seedGetArg = true
			markFn("runtime.getArg")
		}
		if liveFn["runtime.getEnvString"] {
			markFn("runtime.getEnv")
		}
		if liveFn["runtime.HostReadFile"] {
			markFn("runtime.readFile")
		}
		if liveFn["runtime.HostZoneYear"] {
			markFn("runtime.zoneDump")
		}
		if liveFn["runtime.HostHasFS"] {
			markFn("runtime.fsHas")
		}
		if liveFn["runtime.HostOpen"] {
			markFn("runtime.fsOpen")
		}
		if liveFn["runtime.HostClose"] {
			markFn("runtime.fsClose")
		}
		if liveFn["runtime.HostRead"] {
			markFn("runtime.fsRead")
		}
		if liveFn["runtime.HostWrite"] {
			markFn("runtime.fsWrite")
		}
		if liveFn["runtime.HostStat"] {
			markFn("runtime.fsStat")
		}
		if liveFn["runtime.HostFstat"] {
			markFn("runtime.fsFstat")
		}
		if liveFn["runtime.HostReadDir"] {
			markFn("runtime.fsReadDir")
		}
		if liveFn["runtime.HostMkdir"] {
			markFn("runtime.fsMkdir")
		}
		if liveFn["runtime.HostMkdirAll"] {
			markFn("runtime.fsMkdirAll")
		}
		if liveFn["runtime.HostRemove"] {
			markFn("runtime.fsRemove")
		}
		if liveFn["runtime.HostRemoveAll"] {
			markFn("runtime.fsRemoveAll")
		}
		if liveFn["runtime.HostRename"] {
			markFn("runtime.fsRename")
		}
		if liveFn["runtime.HostGetwd"] {
			markFn("runtime.fsGetwd")
		}
		if liveFn["runtime.HostChdir"] {
			markFn("runtime.fsChdir")
		}
		if liveFn["runtime.HostTempDir"] {
			markFn("runtime.fsTempDir")
		}
		if liveFn["runtime.HostMkdtemp"] {
			markFn("runtime.fsMkdtemp")
		}
		if liveFn["runtime.HostMktemp"] {
			markFn("runtime.fsMktemp")
		}
		if liveFn["runtime.HostReadlink"] {
			markFn("runtime.fsReadlink")
		}
		if liveFn["runtime.HostEnvList"] {
			markFn("runtime.envList")
		}
		if liveFn["runtime.HostStdinRead"] {
			markFn("runtime.stdinReadHost")
		}
		// Codegen wraps goroutine entries and calls goexitDone after
		// $go.goexit; that call is not in IR yet when DCE runs.
		if liveFn["runtime.Goexit"] || liveFn["runtime.goexit"] {
			markFn("runtime.goexitDone")
			markFn("runtime.goexit")
		}
		// JS string bridge fills call host imports that empty IR bodies omit.
		if liveFn["syscall.js.valueOfString"] {
			markFn("syscall.js.jsValue")
		}
		if liveFn["syscall.js.valueToString"] {
			markFn("syscall.js.jsStringCopy")
		}
		if liveFn["syscall.js.FuncOf"] || liveFn["syscall.js.jsMakeFunc"] {
			markFn("syscall.js._jsCallback")
		}
	}
	return liveFn, liveGl
}

func collectRefsRegion(r Region, markFn, markGl func(string)) {
	if r == nil {
		return
	}
	switch r := r.(type) {
	case *Seq:
		for _, s := range r.Stmts {
			collectRefsStmt(s, markFn, markGl)
		}
	case *Block:
		collectRefsRegion(r.Body, markFn, markGl)
	case *Loop:
		collectRefsRegion(r.Body, markFn, markGl)
	case *If:
		collectRefsExpr(r.Cond, markFn, markGl)
		collectRefsRegion(r.Then, markFn, markGl)
		collectRefsRegion(r.Else, markFn, markGl)
	case *Switch:
		collectRefsExpr(r.Tag, markFn, markGl)
		for _, c := range r.Cases {
			collectRefsRegion(c.Body, markFn, markGl)
		}
		collectRefsRegion(r.Default, markFn, markGl)
	case *Try:
		collectRefsRegion(r.Body, markFn, markGl)
		collectRefsRegion(r.Handler, markFn, markGl)
	case *Dispatch:
		for _, arm := range r.Arms {
			collectRefsRegion(arm, markFn, markGl)
		}
	}
}

func collectRefsStmt(s Stmt, markFn, markGl func(string)) {
	switch s := s.(type) {
	case *ExprStmt:
		collectRefsExpr(s.X, markFn, markGl)
	case *Assign:
		collectRefsExpr(s.Rhs, markFn, markGl)
	case *Return:
		for _, e := range s.Results {
			collectRefsExpr(e, markFn, markGl)
		}
	case *VarDef:
		// no refs
	case *Br:
		collectRefsExpr(s.Cond, markFn, markGl)
	case Region:
		collectRefsRegion(s, markFn, markGl)
	}
}

func collectRefsExpr(e Expr, markFn, markGl func(string)) {
	if e == nil {
		return
	}
	switch e := e.(type) {
	case *Instr:
		switch e.Op {
		case OpCall:
			markFn(e.Func)
		case OpRefFunc:
			// Itab RefFunc alone must not keep Call alive — its concrete-func
			// type-switch pulls many signatures into fmt hello (issue19113).
			// Unused $go.extra.func / inType helpers are omitted at emit time
			// (needsFuncParamAPI) rather than skipped here — live type inits
			// that do embed ref.func $go.func.inType.* must keep them.
			if !IsReflectCallAPI(e.Func) {
				markFn(e.Func)
			}
		case OpGlobalGet, OpGlobalSet:
			// ScrubDeadGlobalStores removes write-only package-init stores first;
			// remaining sets (e.g. runtime.runqTail in sched) must keep the global.
			markGl(e.Global)
		}
		for _, a := range e.Args {
			collectRefsExpr(a, markFn, markGl)
		}
	}
}

// IsReflectCallAPI reports reflect.Value.Call / CallSlice and itab wrappers
// for those methods. Shared wrap names are $go.wrap.<conc>.<methodIR> (no
// iface key), e.g. $go.wrap.reflect_Value.reflect_Value_Call. RefFunc into
// these must not keep Call live: its closed-universe type-switch interns
// $go.func.* signatures even when fmt never calls Call (stdlib14 size recovery).
//
// Underscore suffixes (_Call / _CallSlice) apply only to $go.wrap.* names.
// Method-expression wrappers such as $go.reflect.mexpr.…reflect_Value_Call
// must stay live when runtime.ReflectMethodFunc holds ref.func to them
// (GOROOT/test reflectmethod7).
func IsReflectCallAPI(name string) bool {
	switch name {
	case "reflect.Value.Call", "reflect.Value.CallSlice":
		return true
	}
	if !strings.Contains(name, "reflect_Value") && !strings.Contains(name, "reflect.Value") {
		return false
	}
	if strings.HasSuffix(name, ".Call") || strings.HasSuffix(name, ".CallSlice") {
		return true
	}
	// Shared wrap form: $go.wrap.reflect_Value.reflect_Value_Call
	if strings.HasPrefix(name, "$go.wrap.") &&
		(strings.HasSuffix(name, "_Call") || strings.HasSuffix(name, "_CallSlice")) {
		return true
	}
	return false
}

// Legacy helpers kept for any external callers / tests that used the old names.
func collectFuncRefsRegion(r Region, mark func(string)) {
	collectRefsRegion(r, mark, func(string) {})
}

func collectFuncRefsStmt(s Stmt, mark func(string)) {
	collectRefsStmt(s, mark, func(string) {})
}

func collectFuncRefsExpr(e Expr, mark func(string)) {
	collectRefsExpr(e, mark, func(string) {})
}
