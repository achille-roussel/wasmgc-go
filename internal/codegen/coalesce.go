package codegen

import (
	"fmt"
	"sort"

	"github.com/achille-roussel/wasmgc-go/internal/ir"
	"github.com/achille-roussel/wasmgc-go/internal/wasm"
)

// coalescePendingLocals merges non-interfering locals of the same Wasm value type.
// It returns one pendingLocal per physical slot (uses summed) and aliases maps
// every merged name to its slot representative (lexicographically smallest name).
func coalescePendingLocals(body ir.Region, pending []pendingLocal, paramNames []string) ([]pendingLocal, map[string]string) {
	alias := identityAlias(pending)
	if len(pending) <= 1 || body == nil {
		return pending, alias
	}
	tracked := make(map[string]bool, len(pending))
	info := make(map[string]pendingLocal, len(pending))
	for _, p := range pending {
		tracked[p.name] = true
		info[p.name] = p
	}

	a := newlocalAnalyzer(tracked)
	for _, name := range paramNames {
		a.noteParamDef(name)
	}
	a.analyze(body)

	color := a.greedyColor(info)
	leaderByGroup := map[string]string{}
	slots := map[string]*pendingLocal{}
	for _, p := range pending {
		gk := colorGroupKey(p.vt, color[p.name])
		leader := leaderByGroup[gk]
		if leader == "" || p.name < leader {
			leader = p.name
			leaderByGroup[gk] = leader
		}
		alias[p.name] = leader
		slot := slots[leader]
		if slot == nil {
			cp := p
			slot = &cp
			slots[leader] = slot
		} else {
			slot.uses += p.uses
		}
	}

	leaders := make([]string, 0, len(slots))
	for name := range slots {
		leaders = append(leaders, name)
	}
	sort.Strings(leaders)
	out := make([]pendingLocal, len(leaders))
	for i, name := range leaders {
		out[i] = *slots[name]
	}
	return out, alias
}

func identityAlias(pending []pendingLocal) map[string]string {
	m := make(map[string]string, len(pending))
	for _, p := range pending {
		m[p.name] = p.name
	}
	return m
}

func colorGroupKey(vt wasm.ValType, color int) string {
	return fmt.Sprintf("%d:%d#%d", vt.Kind(), vt.HeapCode(), color)
}

func isNonNullableRef(vt wasm.ValType) bool {
	return vt.Kind() == wasm.TypeRef
}

type localAnalyzer struct {
	tracked map[string]bool

	interfere map[string]map[string]bool
	hasDef    map[string]bool
}

func newlocalAnalyzer(tracked map[string]bool) *localAnalyzer {
	return &localAnalyzer{
		tracked:   tracked,
		interfere: map[string]map[string]bool{},
		hasDef:    map[string]bool{},
	}
}

func (a *localAnalyzer) noteParamDef(name string) {
	if a.tracked[name] {
		a.hasDef[name] = true
	}
}

func (a *localAnalyzer) analyze(body ir.Region) {
	a.forwardWalkRegion(body, func(s ir.Stmt) {
		switch s := s.(type) {
		case *ir.Assign:
			a.walkExpr(s.Rhs, func(n string) {})
			for _, d := range s.Lhs {
				name := d.String()
				if a.tracked[name] {
					a.hasDef[name] = true
				}
			}
		}
	})
	_ = a.liveInRegion(body, nil)
}

func (a *localAnalyzer) addInterference(live map[string]bool) {
	if len(live) == 0 {
		return
	}
	names := make([]string, 0, len(live))
	for n := range live {
		if a.tracked[n] {
			names = append(names, n)
		}
	}
	if len(names) < 2 {
		return
	}
	sort.Strings(names)
	for i := 0; i < len(names); i++ {
		for j := i + 1; j < len(names); j++ {
			a.setInterfere(names[i], names[j])
		}
	}
}

func (a *localAnalyzer) setInterfere(x, y string) {
	if x == y {
		return
	}
	if a.interfere[x] == nil {
		a.interfere[x] = map[string]bool{}
	}
	if a.interfere[y] == nil {
		a.interfere[y] = map[string]bool{}
	}
	a.interfere[x][y] = true
	a.interfere[y][x] = true
}

func (a *localAnalyzer) interferes(x, y string) bool {
	if x == y {
		return false
	}
	return a.interfere[x][y]
}

func (a *localAnalyzer) walkExpr(e ir.Expr, fn func(string)) {
	if e == nil {
		return
	}
	switch e := e.(type) {
	case *ir.Name:
		fn(e.String())
	case *ir.Instr:
		for _, arg := range e.Args {
			a.walkExpr(arg, fn)
		}
	}
}

func (a *localAnalyzer) copyLive(src map[string]bool) map[string]bool {
	if len(src) == 0 {
		return nil
	}
	dst := make(map[string]bool, len(src))
	for k, v := range src {
		if v {
			dst[k] = true
		}
	}
	return dst
}

func (a *localAnalyzer) unionLive(aSet, bSet map[string]bool) map[string]bool {
	if len(aSet) == 0 {
		return a.copyLive(bSet)
	}
	if len(bSet) == 0 {
		return a.copyLive(aSet)
	}
	out := a.copyLive(aSet)
	for k := range bSet {
		out[k] = true
	}
	return out
}

func (a *localAnalyzer) intersectLive(x, y map[string]bool) map[string]bool {
	if len(x) == 0 || len(y) == 0 {
		return nil
	}
	out := map[string]bool{}
	for k := range x {
		if y[k] {
			out[k] = true
		}
	}
	return out
}

func (a *localAnalyzer) liveInRegion(r ir.Region, liveOut map[string]bool) map[string]bool {
	if r == nil {
		return a.copyLive(liveOut)
	}
	switch r := r.(type) {
	case *ir.Seq:
		live := a.copyLive(liveOut)
		for i := len(r.Stmts) - 1; i >= 0; i-- {
			live = a.liveInStmt(r.Stmts[i], live)
		}
		return live
	case *ir.Block:
		return a.liveInRegion(r.Body, liveOut)
	case *ir.Loop:
		return a.liveInLoop(r, liveOut)
	case *ir.If:
		thenIn := a.liveInRegion(r.Then, liveOut)
		var elseIn map[string]bool
		if r.Else != nil {
			elseIn = a.liveInRegion(r.Else, liveOut)
		} else {
			elseIn = a.copyLive(liveOut)
		}
		condUses := map[string]bool{}
		a.walkExpr(r.Cond, func(n string) {
			if a.tracked[n] {
				condUses[n] = true
			}
		})
		return a.unionLive(condUses, a.unionLive(thenIn, elseIn))
	case *ir.Switch:
		merged := a.copyLive(liveOut)
		for i := range r.Cases {
			merged = a.unionLive(merged, a.liveInRegion(r.Cases[i].Body, liveOut))
		}
		if r.Default != nil {
			merged = a.unionLive(merged, a.liveInRegion(r.Default, liveOut))
		}
		tagUses := map[string]bool{}
		a.walkExpr(r.Tag, func(n string) {
			if a.tracked[n] {
				tagUses[n] = true
			}
		})
		return a.unionLive(tagUses, merged)
	case *ir.Try:
		handlerIn := a.liveInRegion(r.Handler, liveOut)
		for _, p := range r.Params {
			if a.tracked[p.Name] {
				handlerIn[p.Name] = true
			}
		}
		bodyOut := a.unionLive(liveOut, handlerIn)
		return a.liveInRegion(r.Body, bodyOut)
	case *ir.Dispatch:
		return a.liveInDispatch(r, liveOut)
	default:
		return a.copyLive(liveOut)
	}
}

func (a *localAnalyzer) liveInStmt(s ir.Stmt, liveAfter map[string]bool) map[string]bool {
	a.addInterference(liveAfter)
	switch s := s.(type) {
	case ir.Region:
		return a.liveInRegion(s, liveAfter)
	case *ir.Assign:
		uses := map[string]bool{}
		a.walkExpr(s.Rhs, func(n string) {
			if a.tracked[n] {
				uses[n] = true
			}
		})
		live := a.unionLive(uses, liveAfter)
		for _, d := range s.Lhs {
			delete(live, d.String())
		}
		a.addInterference(live)
		return live
	case *ir.ExprStmt:
		uses := map[string]bool{}
		a.walkExpr(s.X, func(n string) {
			if a.tracked[n] {
				uses[n] = true
			}
		})
		return a.unionLive(uses, liveAfter)
	case *ir.Return:
		uses := map[string]bool{}
		for _, e := range s.Results {
			a.walkExpr(e, func(n string) {
				if a.tracked[n] {
					uses[n] = true
				}
			})
		}
		return uses
	case *ir.Br:
		uses := map[string]bool{}
		a.walkExpr(s.Cond, func(n string) {
			if a.tracked[n] {
				uses[n] = true
			}
		})
		for _, e := range s.Args {
			a.walkExpr(e, func(n string) {
				if a.tracked[n] {
					uses[n] = true
				}
			})
		}
		return uses
	case *ir.VarDef:
		return a.copyLive(liveAfter)
	case *ir.Unreachable:
		return nil
	default:
		return a.copyLive(liveAfter)
	}
}

func (a *localAnalyzer) liveInLoop(r *ir.Loop, liveOut map[string]bool) map[string]bool {
	bodyOut := a.copyLive(liveOut)
	var bodyIn map[string]bool
	for i := 0; i < 16; i++ {
		bodyIn = a.liveInRegion(r.Body, bodyOut)
		newOut := a.unionLive(liveOut, bodyIn)
		if liveEqual(newOut, bodyOut) {
			bodyOut = newOut
			break
		}
		bodyOut = newOut
	}
	carried := a.intersectLive(bodyIn, bodyOut)
	a.widenLoopBody(r.Body, carried)
	return bodyIn
}

func (a *localAnalyzer) liveInDispatch(r *ir.Dispatch, liveOut map[string]bool) map[string]bool {
	bodyOut := a.copyLive(liveOut)
	var in map[string]bool
	for i := 0; i < 16; i++ {
		in = a.liveInDispatchArms(r, bodyOut)
		if r.State != nil && a.tracked[r.State.Name] {
			in[r.State.Name] = true
		}
		newOut := a.unionLive(liveOut, in)
		if liveEqual(in, bodyOut) {
			break
		}
		bodyOut = newOut
	}
	return in
}

func (a *localAnalyzer) liveInDispatchArms(r *ir.Dispatch, liveOut map[string]bool) map[string]bool {
	merged := map[string]bool{}
	for i := range r.Arms {
		if r.Arms[i] == nil {
			continue
		}
		merged = a.unionLive(merged, a.liveInRegion(r.Arms[i], liveOut))
	}
	return merged
}

func (a *localAnalyzer) widenLoopBody(r ir.Region, carried map[string]bool) {
	if len(carried) == 0 || r == nil {
		return
	}
	switch r := r.(type) {
	case *ir.Seq:
		for _, s := range r.Stmts {
			a.widenLoopStmt(s, carried)
		}
	case *ir.Block:
		a.widenLoopBody(r.Body, carried)
	case *ir.If:
		a.widenLoopBody(r.Then, carried)
		if r.Else != nil {
			a.widenLoopBody(r.Else, carried)
		}
	case *ir.Loop:
		a.widenLoopBody(r.Body, carried)
	case *ir.Switch:
		for i := range r.Cases {
			a.widenLoopBody(r.Cases[i].Body, carried)
		}
		if r.Default != nil {
			a.widenLoopBody(r.Default, carried)
		}
	case *ir.Try:
		a.widenLoopBody(r.Body, carried)
		a.widenLoopBody(r.Handler, carried)
	case *ir.Dispatch:
		for i := range r.Arms {
			if r.Arms[i] != nil {
				a.widenLoopBody(r.Arms[i], carried)
			}
		}
	}
}

func (a *localAnalyzer) widenLoopStmt(s ir.Stmt, carried map[string]bool) {
	a.addInterference(carried)
	switch s := s.(type) {
	case ir.Region:
		a.widenLoopBody(s, carried)
	case *ir.Assign:
		live := a.copyLive(carried)
		a.walkExpr(s.Rhs, func(n string) {
			if a.tracked[n] {
				live[n] = true
			}
		})
		a.addInterference(live)
	default:
		a.addInterference(carried)
	}
}

func liveEqual(aSet, b map[string]bool) bool {
	if len(aSet) != len(b) {
		return false
	}
	for k := range aSet {
		if aSet[k] != b[k] {
			return false
		}
	}
	return true
}

func (a *localAnalyzer) forwardWalkRegion(r ir.Region, fn func(ir.Stmt)) {
	if r == nil {
		return
	}
	switch r := r.(type) {
	case *ir.Seq:
		for _, s := range r.Stmts {
			switch s := s.(type) {
			case ir.Region:
				a.forwardWalkRegion(s, fn)
			default:
				fn(s)
			}
		}
	case *ir.Block:
		a.forwardWalkRegion(r.Body, fn)
	case *ir.Loop:
		a.forwardWalkRegion(r.Body, fn)
	case *ir.If:
		a.forwardWalkRegion(r.Then, fn)
		if r.Else != nil {
			a.forwardWalkRegion(r.Else, fn)
		}
	case *ir.Switch:
		for i := range r.Cases {
			a.forwardWalkRegion(r.Cases[i].Body, fn)
		}
		if r.Default != nil {
			a.forwardWalkRegion(r.Default, fn)
		}
	case *ir.Try:
		a.forwardWalkRegion(r.Body, fn)
		a.forwardWalkRegion(r.Handler, fn)
	case *ir.Dispatch:
		for i := range r.Arms {
			if r.Arms[i] != nil {
				a.forwardWalkRegion(r.Arms[i], fn)
			}
		}
	}
}

func (a *localAnalyzer) canMergeNonNull(info map[string]pendingLocal, x, y string) bool {
	nx := isNonNullableRef(info[x].vt)
	ny := isNonNullableRef(info[y].vt)
	if !nx && !ny {
		return true
	}
	if nx && ny {
		return a.hasDef[x] && a.hasDef[y]
	}
	return false
}

func (a *localAnalyzer) greedyColor(info map[string]pendingLocal) map[string]int {
	names := make([]string, 0, len(info))
	for n := range info {
		names = append(names, n)
	}
	sort.Strings(names)

	color := map[string]int{}
	byColor := map[string][]string{}

	for _, name := range names {
		vt := info[name].vt
		c := 0
		for {
			gk := colorGroupKey(vt, c)
			ok := true
			for _, other := range byColor[gk] {
				if a.interferes(name, other) || !a.canMergeNonNull(info, name, other) {
					ok = false
					break
				}
			}
			if ok {
				color[name] = c
				byColor[gk] = append(byColor[gk], name)
				break
			}
			c++
		}
	}
	return color
}