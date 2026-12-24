package ir

// InternDuplicateData merges passive data segments that share an identical
// payload and rewrites every array.new_data reference onto the kept name.
// String / byte literals and packed descriptor blobs often repeat the same
// digits, kind names, and "<nil>" across packages; keeping one copy shrinks
// the data section without changing program semantics.
func InternDuplicateData(m *Module) {
	if m == nil || len(m.Data) < 2 {
		return
	}
	canon := map[string]string{} // payload → kept segment name
	rename := map[string]string{}
	kept := make([]*Data, 0, len(m.Data))
	for _, d := range m.Data {
		if d == nil {
			continue
		}
		key := string(d.Bytes)
		if existing, ok := canon[key]; ok {
			if d.Name != existing {
				rename[d.Name] = existing
			}
			continue
		}
		canon[key] = d.Name
		kept = append(kept, d)
	}
	if len(rename) == 0 {
		return
	}
	m.Data = kept
	for _, f := range m.Funcs {
		rewriteDataRegion(f.Body, rename)
	}
	for _, g := range m.Globals {
		rewriteDataRefs(g.Init, rename)
	}
}

func rewriteDataRegion(r Region, rename map[string]string) {
	if r == nil {
		return
	}
	switch r := r.(type) {
	case *Seq:
		for _, s := range r.Stmts {
			rewriteDataStmt(s, rename)
		}
	case *Block:
		rewriteDataRegion(r.Body, rename)
	case *Loop:
		rewriteDataRegion(r.Body, rename)
	case *If:
		rewriteDataRefs(r.Cond, rename)
		rewriteDataRegion(r.Then, rename)
		rewriteDataRegion(r.Else, rename)
	case *Switch:
		rewriteDataRefs(r.Tag, rename)
		for _, c := range r.Cases {
			rewriteDataRegion(c.Body, rename)
		}
		rewriteDataRegion(r.Default, rename)
	case *Try:
		rewriteDataRegion(r.Body, rename)
		rewriteDataRegion(r.Handler, rename)
	case *Dispatch:
		for _, arm := range r.Arms {
			rewriteDataRegion(arm, rename)
		}
	}
}

func rewriteDataStmt(s Stmt, rename map[string]string) {
	switch s := s.(type) {
	case *ExprStmt:
		rewriteDataRefs(s.X, rename)
	case *Assign:
		rewriteDataRefs(s.Rhs, rename)
	case *Return:
		for _, e := range s.Results {
			rewriteDataRefs(e, rename)
		}
	case *Br:
		rewriteDataRefs(s.Cond, rename)
		for _, e := range s.Args {
			rewriteDataRefs(e, rename)
		}
	case Region:
		rewriteDataRegion(s, rename)
	}
}

func rewriteDataRefs(e Expr, rename map[string]string) {
	if e == nil {
		return
	}
	in, ok := e.(*Instr)
	if !ok {
		return
	}
	if in.Op == OpArrayNewData && in.Data != "" {
		if to, ok := rename[in.Data]; ok {
			in.Data = to
		}
	}
	for _, a := range in.Args {
		rewriteDataRefs(a, rename)
	}
}
