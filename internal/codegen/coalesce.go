package codegen

import (
	"fmt"
	"sort"

	"github.com/achille-roussel/wasmgc-go/internal/ir"
	"github.com/achille-roussel/wasmgc-go/internal/wasm"
)

// coalesceLocals merges non-interfering non-param locals that share an exact
// Wasm value type onto fewer Wasm local slots.
//
// Soundness:
//   - Exact ValType match only (nullable vs non-nullable refs stay distinct).
//   - Temps (%N): live from def to last use; outer temps used inside a loop
//     stay live across that loop; try catch edges extend locals used in handlers.
//   - Vars: live from function entry unless every def is at nesting depth 0
//     (straight-line function body) and strictly dominates the first use — so a
//     def inside if/else cannot clear the zero-init requirement for a use after
//     the join. Vars that intersect a loop cover the whole loop (back-edge).
//
// Assignment is deterministic. Multiple IR names that share a slot are recorded
// in fe.localAliases so emit can fill localOf after assignGroupedLocals.
func (fe *funcEmitter) coalesceLocals(pending []pendingLocal) []pendingLocal {
	if len(pending) <= 1 || fe.fn.Body == nil {
		return pending
	}

	info := analyzeLocalLiveness(fe.fn.Body, pending)
	if len(info) == 0 {
		return pending
	}

	type group struct {
		vt   wasm.ValType
		idxs []int
	}
	var groups []group
	gOf := map[string]int{}
	vtKey := func(vt wasm.ValType) string {
		return fmt.Sprintf("%d:%d", vt.Kind(), vt.HeapCode())
	}
	for i, p := range pending {
		if _, ok := info[p.name]; !ok {
			continue
		}
		k := vtKey(p.vt)
		gi, ok := gOf[k]
		if !ok {
			gi = len(groups)
			gOf[k] = gi
			groups = append(groups, group{vt: p.vt})
		}
		groups[gi].idxs = append(groups[gi].idxs, i)
	}
	sort.SliceStable(groups, func(i, j int) bool {
		return vtKey(groups[i].vt) < vtKey(groups[j].vt)
	})

	fe.localAliases = map[string][]string{}
	assigned := make([]bool, len(pending))
	var out []pendingLocal

	for _, g := range groups {
		idxs := append([]int(nil), g.idxs...)
		sort.SliceStable(idxs, func(i, j int) bool {
			a, b := pending[idxs[i]], pending[idxs[j]]
			ia, ib := info[a.name], info[b.name]
			if ia.start != ib.start {
				return ia.start < ib.start
			}
			if ia.end != ib.end {
				return ia.end < ib.end
			}
			return a.name < b.name
		})

		type activeEnt struct {
			end  int
			slot int
		}
		type outSlot struct {
			rep   string
			names []string
			uses  int
			end   int
		}
		var outSlots []outSlot
		var active []activeEnt
		var free []int

		for _, pi := range idxs {
			p := pending[pi]
			lv := info[p.name]

			n := 0
			for _, a := range active {
				if a.end < lv.start {
					free = append(free, a.slot)
				} else {
					active[n] = a
					n++
				}
			}
			active = active[:n]
			sort.Ints(free)

			slot := -1
			if len(free) > 0 {
				slot = free[0]
				free = free[1:]
			}
			if slot < 0 {
				slot = len(outSlots)
				outSlots = append(outSlots, outSlot{rep: p.name})
			}
			s := &outSlots[slot]
			if s.rep == "" {
				s.rep = p.name
			}
			s.names = append(s.names, p.name)
			s.uses += p.uses
			if lv.end > s.end {
				s.end = lv.end
			}
			active = append(active, activeEnt{end: lv.end, slot: slot})
			assigned[pi] = true
		}

		order := make([]int, len(outSlots))
		for i := range order {
			order[i] = i
		}
		sort.SliceStable(order, func(i, j int) bool {
			return outSlots[order[i]].rep < outSlots[order[j]].rep
		})
		for _, si := range order {
			s := outSlots[si]
			sort.Strings(s.names)
			rep := s.names[0]
			out = append(out, pendingLocal{name: rep, vt: g.vt, uses: s.uses})
			if aliases := s.names[1:]; len(aliases) > 0 {
				fe.localAliases[rep] = append([]string(nil), aliases...)
			}
		}
	}

	var unused []pendingLocal
	for i, p := range pending {
		if !assigned[i] {
			unused = append(unused, p)
		}
	}
	sort.SliceStable(unused, func(i, j int) bool {
		return unused[i].name < unused[j].name
	})
	out = append(out, unused...)
	return out
}

func (fe *funcEmitter) applyLocalAliases() {
	for rep, aliases := range fe.localAliases {
		idx, ok := fe.localOf[rep]
		if !ok {
			continue
		}
		for _, a := range aliases {
			fe.localOf[a] = idx
		}
	}
}

type liveInterval struct {
	start, end int
	isTemp     bool
	defs       []int
	uses       []int
	// defDepths records control-nesting depth of each def (parallel to defs).
	defDepths []int
}

func analyzeLocalLiveness(body ir.Region, pending []pendingLocal) map[string]*liveInterval {
	want := map[string]*liveInterval{}
	for _, p := range pending {
		want[p.name] = &liveInterval{
			start:  -1,
			end:    -1,
			isTemp: len(p.name) > 0 && p.name[0] == '%',
		}
	}

	var loops [][2]int
	var tries []trySpan
	pos := 0
	depth := 0 // 0 = straight-line function body; >0 inside if/loop/switch/try/…

	var walkExpr func(ir.Expr)
	var walkStmt func(ir.Stmt)
	var walkRegion func(ir.Region)

	mention := func(name string, isDef bool) {
		lv, ok := want[name]
		if !ok || name == "" {
			return
		}
		if lv.start < 0 || pos < lv.start {
			lv.start = pos
		}
		if pos > lv.end {
			lv.end = pos
		}
		if isDef {
			lv.defs = append(lv.defs, pos)
			lv.defDepths = append(lv.defDepths, depth)
		} else {
			lv.uses = append(lv.uses, pos)
		}
	}

	walkExpr = func(e ir.Expr) {
		if e == nil {
			return
		}
		switch e := e.(type) {
		case *ir.Name:
			mention(e.String(), false)
		case *ir.Instr:
			for _, a := range e.Args {
				walkExpr(a)
			}
		case *ir.Const:
		}
	}

	walkStmt = func(s ir.Stmt) {
		switch s := s.(type) {
		case ir.Region:
			walkRegion(s)
		case *ir.Assign:
			walkExpr(s.Rhs)
			for _, d := range s.Lhs {
				mention(d.String(), true)
			}
			pos++
		case *ir.ExprStmt:
			walkExpr(s.X)
			pos++
		case *ir.Return:
			for _, e := range s.Results {
				walkExpr(e)
			}
			pos++
		case *ir.Br:
			walkExpr(s.Cond)
			for _, e := range s.Args {
				walkExpr(e)
			}
			pos++
		case *ir.VarDef:
			pos++
		case *ir.Unreachable:
			pos++
		default:
			pos++
		}
	}

	walkRegion = func(r ir.Region) {
		if r == nil {
			return
		}
		switch r := r.(type) {
		case *ir.Seq:
			for _, s := range r.Stmts {
				walkStmt(s)
			}
		case *ir.Block:
			// Wasm block is not a join for Go definite-assignment; keep depth.
			walkRegion(r.Body)
		case *ir.Loop:
			start := pos
			pos++
			depth++
			walkRegion(r.Body)
			depth--
			end := pos
			pos++
			loops = append(loops, [2]int{start, end})
		case *ir.If:
			walkExpr(r.Cond)
			pos++
			depth++
			walkRegion(r.Then)
			if r.Else != nil {
				walkRegion(r.Else)
			}
			depth--
		case *ir.Switch:
			walkExpr(r.Tag)
			pos++
			depth++
			for _, c := range r.Cases {
				walkRegion(c.Body)
			}
			if r.Default != nil {
				walkRegion(r.Default)
			}
			depth--
		case *ir.Try:
			bodyStart := pos
			pos++
			depth++
			walkRegion(r.Body)
			bodyEnd := pos
			pos++
			handlerStart := pos
			for _, p := range r.Params {
				if p != nil {
					mention(p.Name, true)
				}
			}
			pos++
			walkRegion(r.Handler)
			depth--
			handlerEnd := pos
			pos++
			tries = append(tries, trySpan{
				bodyStart: bodyStart, bodyEnd: bodyEnd,
				handlerStart: handlerStart, handlerEnd: handlerEnd,
			})
		case *ir.Dispatch:
			start := pos
			pos++
			depth++
			if r.State != nil {
				mention(r.State.Name, false)
			}
			for _, a := range r.Arms {
				if a != nil {
					walkRegion(a)
				}
			}
			depth--
			end := pos
			pos++
			loops = append(loops, [2]int{start, end})
		}
	}

	walkRegion(body)

	for name, lv := range want {
		if lv.start < 0 {
			delete(want, name)
		}
	}

	// Zero-init / non-dominating defs: mutable vars live from entry unless
	// every def is at depth 0 and the first def strictly precedes the first use.
	for _, lv := range want {
		if lv.isTemp {
			continue
		}
		firstDef := -1
		allDefsTopLevel := len(lv.defs) > 0
		for i, d := range lv.defs {
			if firstDef < 0 || d < firstDef {
				firstDef = d
			}
			if lv.defDepths[i] != 0 {
				allDefsTopLevel = false
			}
		}
		firstUse := -1
		for _, u := range lv.uses {
			if firstUse < 0 || u < firstUse {
				firstUse = u
			}
		}
		dominated := allDefsTopLevel && firstDef >= 0 && firstUse >= 0 && firstDef < firstUse
		if !dominated {
			lv.start = 0
		}
	}

	// Loop back-edges.
	for _, lr := range loops {
		L, R := lr[0], lr[1]
		for _, lv := range want {
			if lv.end < L || lv.start > R {
				continue
			}
			if lv.isTemp {
				if lv.start < L && lv.end >= L {
					if R > lv.end {
						lv.end = R
					}
				}
				continue
			}
			if L < lv.start {
				lv.start = L
			}
			if R > lv.end {
				lv.end = R
			}
		}
	}

	// try_table catch edges.
	for _, t := range tries {
		for _, lv := range want {
			hasHandlerUse := false
			for _, u := range lv.uses {
				if u >= t.handlerStart && u <= t.handlerEnd {
					hasHandlerUse = true
					break
				}
			}
			if !hasHandlerUse {
				continue
			}
			if lv.start <= t.bodyEnd {
				if t.bodyStart < lv.start {
					lv.start = t.bodyStart
				}
				if t.handlerEnd > lv.end {
					lv.end = t.handlerEnd
				}
			}
		}
	}

	return want
}

type trySpan struct {
	bodyStart, bodyEnd       int
	handlerStart, handlerEnd int
}

func collectTryParams(r ir.Region, fn func(*ir.Var)) {
	if r == nil {
		return
	}
	var walkRegion func(ir.Region)
	walkRegion = func(r ir.Region) {
		switch r := r.(type) {
		case *ir.Seq:
			for _, s := range r.Stmts {
				if rr, ok := s.(ir.Region); ok {
					walkRegion(rr)
				}
			}
		case *ir.Block:
			walkRegion(r.Body)
		case *ir.Loop:
			walkRegion(r.Body)
		case *ir.If:
			walkRegion(r.Then)
			if r.Else != nil {
				walkRegion(r.Else)
			}
		case *ir.Switch:
			for _, c := range r.Cases {
				walkRegion(c.Body)
			}
			if r.Default != nil {
				walkRegion(r.Default)
			}
		case *ir.Try:
			for _, p := range r.Params {
				if p != nil {
					fn(p)
				}
			}
			walkRegion(r.Body)
			walkRegion(r.Handler)
		case *ir.Dispatch:
			for _, a := range r.Arms {
				if a != nil {
					walkRegion(a)
				}
			}
		}
	}
	walkRegion(r)
}
