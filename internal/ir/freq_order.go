package ir

import "sort"

// OrderFuncsByCallFrequency reorders defined functions so the hottest call
// targets receive the lowest Wasm function indices (after imports). Imports
// and host-imported names are left for the codegen import phase; this only
// sorts mod.Funcs. Stable by name on ties.
//
// Call sites counted: OpCall and OpRefFunc. Exports / start get a boost so
// they stay relatively early.
func OrderFuncsByCallFrequency(mod *Module) {
	if mod == nil || len(mod.Funcs) < 2 {
		return
	}
	counts := map[string]int{}
	for _, f := range mod.Funcs {
		if f == nil || f.Body == nil {
			continue
		}
		countCalls(f.Body, counts)
	}
	for _, f := range mod.Funcs {
		if f == nil {
			continue
		}
		if f.Export != "" {
			counts[f.Name] += 1000
		}
	}
	sort.SliceStable(mod.Funcs, func(i, j int) bool {
		ci, cj := counts[mod.Funcs[i].Name], counts[mod.Funcs[j].Name]
		if ci != cj {
			return ci > cj
		}
		return mod.Funcs[i].Name < mod.Funcs[j].Name
	})
}

func countCalls(r Region, counts map[string]int) {
	if r == nil {
		return
	}
	switch s := r.(type) {
	case *Seq:
		for _, st := range s.Stmts {
			countCallsStmt(st, counts)
		}
	case *Block:
		countCalls(s.Body, counts)
	case *Loop:
		countCalls(s.Body, counts)
	case *If:
		countCallsExpr(s.Cond, counts)
		countCalls(s.Then, counts)
		countCalls(s.Else, counts)
	case *Try:
		countCalls(s.Body, counts)
		countCalls(s.Handler, counts)
	case *Switch:
		countCallsExpr(s.Tag, counts)
		for _, c := range s.Cases {
			countCalls(c.Body, counts)
		}
		countCalls(s.Default, counts)
	case *Dispatch:
		for _, a := range s.Arms {
			countCalls(a, counts)
		}
	}
}

func countCallsStmt(st Stmt, counts map[string]int) {
	switch s := st.(type) {
	case *ExprStmt:
		countCallsExpr(s.X, counts)
	case *Assign:
		countCallsExpr(s.Rhs, counts)
	case *Return:
		for _, e := range s.Results {
			countCallsExpr(e, counts)
		}
	case *Br:
		countCallsExpr(s.Cond, counts)
	case Region:
		countCalls(s, counts)
	}
}

func countCallsExpr(e Expr, counts map[string]int) {
	if e == nil {
		return
	}
	in, ok := e.(*Instr)
	if !ok {
		return
	}
	switch in.Op {
	case OpCall, OpRefFunc:
		if in.Func != "" {
			counts[in.Func]++
		}
	}
	for _, a := range in.Args {
		countCallsExpr(a, counts)
	}
}
