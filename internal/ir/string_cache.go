package ir

import (
	"fmt"
	"sort"
)

const (
	strLitInitFunc     = "$go.initStrLits"
	strLitPoolData     = "$go.strlit.pool"
	strLitFromPoolFunc = "$go.stringFromPool"
)

// CacheRepeatedStringLits replaces multi-use OpStringLit sites with
// global.get of $go.strlit.N globals. Globals are mutable refnull and filled
// once by $go.initStrLits (array.new_data is not a valid Wasm const expr, so
// we cannot put the expansion in the global initializer).
//
// Go strings are immutable; sharing headers for identical literal content is
// observationally identical for len / index / slice / == / +.
//
// Call before RuntimeOps expands OpStringLit. If the module has no runnable
// entry point to hook ($go.initStrLits), caching is skipped entirely so
// globals are never left null.
func CacheRepeatedStringLits(mod *Module) {
	if mod == nil {
		return
	}
	counts := map[string]int{}
	for _, f := range mod.Funcs {
		if f == nil || f.Body == nil {
			continue
		}
		countStringLits(f.Body, counts)
	}
	// Count lits in Global.Init for frequency only — never rewrite them
	// (Wasm global const-exprs cannot contain ref.as_non_null / call).
	for _, g := range mod.Globals {
		if g != nil && g.Init != nil {
			countStringLitsExpr(g.Init, counts)
		}
	}
	type item struct {
		s string
		n int
	}
	var multi []item
	for s, n := range counts {
		if n > 1 {
			multi = append(multi, item{s, n})
		}
	}
	if len(multi) == 0 {
		return
	}
	// Must be able to initialize before any use — otherwise leave lits inline.
	if findStrLitEntryPoint(mod) == nil {
		return
	}
	sort.Slice(multi, func(i, j int) bool {
		if multi[i].n != multi[j].n {
			return multi[i].n > multi[j].n
		}
		return multi[i].s < multi[j].s
	})

	ensureEmptyBytesGlobal(mod)
	var poolOrder []string
	for _, it := range multi {
		poolOrder = append(poolOrder, it.s)
	}
	pool := ensureStrLitPool(mod, poolOrder)
	ensureStringFromPoolHelper(mod)
	globals := map[string]string{} // lit → global name
	var initStmts []Stmt
	strTy := &Ref{Null: true, Named: "$go.string"}
	for i, it := range multi {
		gname := fmt.Sprintf("$go.strlit.%d", i)
		globals[it.s] = gname
		mod.Globals = append(mod.Globals, &Global{
			Name: gname,
			Typ:  strTy,
			Mut:  true,
			Init: &Instr{Op: OpRefNull, Type: strTy},
		})
		initStmts = append(initStmts, &ExprStmt{X: &Instr{
			Op:     OpGlobalSet,
			Global: gname,
			Args:   []Expr{stringLitInit(mod, it.s, pool)},
		}})
	}
	initStmts = append(initStmts, &Return{})
	if mod.LookupFunc(strLitInitFunc) == nil {
		mod.Funcs = append(mod.Funcs, &Func{
			Name: strLitInitFunc,
			Body: &Seq{Stmts: initStmts},
		})
	}
	if !hookStrLitInit(mod) {
		// Should not happen after findStrLitEntryPoint; be safe.
		return
	}

	for _, f := range mod.Funcs {
		if f == nil || f.Body == nil || f.Name == strLitInitFunc {
			continue
		}
		rewriteStringLits(f.Body, globals)
	}
	// Intentionally do NOT rewrite Global.Init expressions.
}

func findStrLitEntryPoint(mod *Module) *Func {
	for _, f := range mod.Funcs {
		if f == nil || f.Body == nil {
			continue
		}
		if f.Name == "main.run" || f.Export == "run" {
			return f
		}
	}
	return nil
}

// hookStrLitInit inserts call $go.initStrLits at the start of the entry
// point. Returns false if no entry point was found.
func hookStrLitInit(mod *Module) bool {
	f := findStrLitEntryPoint(mod)
	if f == nil {
		return false
	}
	seq, ok := f.Body.(*Seq)
	if !ok {
		seq = &Seq{Stmts: []Stmt{f.Body}}
		f.Body = seq
	}
	// Avoid double-insert if Cache runs twice.
	if len(seq.Stmts) > 0 {
		if es, ok := seq.Stmts[0].(*ExprStmt); ok {
			if in, ok := es.X.(*Instr); ok && in.Op == OpCall && in.Func == strLitInitFunc {
				return true
			}
		}
	}
	call := &ExprStmt{X: &Instr{Op: OpCall, Func: strLitInitFunc}}
	seq.Stmts = append([]Stmt{call}, seq.Stmts...)
	return true
}

func ensureEmptyBytesGlobal(mod *Module) {
	const gname = "$go.emptyBytes"
	if mod.LookupGlobal(gname) != nil {
		return
	}
	mod.Globals = append(mod.Globals, &Global{
		Name: gname,
		Typ:  &Ref{Named: "$go.bytes"},
		Mut:  false,
		Init: &Instr{
			Op:   OpArrayNewDefault,
			Type: &Ref{Named: "$go.bytes"},
			Args: []Expr{&Const{Op: OpI32Const, I64: 0}},
		},
	})
}

type strPoolEntry struct {
	off int
	len int
}

// ensureStrLitPool packs distinct non-empty literal payloads into one passive
// data segment (deterministic append order follows the ordered string list).
func ensureStrLitPool(mod *Module, ordered []string) map[string]strPoolEntry {
	seen := map[string]strPoolEntry{}
	var buf []byte
	for _, s := range ordered {
		if s == "" {
			continue
		}
		if _, ok := seen[s]; ok {
			continue
		}
		seen[s] = strPoolEntry{off: len(buf), len: len(s)}
		buf = append(buf, []byte(s)...)
	}
	if len(buf) == 0 {
		return seen
	}
	if d := mod.LookupData(strLitPoolData); d != nil {
		d.Bytes = buf
	} else {
		mod.Data = append(mod.Data, &Data{Name: strLitPoolData, Bytes: buf})
	}
	return seen
}

func ensureStringFromPoolHelper(mod *Module) {
	if mod.LookupFunc(strLitFromPoolFunc) != nil {
		return
	}
	off := &Var{Name: "off", Typ: TypeI32}
	ln := &Var{Name: "len", Typ: TypeI32}
	offN := &Name{Var: off}
	lnN := &Name{Var: ln}
	bytesTy := &Ref{Named: "$go.bytes"}
	strTy := &Ref{Named: "$go.string"}
	data := &Instr{
		Op:   OpArrayNewData,
		Type: bytesTy,
		Data: strLitPoolData,
		Args: []Expr{
			&Instr{Op: OpLocalGet, Args: []Expr{offN}},
			&Instr{Op: OpLocalGet, Args: []Expr{lnN}},
		},
	}
	mod.Funcs = append(mod.Funcs, &Func{
		Name:    strLitFromPoolFunc,
		Params:  []*Var{off, ln},
		Results: []Type{strTy},
		Body: &Seq{Stmts: []Stmt{&Return{Results: []Expr{&Instr{
			Op:   OpStructNew,
			Type: strTy,
			Args: []Expr{
				data,
				&Const{Op: OpI32Const, I64: 0},
				&Instr{Op: OpLocalGet, Args: []Expr{lnN}},
			},
		}}}}},
	})
}

func stringLitInit(mod *Module, s string, pool map[string]strPoolEntry) Expr {
	if s == "" {
		return &Instr{
			Op:   OpStructNew,
			Type: &Ref{Named: "$go.string"},
			Args: []Expr{
				&Instr{Op: OpGlobalGet, Global: "$go.emptyBytes"},
				&Const{Op: OpI32Const, I64: 0},
				&Const{Op: OpI32Const, I64: 0},
			},
		}
	}
	pe, ok := pool[s]
	if !ok {
		// Fallback if pool missed a string (should not happen).
		return stringLitInitInline(mod, s)
	}
	return &Instr{
		Op:   OpCall,
		Func: strLitFromPoolFunc,
		Args: []Expr{
			&Const{Op: OpI32Const, I64: int64(pe.off)},
			&Const{Op: OpI32Const, I64: int64(pe.len)},
		},
	}
}

func stringLitInitInline(mod *Module, s string) Expr {
	litName := fmt.Sprintf("$lit%d", len(mod.Data))
	for _, d := range mod.Data {
		if d != nil && string(d.Bytes) == s {
			litName = d.Name
			goto found
		}
	}
	mod.Data = append(mod.Data, &Data{Name: litName, Bytes: []byte(s)})
found:
	return &Instr{
		Op:   OpStructNew,
		Type: &Ref{Named: "$go.string"},
		Args: []Expr{
			&Instr{Op: OpArrayNewData, Type: &Ref{Named: "$go.bytes"}, Data: litName},
			&Const{Op: OpI32Const, I64: 0},
			&Const{Op: OpI32Const, I64: int64(len(s))},
		},
	}
}

func countStringLits(r Region, counts map[string]int) {
	if r == nil {
		return
	}
	switch s := r.(type) {
	case *Seq:
		for _, st := range s.Stmts {
			countStringLitsStmt(st, counts)
		}
	case *Block:
		countStringLits(s.Body, counts)
	case *Loop:
		countStringLits(s.Body, counts)
	case *If:
		countStringLitsExpr(s.Cond, counts)
		countStringLits(s.Then, counts)
		countStringLits(s.Else, counts)
	case *Try:
		countStringLits(s.Body, counts)
		countStringLits(s.Handler, counts)
	case *Switch:
		countStringLitsExpr(s.Tag, counts)
		for _, c := range s.Cases {
			countStringLits(c.Body, counts)
		}
		countStringLits(s.Default, counts)
	case *Dispatch:
		for _, a := range s.Arms {
			countStringLits(a, counts)
		}
	}
}

func countStringLitsStmt(st Stmt, counts map[string]int) {
	switch s := st.(type) {
	case *ExprStmt:
		countStringLitsExpr(s.X, counts)
	case *Assign:
		countStringLitsExpr(s.Rhs, counts)
	case *Return:
		for _, e := range s.Results {
			countStringLitsExpr(e, counts)
		}
	case *Br:
		countStringLitsExpr(s.Cond, counts)
	case Region:
		countStringLits(s, counts)
	}
}

func countStringLitsExpr(e Expr, counts map[string]int) {
	if e == nil {
		return
	}
	switch x := e.(type) {
	case *Instr:
		if x.Op == OpStringLit {
			counts[x.Str]++
		}
		for _, a := range x.Args {
			countStringLitsExpr(a, counts)
		}
	case *Const:
		if x.Op == OpStringLit {
			counts[x.Str]++
		}
	}
}

func rewriteStringLits(r Region, globals map[string]string) {
	if r == nil {
		return
	}
	switch s := r.(type) {
	case *Seq:
		for i, st := range s.Stmts {
			s.Stmts[i] = rewriteStringLitsStmt(st, globals)
		}
	case *Block:
		rewriteStringLits(s.Body, globals)
	case *Loop:
		rewriteStringLits(s.Body, globals)
	case *If:
		s.Cond = rewriteStringLitsExpr(s.Cond, globals)
		rewriteStringLits(s.Then, globals)
		rewriteStringLits(s.Else, globals)
	case *Try:
		rewriteStringLits(s.Body, globals)
		rewriteStringLits(s.Handler, globals)
	case *Switch:
		s.Tag = rewriteStringLitsExpr(s.Tag, globals)
		for i := range s.Cases {
			rewriteStringLits(s.Cases[i].Body, globals)
		}
		rewriteStringLits(s.Default, globals)
	case *Dispatch:
		for _, a := range s.Arms {
			rewriteStringLits(a, globals)
		}
	}
}

func rewriteStringLitsStmt(st Stmt, globals map[string]string) Stmt {
	switch s := st.(type) {
	case *ExprStmt:
		s.X = rewriteStringLitsExpr(s.X, globals)
		return s
	case *Assign:
		s.Rhs = rewriteStringLitsExpr(s.Rhs, globals)
		return s
	case *Return:
		for i, e := range s.Results {
			s.Results[i] = rewriteStringLitsExpr(e, globals)
		}
		return s
	case *Br:
		s.Cond = rewriteStringLitsExpr(s.Cond, globals)
		return s
	case Region:
		rewriteStringLits(s, globals)
		return s
	default:
		return st
	}
}

func rewriteStringLitsExpr(e Expr, globals map[string]string) Expr {
	if e == nil {
		return nil
	}
	switch x := e.(type) {
	case *Instr:
		if x.Op == OpStringLit {
			if g, ok := globals[x.Str]; ok {
				// global.get yields refnull; as_non_null after initStrLits.
				return &Instr{
					Op:   OpRefAsNonNull,
					Type: &Ref{Named: "$go.string"},
					Args: []Expr{&Instr{Op: OpGlobalGet, Global: g, Type: &Ref{Null: true, Named: "$go.string"}}},
				}
			}
		}
		for i, a := range x.Args {
			x.Args[i] = rewriteStringLitsExpr(a, globals)
		}
		return x
	case *Const:
		if x.Op == OpStringLit {
			if g, ok := globals[x.Str]; ok {
				return &Instr{
					Op:   OpRefAsNonNull,
					Type: &Ref{Named: "$go.string"},
					Args: []Expr{&Instr{Op: OpGlobalGet, Global: g, Type: &Ref{Null: true, Named: "$go.string"}}},
				}
			}
		}
		return x
	default:
		return e
	}
}
