package rtlink

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/achille-roussel/wasmgc-go/internal/ir"
	"github.com/achille-roussel/wasmgc-go/internal/lower"
)

// EnsureSched links M7 scheduler / channel / select / sema / timer sources when
// the module uses go, channels, or parking imports. Optional pieces (select,
// timers, sema, rand) are linked only when the IR references them so a plain
// channel program does not pay for selectGo / timeSleep / mutex support.
func EnsureSched(mod *ir.Module, rewriteDir string) error {
	if mod == nil {
		return nil
	}
	need := scanSchedNeeds(mod)
	if !need.any {
		return nil
	}
	if mod.LookupFunc("runtime.go_") != nil && mod.LookupFunc("runtime.sched") != nil {
		fixSchedLink(mod)
		if !need.select_ || mod.LookupFunc("runtime.selectGo") != nil {
			return nil
		}
		// Channel scheduler is already linked. Append only select/rand so a
		// second EnsureSched after EnsureReflect does not duplicate proc.go.
		// select.go refers to scase/hchan in chan.go, so typecheck the
		// scheduler sources together and keep only symbols that are new.
		files := []string{
			"jscb.go", "proc.go", "chan.go", "fatal.go", "bridge.go", "print.go",
			"select.go", "rand.go",
		}
		return appendSchedSelect(mod, rewriteDir, files)
	}
	if rewriteDir == "" {
		return fmt.Errorf("rtlink: rewrite dir unset; cannot link runtime scheduler")
	}
	files := []string{
		"jscb.go", "proc.go", "chan.go",
		// throw / fatal / panicObj; exit; print* for fatal.
		"fatal.go", "bridge.go", "print.go",
	}
	if need.select_ {
		files = append(files, "select.go", "rand.go")
	}
	if need.time {
		files = append(files, "time.go")
	}
	if need.sema {
		files = append(files, "sema.go")
	}
	return appendSchedFiles(mod, rewriteDir, files, need.select_)
}

func appendSchedFiles(mod *ir.Module, rewriteDir string, files []string, select_ bool) error {
	if rewriteDir == "" {
		return fmt.Errorf("rtlink: rewrite dir unset; cannot link runtime scheduler")
	}
	var filenames []string
	var srcs []string
	for _, name := range files {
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
		return fmt.Errorf("rtlink: typecheck sched runtime: %w", err)
	}
	stripSchedFuncs(mod)
	if select_ {
		stripMapRand(mod) // rand.go may already be linked by maps/reflect
	}
	stripPrintFuncs(mod) // re-link print with sched sources
	if err := lower.AppendFiles(mod, fset, astFiles, pkg, info); err != nil {
		return fmt.Errorf("rtlink: lower sched runtime: %w", err)
	}
	fixSchedLink(mod)
	return nil
}

// appendSchedSelect typechecks scheduler sources with select.go, then drops
// any function or global that was already linked. Used when the first
// EnsureSched linked channels and a later pass needs select.
func appendSchedSelect(mod *ir.Module, rewriteDir string, files []string) error {
	if rewriteDir == "" {
		return fmt.Errorf("rtlink: rewrite dir unset; cannot link runtime scheduler")
	}
	priorFn := map[string]bool{}
	for _, f := range mod.Funcs {
		priorFn[f.Name] = true
	}
	priorGl := map[string]bool{}
	for _, g := range mod.Globals {
		priorGl[g.Name] = true
	}
	priorTy := map[string]bool{}
	for _, t := range mod.Types {
		priorTy[t.Name] = true
	}
	var filenames []string
	var srcs []string
	for _, name := range files {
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
		return fmt.Errorf("rtlink: typecheck sched runtime: %w", err)
	}
	if err := lower.AppendFiles(mod, fset, astFiles, pkg, info); err != nil {
		return fmt.Errorf("rtlink: lower sched runtime: %w", err)
	}
	keptFn := map[string]bool{}
	fnOut := mod.Funcs[:0]
	for _, f := range mod.Funcs {
		if priorFn[f.Name] {
			if keptFn[f.Name] {
				continue
			}
			keptFn[f.Name] = true
		}
		fnOut = append(fnOut, f)
	}
	mod.Funcs = fnOut
	keptGl := map[string]bool{}
	glOut := mod.Globals[:0]
	for _, g := range mod.Globals {
		if priorGl[g.Name] {
			if keptGl[g.Name] {
				continue
			}
			keptGl[g.Name] = true
		}
		glOut = append(glOut, g)
	}
	mod.Globals = glOut
	keptTy := map[string]bool{}
	tyOut := mod.Types[:0]
	for _, t := range mod.Types {
		if priorTy[t.Name] {
			if keptTy[t.Name] {
				continue
			}
			keptTy[t.Name] = true
		}
		tyOut = append(tyOut, t)
	}
	mod.Types = tyOut
	fixSchedLink(mod)
	return nil
}

func fixSchedLink(mod *ir.Module) {
	if f := mod.LookupFunc("runtime.sched"); f != nil {
		f.Export = "_sched"
	}
	renameGlobal(mod, "runtime.gp", "$g")
	// Prefer a single $g: if both existed, rename already folded uses.
	if g := mod.LookupGlobal("$g"); g != nil {
		g.Mut = true
		if g.Typ == nil {
			g.Typ = &ir.Ref{Null: true, Named: "$go.g"}
		}
	}
}

func renameGlobal(mod *ir.Module, from, to string) {
	var keep *ir.Global
	out := mod.Globals[:0]
	for _, g := range mod.Globals {
		if g.Name == from {
			g.Name = to
			if keep == nil {
				keep = g
				out = append(out, g)
			}
			continue
		}
		if g.Name == to {
			if keep == nil {
				keep = g
				out = append(out, g)
			}
			continue
		}
		out = append(out, g)
	}
	mod.Globals = out
	for _, f := range mod.Funcs {
		rewriteGlobalName(f.Body, from, to)
	}
}

func rewriteGlobalName(r ir.Region, from, to string) {
	if r == nil {
		return
	}
	walkExprs(r, func(e ir.Expr) {
		in, ok := e.(*ir.Instr)
		if !ok {
			return
		}
		if (in.Op == ir.OpGlobalGet || in.Op == ir.OpGlobalSet) && in.Global == from {
			in.Global = to
		}
	})
}

func walkExprs(r ir.Region, fn func(ir.Expr)) {
	if r == nil {
		return
	}
	switch r := r.(type) {
	case *ir.Seq:
		for _, s := range r.Stmts {
			walkStmtExprs(s, fn)
		}
	case *ir.Block:
		walkExprs(r.Body, fn)
	case *ir.Loop:
		walkExprs(r.Body, fn)
	case *ir.If:
		walkExprTree(r.Cond, fn)
		walkExprs(r.Then, fn)
		walkExprs(r.Else, fn)
	case *ir.Switch:
		walkExprTree(r.Tag, fn)
		for _, c := range r.Cases {
			walkExprs(c.Body, fn)
		}
		walkExprs(r.Default, fn)
	case *ir.Try:
		walkExprs(r.Body, fn)
		walkExprs(r.Handler, fn)
	}
}

func walkStmtExprs(s ir.Stmt, fn func(ir.Expr)) {
	switch s := s.(type) {
	case *ir.ExprStmt:
		walkExprTree(s.X, fn)
	case *ir.Assign:
		walkExprTree(s.Rhs, fn)
	case *ir.Return:
		for _, e := range s.Results {
			walkExprTree(e, fn)
		}
	case *ir.Br:
		if s.Cond != nil {
			walkExprTree(s.Cond, fn)
		}
	case ir.Region:
		walkExprs(s, fn)
	}
}

func walkExprTree(e ir.Expr, fn func(ir.Expr)) {
	if e == nil {
		return
	}
	fn(e)
	if in, ok := e.(*ir.Instr); ok {
		for _, a := range in.Args {
			walkExprTree(a, fn)
		}
	}
}

var schedSyms = []string{
	"runtime.go_", "runtime.newproc", "runtime.sched", "runtime.gopark",
	"runtime.goready", "runtime.makechan", "runtime.chanSend", "runtime.chanRecv",
	"runtime.chanClose", "runtime.selectGo", "runtime.defaultChanOps",
	"runtime.chanRecvNonblock", "runtime.trySelectReady",
	"runtime.ReflectMakeChan", "runtime.ReflectChanSend", "runtime.ReflectChanRecv",
	"runtime.ReflectChanClose", "runtime.ReflectChanLen", "runtime.ReflectChanCap",
	"runtime.ReflectSelect",
	"runtime.timeSleep", "runtime.TimeSleep", "runtime.semacquire", "runtime.semrelease",
	"runtime.runtime_Semacquire", "runtime.runtime_Semrelease",
	"runtime.runtime_SemacquireMutex", "runtime.runtime_SemacquireRWMutex",
	"runtime.runtime_SemacquireRWMutexR", "runtime.runtime_SemacquireWaitGroup",
	"runtime.Semacquire", "runtime.Semrelease",
	"runtime.park", "runtime.ready", "runtime.spawn", "runtime.goschedImport",
	"runtime.scheduleTimer", "runtime.clearTimer", "runtime.throw", "runtime.fatal",
	"runtime.Gosched", "runtime.getg", "runtime.mintParkID",
	"runtime.fastrand", "runtime.fastrandn",
	"runtime.walltime", "runtime.nanotime", "runtime.Walltime", "runtime.Nanotime",
}

// schedNeed is the granular set of runtime pieces a module requires.
type schedNeed struct {
	any     bool
	select_ bool
	time    bool
	sema    bool
}

func scanSchedNeeds(mod *ir.Module) schedNeed {
	var need schedNeed
	for _, f := range mod.Funcs {
		walkCalls(f.Body, func(name string) {
			switch name {
			case "runtime.go_", "runtime.newproc", "runtime.chanSend", "runtime.chanRecv",
				"runtime.chanClose", "runtime.makechan", "runtime.defaultChanOps",
				"runtime.gopark", "runtime.goready", "runtime.Gosched",
				"runtime.park", "runtime.ready", "runtime.spawn",
				"runtime.trySelectReady", "runtime.Goexit", "runtime.goexit",
				"runtime.goexitDone":
				need.any = true
			case "reflect.MakeChan", "reflect.Value.Send", "reflect.Value.Recv",
				"reflect.Value.TrySend", "reflect.Value.TryRecv", "reflect.Value.Close",
				"reflect.chanLenImpl", "reflect.chanCapImpl":
				// Dead reflect package bodies always mention these; only calls
				// from outside those helpers should pull chan.go (fmt hello).
				if !strings.HasPrefix(f.Name, "reflect.") {
					need.any = true
				}
			case "runtime.selectGo", "runtime.chanRecvNonblock":
				need.any = true
				need.select_ = true
			case "reflect.Select", "runtime.ReflectSelect":
				if !strings.HasPrefix(f.Name, "reflect.") {
					need.any = true
					need.select_ = true
				}
			case "runtime.timeSleep", "runtime.TimeSleep",
				"runtime.scheduleTimer", "runtime.clearTimer",
				"runtime.Walltime", "runtime.walltime",
				"runtime.Nanotime", "runtime.nanotime":
				need.any = true
				need.time = true
			case "runtime.semacquire", "runtime.semrelease",
				"runtime.runtime_Semacquire", "runtime.runtime_Semrelease",
				"runtime.runtime_SemacquireMutex", "runtime.runtime_SemacquireRWMutex",
				"runtime.runtime_SemacquireRWMutexR", "runtime.runtime_SemacquireWaitGroup",
				"runtime.Semacquire", "runtime.Semrelease":
				need.any = true
				need.sema = true
			}
		})
		walkHighOps(f.Body, func(op ir.Op) {
			switch op {
			case ir.OpGo, ir.OpChanMake, ir.OpChanSend, ir.OpChanRecv, ir.OpChanClose:
				need.any = true
			case ir.OpSelect:
				need.any = true
				need.select_ = true
			}
		})
	}
	// Dyn constructors keep reflect.Value.Send and friends, which call
	// runtime.ReflectChan*. fmt hello never reaches those constructors.
	if any, sel := dynReflectSchedNeeds(mod); any {
		need.any = true
		if sel {
			need.select_ = true
		}
	}
	return need
}

func dynReflectSchedNeeds(mod *ir.Module) (any, sel bool) {
	live := map[string]bool{}
	var q []string
	mark := func(name string) {
		if name == "" || live[name] || mod.LookupFunc(name) == nil {
			return
		}
		live[name] = true
		q = append(q, name)
	}
	for _, seed := range []string{"main.run", "main.main", "main.init", "runtime.init"} {
		mark(seed)
	}
	for _, f := range mod.Funcs {
		if strings.Contains(f.Name, ".init") || f.Export != "" {
			mark(f.Name)
		}
	}
	for len(q) > 0 {
		name := q[0]
		q = q[1:]
		f := mod.LookupFunc(name)
		if f == nil || f.Body == nil {
			continue
		}
		walkCalls(f.Body, mark)
	}
	for _, name := range []string{
		"reflect.StructOf", "reflect.ArrayOf", "reflect.SliceOf",
		"reflect.PointerTo", "reflect.PtrTo", "reflect.MapOf",
		"reflect.ChanOf", "reflect.FuncOf", "reflect.MakeChan",
		"reflect.Value.Send", "reflect.Value.Recv",
		"reflect.Value.TrySend", "reflect.Value.TryRecv", "reflect.Value.Close",
	} {
		if live[name] {
			any = true
			break
		}
	}
	if live["reflect.Select"] {
		any = true
		sel = true
	}
	return any, sel
}

func stripSchedFuncs(mod *ir.Module) {
	names := map[string]bool{}
	for _, s := range schedSyms {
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
