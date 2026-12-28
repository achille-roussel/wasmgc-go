package escape

import (
	"fmt"

	"github.com/achille-roussel/wasmgc-go/internal/ir"
)

// Analyze rewrites non-escaping addresses to struct.get/set (or local
// loads/stores) and leaves escaping addr/deref/store for RuntimeOps.
func Analyze(mod *ir.Module) error {
	if mod == nil {
		return fmt.Errorf("escape.Analyze: nil module")
	}
	for _, f := range mod.Funcs {
		if f.Body == nil {
			continue
		}
		if err := analyzeFunc(f); err != nil {
			return err
		}
	}
	return nil
}

type addrInfo struct {
	instr   *ir.Instr
	name    string // temp or var holding the pointer
	escapes bool
}

func analyzeFunc(f *ir.Func) error {
	addrs := map[string]*addrInfo{}
	collectAddrs(f.Body, addrs)
	markEscaping(f.Body, addrs)
	body, err := rewriteRegion(f.Body, addrs)
	if err != nil {
		return err
	}
	f.Body = body
	return nil
}

func collectAddrs(r ir.Region, addrs map[string]*addrInfo) {
	// Track if/switch nesting so p=&y inside `if` is not treated as a
	// straight-line addr that *p outside the if can load through (issue8048:
	// var x; if b { x=&y[0] }; println(*x) must keep the fat ptr + nil check).
	// Loops are excluded: &local inside for must still rewrite when non-escaping.
	var condDepth int
	walkStmtsDepth(r, &condDepth, func(s ir.Stmt, inCond bool) {
		as, ok := s.(*ir.Assign)
		if !ok || len(as.Lhs) != 1 {
			return
		}
		in, ok := as.Rhs.(*ir.Instr)
		if !ok || in.Op != ir.OpAddr {
			return
		}
		name := as.Lhs[0].Name
		if as.Lhs[0].Temp != nil {
			name = as.Lhs[0].Temp.Name
		} else if as.Lhs[0].Var != nil {
			name = as.Lhs[0].Var.Name
		}
		// Reassigned pointer (p=&x; if c { p=&y }; *p=1): cannot rewrite
		// *p through a single static addr (issue81863). Keep dynamic fat ptrs.
		if prev, ok := addrs[name]; ok && prev.instr != in {
			prev.escapes = true
			in.I32 = 1
			return
		}
		info := &addrInfo{instr: in, name: name}
		if inCond {
			info.escapes = true
			in.I32 = 1
		}
		addrs[name] = info
	})
}

func markEscaping(r ir.Region, addrs map[string]*addrInfo) {
	escapeName := func(e ir.Expr) {
		switch e := e.(type) {
		case *ir.Name:
			if info, ok := addrs[e.String()]; ok {
				info.escapes = true
			}
		case *ir.Instr:
			if e.Op == ir.OpAddr {
				e.I32 = 1
			}
		}
	}
	walkStmts(r, func(s ir.Stmt) {
		switch s := s.(type) {
		case *ir.Assign:
			// Copy of pointer to another name: if RHS is addr-holder, LHS becomes holder too
			// or marks escape if assigned in a way that leaves — treat copy to var as alias.
			lhs := s.Lhs[0].Name
			if s.Lhs[0].Var != nil {
				lhs = s.Lhs[0].Var.Name
			}
			if s.Lhs[0].Temp != nil {
				lhs = s.Lhs[0].Temp.Name
			}
			if n, ok := s.Rhs.(*ir.Name); ok {
				if info, ok := addrs[n.String()]; ok {
					// A plain copy of a fat-pointer temp/var needs the
					// materialization to remain — otherwise rewrite drops
					// `%0 = addr` while leaving `pos = %0` (go/token.locate:
					// pos, x := &t.root, t.root then pos = &x.left in a loop).
					info.escapes = true
					if prev, exists := addrs[lhs]; exists && prev != info {
						prev.escapes = true
					}
					addrs[lhs] = info
				}
			}
			// Map/iface boxing: val temp = iface.make(mvp) then map.set(..., val).
			// Alias the boxed pointer so a later store of the iface temp still
			// materializes mvp's OpAddr (map literal `{"k": mvp}`).
			if in, ok := s.Rhs.(*ir.Instr); ok && in.Op == ir.OpIfaceMake {
				for _, a := range in.Args {
					if n, ok := a.(*ir.Name); ok {
						if info, ok := addrs[n.String()]; ok {
							info.escapes = true
							addrs[lhs] = info
						}
					}
				}
			}
			markUses(s.Rhs, addrs, false) // assigning addr to local does not escape by itself
		case *ir.ExprStmt:
			if in, ok := s.X.(*ir.Instr); ok {
				switch in.Op {
				case ir.OpStore:
					if len(in.Args) > 0 {
						markUses(in.Args[0], addrs, false)
					}
					if len(in.Args) > 1 {
						markUses(in.Args[1], addrs, true) // stored value escapes if it's a pointer
						escapeName(in.Args[1])
					}
				case ir.OpMapSet, ir.OpSliceSet, ir.OpArraySet:
					// Storing a pointer into a map/slice/array escapes it.
					// map literal `{"k": mvp}` lowers to map.set after boxing mvp.
					if len(in.Args) > 0 {
						markUses(in.Args[0], addrs, false)
					}
					for i := 1; i < len(in.Args); i++ {
						markUses(in.Args[i], addrs, true)
						escapeName(in.Args[i])
					}
				case ir.OpGlobalSet:
					for _, a := range in.Args {
						escapeName(a)
						markUses(a, addrs, true)
					}
				case ir.OpCall, ir.OpCallRef:
					for _, a := range in.Args {
						escapeName(a)
						markUses(a, addrs, true)
					}
				default:
					markUses(in, addrs, false)
				}
			}
		case *ir.Return:
			for _, e := range s.Results {
				escapeName(e)
				markUses(e, addrs, true)
			}
		case *ir.Br:
			if s.Cond != nil {
				markUses(s.Cond, addrs, false)
			}
		case *ir.If:
			markUses(s.Cond, addrs, false)
		}
	})
}

func markUses(e ir.Expr, addrs map[string]*addrInfo, escapeContext bool) {
	if e == nil {
		return
	}
	switch e := e.(type) {
	case *ir.Name:
		if escapeContext {
			if info, ok := addrs[e.String()]; ok {
				info.escapes = true
			}
		}
	case *ir.Instr:
		switch e.Op {
		case ir.OpDeref:
			if len(e.Args) > 0 {
				markUses(e.Args[0], addrs, false)
			}
		case ir.OpStore:
			if len(e.Args) > 0 {
				markUses(e.Args[0], addrs, false)
			}
			if len(e.Args) > 1 {
				markUses(e.Args[1], addrs, escapeContext)
			}
		case ir.OpAddr:
			for _, a := range e.Args {
				markUses(a, addrs, false)
			}
			if escapeContext {
				e.I32 = 1
			}
		case ir.OpCall, ir.OpCallRef, ir.OpGlobalSet:
			for _, a := range e.Args {
				markUses(a, addrs, true)
			}
		case ir.OpLiteral, ir.OpStructNew, ir.OpArrayNewFixed, ir.OpIfaceMake, ir.OpMapSet, ir.OpSliceSet, ir.OpArraySet:
			// Storing a pointer into a composite / iface / map / slice / array
			// escapes it. Without this, `xp := &x; s := T{P: xp}` or
			// `m := map[string]*int{"k": mvp}` drops the addr materialization
			// and leaves the stored pointer nil.
			for _, a := range e.Args {
				markUses(a, addrs, true)
			}
		case ir.OpRefIsNull, ir.OpRefEq, ir.OpRefCast, ir.OpStructGet, ir.OpStructSet:
			// Fat-pointer value uses (null check, base/index inspect) need the
			// addr materialized — not the load/store-through rewrite.
			for _, a := range e.Args {
				markUses(a, addrs, true)
			}
		default:
			for _, a := range e.Args {
				markUses(a, addrs, escapeContext)
			}
		}
	}
}

func rewriteRegion(r ir.Region, addrs map[string]*addrInfo) (ir.Region, error) {
	switch r := r.(type) {
	case *ir.Seq:
		var out []ir.Stmt
		for _, s := range r.Stmts {
			ss, err := rewriteStmt(s, addrs)
			if err != nil {
				return nil, err
			}
			out = append(out, ss...)
		}
		return &ir.Seq{Stmts: out, Pos: r.Pos}, nil
	case *ir.Block:
		body, err := rewriteRegion(r.Body, addrs)
		if err != nil {
			return nil, err
		}
		rr := *r
		rr.Body = body
		return &rr, nil
	case *ir.Loop:
		body, err := rewriteRegion(r.Body, addrs)
		if err != nil {
			return nil, err
		}
		rr := *r
		rr.Body = body
		return &rr, nil
	case *ir.If:
		then, err := rewriteRegion(r.Then, addrs)
		if err != nil {
			return nil, err
		}
		var elseR ir.Region
		if r.Else != nil {
			elseR, err = rewriteRegion(r.Else, addrs)
			if err != nil {
				return nil, err
			}
		}
		cond, err := rewriteExpr(r.Cond, addrs)
		if err != nil {
			return nil, err
		}
		return &ir.If{Cond: cond, Then: then, Else: elseR, Pos: r.Pos}, nil
	case *ir.Switch:
		rr := *r
		tag, err := rewriteExpr(r.Tag, addrs)
		if err != nil {
			return nil, err
		}
		rr.Tag = tag
		rr.Cases = append([]ir.Case(nil), r.Cases...)
		for i, c := range rr.Cases {
			body, err := rewriteRegion(c.Body, addrs)
			if err != nil {
				return nil, err
			}
			rr.Cases[i].Body = body
		}
		if r.Default != nil {
			d, err := rewriteRegion(r.Default, addrs)
			if err != nil {
				return nil, err
			}
			rr.Default = d
		}
		return &rr, nil
	default:
		return r, nil
	}
}

func rewriteStmt(s ir.Stmt, addrs map[string]*addrInfo) ([]ir.Stmt, error) {
	switch s := s.(type) {
	case ir.Region:
		r, err := rewriteRegion(s, addrs)
		if err != nil {
			return nil, err
		}
		return []ir.Stmt{r}, nil
	case *ir.Assign:
		if in, ok := s.Rhs.(*ir.Instr); ok && in.Op == ir.OpAddr {
			name := s.Lhs[0].Name
			if s.Lhs[0].Temp != nil {
				name = s.Lhs[0].Temp.Name
			} else if s.Lhs[0].Var != nil {
				name = s.Lhs[0].Var.Name
			}
			if info, ok := addrs[name]; ok && !info.escapes {
				return nil, nil // drop non-escaping addr materialization
			}
		}
		rhs, err := rewriteExpr(s.Rhs, addrs)
		if err != nil {
			return nil, err
		}
		s.Rhs = rhs
		return []ir.Stmt{s}, nil
	case *ir.ExprStmt:
		if in, ok := s.X.(*ir.Instr); ok && in.Op == ir.OpStore {
			return rewriteStore(in, addrs)
		}
		x, err := rewriteExpr(s.X, addrs)
		if err != nil {
			return nil, err
		}
		s.X = x
		return []ir.Stmt{s}, nil
	case *ir.Return:
		for i, e := range s.Results {
			ex, err := rewriteExpr(e, addrs)
			if err != nil {
				return nil, err
			}
			s.Results[i] = ex
		}
		return []ir.Stmt{s}, nil
	case *ir.Br:
		if s.Cond != nil {
			c, err := rewriteExpr(s.Cond, addrs)
			if err != nil {
				return nil, err
			}
			s.Cond = c
		}
		return []ir.Stmt{s}, nil
	default:
		return []ir.Stmt{s}, nil
	}
}

func rewriteStore(in *ir.Instr, addrs map[string]*addrInfo) ([]ir.Stmt, error) {
	if len(in.Args) < 2 {
		return []ir.Stmt{&ir.ExprStmt{X: in}}, nil
	}
	ptr, val := in.Args[0], in.Args[1]
	val2, err := rewriteExpr(val, addrs)
	if err != nil {
		return nil, err
	}
	if addr, ok := nonEscapingAddr(ptr, addrs); ok {
		out := storeThrough(addr, val2)
		for _, st := range out {
			if es, ok := st.(*ir.ExprStmt); ok {
				if x, ok := es.X.(*ir.Instr); ok && x.Op == ir.OpStore {
					x.Pos = in.Pos
				}
			}
		}
		return out, nil
	}
	ptr2, err := rewriteExpr(ptr, addrs)
	if err != nil {
		return nil, err
	}
	return []ir.Stmt{&ir.ExprStmt{X: &ir.Instr{Op: ir.OpStore, Args: []ir.Expr{ptr2, val2}, Pos: in.Pos}}}, nil
}

func rewriteExpr(e ir.Expr, addrs map[string]*addrInfo) (ir.Expr, error) {
	if e == nil {
		return nil, nil
	}
	in, ok := e.(*ir.Instr)
	if !ok {
		return e, nil
	}
	if in.Op == ir.OpDeref && len(in.Args) > 0 {
		if addr, ok := nonEscapingAddr(in.Args[0], addrs); ok {
			out := loadThrough(addr, in.Type)
			if d, ok := out.(*ir.Instr); ok && d.Op == ir.OpDeref && d.Pos.Line <= 0 {
				d.Pos = in.Pos
			}
			return out, nil
		}
	}
	// Nested: call runtime.printint(deref p) — rewrite args
	for i, a := range in.Args {
		ex, err := rewriteExpr(a, addrs)
		if err != nil {
			return nil, err
		}
		in.Args[i] = ex
	}
	return in, nil
}

func nonEscapingAddr(ptr ir.Expr, addrs map[string]*addrInfo) (*ir.Instr, bool) {
	if addr, ok := ptr.(*ir.Instr); ok && addr.Op == ir.OpAddr && addr.I32 == 0 {
		return addr, true
	}
	if n, ok := ptr.(*ir.Name); ok {
		if info, ok := addrs[n.String()]; ok && !info.escapes {
			return info.instr, true
		}
	}
	return nil, false
}

func loadThrough(addr *ir.Instr, resultTy ir.Type) ir.Expr {
	if addr.Field != "" && addr.Field != "elem" {
		return &ir.Instr{
			Op:    ir.OpStructGet,
			Type:  structTypeForFieldAddr(addr),
			Field: addr.Field,
			Args:  []ir.Expr{addr.Args[0]},
		}
	}
	if addr.Field == "" && len(addr.Args) == 1 {
		return addr.Args[0]
	}
	return &ir.Instr{Op: ir.OpDeref, Args: []ir.Expr{addr}, Type: resultTy}
}

func storeThrough(addr *ir.Instr, val ir.Expr) []ir.Stmt {
	if addr.Field != "" && addr.Field != "elem" {
		return []ir.Stmt{&ir.ExprStmt{X: &ir.Instr{
			Op:    ir.OpStructSet,
			Type:  structTypeForFieldAddr(addr),
			Field: addr.Field,
			Args:  []ir.Expr{addr.Args[0], val},
		}}}
	}
	if addr.Field == "" && len(addr.Args) == 1 {
		if n, ok := addr.Args[0].(*ir.Name); ok {
			return []ir.Stmt{&ir.Assign{
				Lhs: []ir.Dest{{Var: n.Var, Temp: n.Temp, Name: n.String()}},
				Rhs: val,
			}}
		}
	}
	return []ir.Stmt{&ir.ExprStmt{X: &ir.Instr{Op: ir.OpStore, Args: []ir.Expr{addr, val}}}}
}

// structTypeForFieldAddr returns the struct type that owns addr.Field.
// Prefer Addr.Str (set by lower for promoted/embedded fields). Falling back
// to Args[0].Type is wrong when Args[0] is struct.get of an embed: that
// Type names the outer struct, not the embedded field's type.
func structTypeForFieldAddr(addr *ir.Instr) ir.Type {
	if addr.Str != "" && addr.Str != "elem" {
		return &ir.Ref{Named: addr.Str}
	}
	return structTypeOfBase(addr.Args[0])
}

func structTypeOfBase(base ir.Expr) ir.Type {
	switch b := base.(type) {
	case *ir.Name:
		if b.Var != nil && b.Var.Typ != nil {
			return b.Var.Typ
		}
		if b.Temp != nil && b.Temp.Typ != nil {
			return b.Temp.Typ
		}
	case *ir.Instr:
		if b.Type != nil {
			return b.Type
		}
	}
	return &ir.Ref{Named: "$go.object"}
}

func walkStmts(r ir.Region, fn func(ir.Stmt)) {
	var depth int
	walkStmtsDepth(r, &depth, func(s ir.Stmt, _ bool) { fn(s) })
}

func walkStmtsDepth(r ir.Region, condDepth *int, fn func(s ir.Stmt, inCond bool)) {
	if r == nil {
		return
	}
	var walkR func(ir.Region)
	walkR = func(r ir.Region) {
		switch r := r.(type) {
		case *ir.Seq:
			for _, s := range r.Stmts {
				fn(s, *condDepth > 0)
				if sub, ok := s.(ir.Region); ok {
					walkR(sub)
				}
			}
		case *ir.Block:
			walkR(r.Body)
		case *ir.Loop:
			// Loops are not conditional value-flow: &h inside a for-loop must
			// still rewrite to a local assign when it does not escape (sieve2 /
			// container/heap Push through *PeekChHeap). Only if/switch nest.
			walkR(r.Body)
		case *ir.If:
			*condDepth++
			walkR(r.Then)
			if r.Else != nil {
				walkR(r.Else)
			}
			*condDepth--
		case *ir.Switch:
			*condDepth++
			for _, c := range r.Cases {
				walkR(c.Body)
			}
			if r.Default != nil {
				walkR(r.Default)
			}
			*condDepth--
		case *ir.Try:
			// EH wrapper around the same Go stmts — not a value-flow branch.
			walkR(r.Body)
			walkR(r.Handler)
		}
	}
	walkR(r)
}
