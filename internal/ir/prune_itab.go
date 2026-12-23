package ir

import "strings"

// PruneUnusedItabMethods replaces itab method slots that no live function
// loads with typed unreachable stubs. Reachability follows every ref.func in
// a live itab initializer, so a live reflect.Type itab otherwise keeps every
// Type method (FieldByName, ConvertibleTo, …) even when fmt only calls
// Kind/Elem/String/Field. Call after one PruneUnreachable so dead call sites
// are already gone; run PruneUnreachable again afterwards.
func PruneUnusedItabMethods(m *Module) {
	if m == nil {
		return
	}
	used := usedItabSlots(m)
	for _, g := range m.Globals {
		if g == nil || !strings.HasPrefix(g.Name, "$go.itab.") {
			continue
		}
		in, ok := g.Init.(*Instr)
		if !ok || in.Op != OpStructNew || in.Type == nil {
			continue
		}
		itabTy := namedType(in.Type)
		if itabTy == "" || len(in.Args) < 2 {
			continue
		}
		td := m.LookupType(itabTy)
		for i := 1; i < len(in.Args); i++ {
			field := ""
			var slotTy Type
			if td != nil && i < len(td.Fields) {
				field = td.Fields[i].Name
				slotTy = td.Fields[i].Type
			} else {
				field = "m" + itoaSlot(i-1)
			}
			if used[itabTy+"."+field] {
				continue
			}
			fnTy := namedType(slotTy)
			if fnTy == "" {
				if rf, ok := in.Args[i].(*Instr); ok && rf.Op == OpRefFunc {
					if w := m.LookupFunc(rf.Func); w != nil {
						fnTy = ensureIfaceFnTypeFromWrapper(m, rf.Func, w)
					}
				}
			}
			if fnTy == "" {
				continue
			}
			stub := ensureDeadItabStub(m, fnTy)
			in.Args[i] = &Instr{Op: OpRefFunc, Func: stub}
		}
	}
}

func usedItabSlots(m *Module) map[string]bool {
	used := map[string]bool{}
	var walkExpr func(Expr)
	var walkRegion func(Region)
	walkExpr = func(e Expr) {
		in, ok := e.(*Instr)
		if !ok {
			return
		}
		if in.Op == OpStructGet || in.Op == OpStructGetS || in.Op == OpStructGetU {
			if t := namedType(in.Type); strings.HasPrefix(t, "$go.itabtype.") && in.Field != "" && in.Field != "type" {
				used[t+"."+in.Field] = true
			}
		}
		// Pre-lowering iface calls name the method index in Field.
		if in.Op == OpIfaceCall && in.Field != "" {
			if t := namedType(in.Type2); strings.HasPrefix(t, "$go.itabtype.") {
				used[t+".m"+in.Field] = true
			}
		}
		for _, a := range in.Args {
			walkExpr(a)
		}
	}
	walkRegion = func(r Region) {
		if r == nil {
			return
		}
		switch r := r.(type) {
		case *Seq:
			for _, s := range r.Stmts {
				walkStmt(s, walkExpr, walkRegion)
			}
		case *Block:
			walkRegion(r.Body)
		case *Loop:
			walkRegion(r.Body)
		case *If:
			walkExpr(r.Cond)
			walkRegion(r.Then)
			walkRegion(r.Else)
		case *Switch:
			walkExpr(r.Tag)
			for _, c := range r.Cases {
				walkRegion(c.Body)
			}
			walkRegion(r.Default)
		case *Try:
			walkRegion(r.Body)
			walkRegion(r.Handler)
		case *Dispatch:
			for _, arm := range r.Arms {
				walkRegion(arm)
			}
		}
	}
	for _, f := range m.Funcs {
		if f != nil {
			walkRegion(f.Body)
		}
	}
	return used
}

func walkStmt(s Stmt, walkExpr func(Expr), walkRegion func(Region)) {
	switch s := s.(type) {
	case *ExprStmt:
		walkExpr(s.X)
	case *Assign:
		walkExpr(s.Rhs)
	case *Return:
		for _, e := range s.Results {
			walkExpr(e)
		}
	case *Br:
		walkExpr(s.Cond)
		for _, e := range s.Args {
			walkExpr(e)
		}
	case Region:
		walkRegion(s)
	}
}

func namedType(t Type) string {
	switch t := t.(type) {
	case *Ref:
		return t.Named
	case *TypeDef:
		return t.Name
	}
	return ""
}

func itoaSlot(i int) string {
	if i == 0 {
		return "0"
	}
	var b [12]byte
	n := len(b)
	for i > 0 {
		n--
		b[n] = byte('0' + i%10)
		i /= 10
	}
	return string(b[n:])
}

func ensureIfaceFnTypeFromWrapper(m *Module, wrapName string, w *Func) string {
	// Fallback when the itab TypeDef is missing: reuse the wrapper signature.
	name := "$go.ifacefn.dead." + wrapName
	if m.LookupType(name) != nil {
		return name
	}
	params := make([]Type, 0, len(w.Params))
	for _, p := range w.Params {
		if p != nil {
			params = append(params, p.Typ)
		}
	}
	m.InternType(&TypeDef{Name: name, Kind: TypeFunc, Params: params, Results: w.Results})
	return name
}

func ensureDeadItabStub(m *Module, fnType string) string {
	stub := "$go.deaditab." + strings.TrimPrefix(fnType, "$go.ifacefn.")
	if m.LookupFunc(stub) != nil {
		return stub
	}
	td := m.LookupType(fnType)
	var params []*Var
	var results []Type
	if td != nil {
		for i, p := range td.Params {
			params = append(params, &Var{Name: "p" + itoaSlot(i), Typ: p})
		}
		results = td.Results
	} else {
		params = []*Var{{Name: "p0", Typ: &Ref{Null: true, Heap: HeapAny}}}
	}
	m.Funcs = append(m.Funcs, &Func{
		Name:    stub,
		Params:  params,
		Results: results,
		Body:    &Seq{Stmts: []Stmt{&Unreachable{}}},
	})
	return stub
}
