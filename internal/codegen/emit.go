package codegen

import (
	"fmt"
	"math"
	"sort"
	"strings"

	"github.com/achille-roussel/wasmgc-go/internal/ir"
	"github.com/achille-roussel/wasmgc-go/internal/wasm"
)

// arrayElemByteSize is the passive-data stride for array.new_data on packed
// numeric arrays. $go.bytes (i8) is 1; unknown/ref arrays return 1 so a
// byte-length size stays a safe default for string literals.
func arrayElemByteSize(t ir.Type) int {
	r, ok := t.(*ir.Ref)
	if !ok || r.Named == "" {
		return 1
	}
	switch r.Named {
	case "$go.bytes":
		return 1
	case "$go.i16s":
		return 2
	case "$go.array.i32", "$go.array.u32", "$go.array.int", "$go.array.uint", "$go.array.f32":
		return 4
	case "$go.array.i64", "$go.array.u64", "$go.array.f64":
		return 8
	}
	if strings.HasSuffix(r.Named, ".i16") || strings.HasSuffix(r.Named, ".u16") {
		return 2
	}
	if strings.HasSuffix(r.Named, ".i32") || strings.HasSuffix(r.Named, ".u32") ||
		strings.HasSuffix(r.Named, ".f32") || strings.HasSuffix(r.Named, ".int") ||
		strings.HasSuffix(r.Named, ".uint") {
		return 4
	}
	if strings.HasSuffix(r.Named, ".i64") || strings.HasSuffix(r.Named, ".u64") ||
		strings.HasSuffix(r.Named, ".f64") {
		return 8
	}
	return 1
}

type funcEmitter struct {
	g   *gen
	fn  *ir.Func
	enc *wasm.Encoder

	// local index by var/temp name
	localOf map[string]uint32
	locals  []wasm.Local // runs for the code section (non-param)

	// localAliases maps a representative pending name to other IR names that
	// share its Wasm local slot after coalesceLocals.
	localAliases map[string][]string

	// label stack for nested regions (innermost = depth 0)
	labels []string
}

func newFuncEmitter(g *gen, f *ir.Func) *funcEmitter {
	fe := &funcEmitter{
		g:       g,
		fn:      f,
		enc:     wasm.NewEncoder(),
		localOf: make(map[string]uint32),
	}
	// Params occupy the first local indices.
	for i, p := range f.Params {
		fe.localOf[p.Name] = uint32(i)
	}
	return fe
}

type pendingLocal struct {
	name string
	vt   wasm.ValType
	uses int
}

func (fe *funcEmitter) emit() error {
	// Collect locals first without assigning indices so we can regroup by
	// value type (minimal local-decl runs) and put hot locals at low indices
	// (1-byte LEB128 for local.get/set when idx < 128).
	var pending []pendingLocal
	seen := map[string]int{} // name → index in pending
	addPending := func(name string, typ ir.Type) {
		if name == "" {
			return
		}
		if _, isParam := fe.localOf[name]; isParam {
			return
		}
		if _, ok := seen[name]; ok {
			return
		}
		if typ == nil {
			typ = ir.TypeI32
		}
		vt, err := fe.g.valType(typ)
		if err != nil {
			vt = wasm.I32()
		}
		seen[name] = len(pending)
		pending = append(pending, pendingLocal{name: name, vt: vt})
	}
	for _, v := range fe.fn.Locals {
		addPending(v.Name, v.Typ)
	}
	collectTemps(fe.fn.Body, func(name string, typ ir.Type) {
		addPending(name, typ)
	})
	collectVarDefs(fe.fn.Body, func(v *ir.Var) {
		addPending(v.Name, v.Typ)
	})
	// Try handler params are often absent from Func.Locals; collect them so
	// they participate in grouping / coalescing (and ensureLocal stays a no-op).
	collectTryParams(fe.fn.Body, func(v *ir.Var) {
		addPending(v.Name, v.Typ)
	})

	// Count uses (gets + sets) for frequency ordering within each type group.
	uses := map[string]int{}
	countLocalUses(fe.fn.Body, uses)
	for i := range pending {
		pending[i].uses = uses[pending[i].name]
	}

	pending = fe.coalesceLocals(pending)
	fe.assignGroupedLocals(pending)
	fe.applyLocalAliases()
	fe.configureTeeFuse()

	if fe.fn.Body != nil {
		if err := fe.emitRegion(fe.fn.Body); err != nil {
			return err
		}
	}
	// Infinite `for { }` / only-return loops leave an empty stack at function
	// end after the break block. Wasm still type-checks that fallthrough, so
	// result-typed funcs need an explicit unreachable (Go treats the code as
	// unreachable when every exit is return).
	if len(fe.fn.Results) > 0 {
		fe.enc.Unreachable()
	}
	return nil
}

// assignGroupedLocals sorts non-param locals into type groups (hottest type
// group first; within a group, hottest locals first) and builds local runs +
// localOf indices.
func (fe *funcEmitter) assignGroupedLocals(pending []pendingLocal) {
	if len(pending) == 0 {
		return
	}
	// Group by value type.
	type group struct {
		vt   wasm.ValType
		locs []pendingLocal
		uses int
	}
	var groups []group
	idxOf := map[string]int{} // vt key → group index
	vtKey := func(vt wasm.ValType) string {
		return fmt.Sprintf("%d:%d", vt.Kind(), vt.HeapCode())
	}
	for _, p := range pending {
		k := vtKey(p.vt)
		gi, ok := idxOf[k]
		if !ok {
			gi = len(groups)
			idxOf[k] = gi
			groups = append(groups, group{vt: p.vt})
		}
		g := &groups[gi]
		g.locs = append(g.locs, p)
		g.uses += p.uses
	}
	// Hot type groups first so their locals get low indices.
	sort.SliceStable(groups, func(i, j int) bool {
		if groups[i].uses != groups[j].uses {
			return groups[i].uses > groups[j].uses
		}
		return vtKey(groups[i].vt) < vtKey(groups[j].vt)
	})
	for gi := range groups {
		locs := groups[gi].locs
		sort.SliceStable(locs, func(i, j int) bool {
			if locs[i].uses != locs[j].uses {
				return locs[i].uses > locs[j].uses
			}
			return locs[i].name < locs[j].name
		})
		groups[gi].locs = locs
	}

	base := uint32(len(fe.fn.Params))
	for _, g := range groups {
		fe.locals = append(fe.locals, wasm.Local{Count: uint32(len(g.locs)), Type: g.vt})
		for _, p := range g.locs {
			fe.localOf[p.name] = base
			base++
		}
	}
}

// configureTeeFuse enables set→tee fusion for all locals, including refs.
// Wasm 3.0 validation: local.tee x has type [t]→[t] where t is the local's
// declared type — identical to local.set then local.get. Round 5 excluded
// refs under an outdated "tee preserves operand subtype" reading; enabling
// refs is type-safe and shrinks ref-heavy fmt code.
func (fe *funcEmitter) configureTeeFuse() {
	n := uint32(len(fe.fn.Params)) + uint32(countLocals(fe.locals))
	ok := make([]bool, n)
	for i := range ok {
		ok[i] = true
	}
	fe.enc.SetTeeFuseOK(ok)
}

func (fe *funcEmitter) addLocal(name string, typ ir.Type) error {
	// Kept for stubs that allocate locals after emit() starts; appends one
	// slot without regrouping.
	if typ == nil {
		typ = ir.TypeI32
	}
	vt, err := fe.g.valType(typ)
	if err != nil {
		vt = wasm.I32()
	}
	idx := uint32(len(fe.fn.Params)) + uint32(countLocals(fe.locals))
	fe.localOf[name] = idx
	if n := len(fe.locals); n > 0 {
		last := &fe.locals[n-1]
		if sameValType(last.Type, vt) {
			last.Count++
			return nil
		}
	}
	fe.locals = append(fe.locals, wasm.Local{Count: 1, Type: vt})
	return nil
}

// countLocalUses tallies Name / Assign references to locals and temps.
func countLocalUses(r ir.Region, uses map[string]int) {
	if r == nil {
		return
	}
	var walkExpr func(ir.Expr)
	var walkStmt func(ir.Stmt)
	var walkRegion func(ir.Region)
	walkExpr = func(e ir.Expr) {
		if e == nil {
			return
		}
		switch e := e.(type) {
		case *ir.Name:
			uses[e.String()]++
		case *ir.Instr:
			for _, a := range e.Args {
				walkExpr(a)
			}
		case *ir.Const:
		default:
			// Other expr kinds are walked via Instr/Name only for size.
		}
	}
	walkStmt = func(s ir.Stmt) {
		switch s := s.(type) {
		case ir.Region:
			walkRegion(s)
		case *ir.Assign:
			walkExpr(s.Rhs)
			for _, d := range s.Lhs {
				uses[d.String()]++
			}
		case *ir.ExprStmt:
			walkExpr(s.X)
		case *ir.Return:
			for _, e := range s.Results {
				walkExpr(e)
			}
		case *ir.Br:
			walkExpr(s.Cond)
			for _, e := range s.Args {
				walkExpr(e)
			}
		}
	}
	walkRegion = func(r ir.Region) {
		switch r := r.(type) {
		case *ir.Seq:
			for _, s := range r.Stmts {
				walkStmt(s)
			}
		case *ir.Block:
			walkRegion(r.Body)
		case *ir.Loop:
			walkRegion(r.Body)
		case *ir.If:
			walkExpr(r.Cond)
			walkRegion(r.Then)
			if r.Else != nil {
				walkRegion(r.Else)
			}
		case *ir.Switch:
			walkExpr(r.Tag)
			for _, c := range r.Cases {
				walkRegion(c.Body)
			}
			if r.Default != nil {
				walkRegion(r.Default)
			}
		case *ir.Try:
			walkRegion(r.Body)
			walkRegion(r.Handler)
		case *ir.Dispatch:
			if r.State != nil {
				uses[r.State.Name]++
			}
			for _, a := range r.Arms {
				if a != nil {
					walkRegion(a)
				}
			}
		}
	}
	walkRegion(r)
}

func countLocals(ls []wasm.Local) int {
	n := 0
	for _, l := range ls {
		n += int(l.Count)
	}
	return n
}

// regionEmpty reports whether r has no executable statements (skip empty else).
func regionEmpty(r ir.Region) bool {
	if r == nil {
		return true
	}
	switch r := r.(type) {
	case *ir.Seq:
		for _, s := range r.Stmts {
			switch s := s.(type) {
			case *ir.VarDef:
				continue
			case ir.Region:
				if !regionEmpty(s) {
					return false
				}
			default:
				return false
			}
		}
		return true
	case *ir.Block:
		return regionEmpty(r.Body)
	default:
		return false
	}
}

func sameValType(a, b wasm.ValType) bool {
	return a.Equal(b)
}

func collectTemps(r ir.Region, fn func(name string, typ ir.Type)) {
	if r == nil {
		return
	}
	var walkStmt func(ir.Stmt)
	var walkRegion func(ir.Region)
	walkStmt = func(s ir.Stmt) {
		switch s := s.(type) {
		case ir.Region:
			walkRegion(s)
		case *ir.Assign:
			for _, d := range s.Lhs {
				if d.Temp != nil {
					fn(d.Temp.Name, d.Temp.Typ)
				} else if len(d.Name) > 0 && d.Name[0] == '%' {
					fn(d.Name, nil)
				}
			}
		}
	}
	walkRegion = func(r ir.Region) {
		switch r := r.(type) {
		case *ir.Seq:
			for _, s := range r.Stmts {
				walkStmt(s)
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

func collectVarDefs(r ir.Region, fn func(*ir.Var)) {
	if r == nil {
		return
	}
	var walkStmt func(ir.Stmt)
	var walkRegion func(ir.Region)
	walkStmt = func(s ir.Stmt) {
		switch s := s.(type) {
		case ir.Region:
			walkRegion(s)
		case *ir.VarDef:
			fn(s.Var)
		}
	}
	walkRegion = func(r ir.Region) {
		switch r := r.(type) {
		case *ir.Seq:
			for _, s := range r.Stmts {
				walkStmt(s)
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

func (fe *funcEmitter) emitRegion(r ir.Region) error {
	switch r := r.(type) {
	case *ir.Seq:
		for _, s := range r.Stmts {
			if err := fe.emitStmt(s); err != nil {
				return err
			}
		}
		return nil
	case *ir.Block:
		fe.labels = append(fe.labels, r.Name)
		bt, err := fe.blockType(r.Results)
		if err != nil {
			return err
		}
		fe.enc.Block(bt)
		if r.Body != nil {
			if err := fe.emitRegion(r.Body); err != nil {
				return err
			}
		}
		fe.enc.End()
		fe.labels = fe.labels[:len(fe.labels)-1]
		return nil
	case *ir.Loop:
		fe.labels = append(fe.labels, r.Name)
		fe.enc.Loop(wasm.BlockEmpty())
		if r.Body != nil {
			if err := fe.emitRegion(r.Body); err != nil {
				return err
			}
		}
		fe.enc.End()
		fe.labels = fe.labels[:len(fe.labels)-1]
		return nil
	case *ir.If:
		if err := fe.emitExpr(r.Cond); err != nil {
			return err
		}
		// Wasm if creates a label; push a placeholder so br depths match.
		fe.labels = append(fe.labels, "")
		fe.enc.If(wasm.BlockEmpty())
		if r.Then != nil {
			if err := fe.emitRegion(r.Then); err != nil {
				return err
			}
		}
		// Skip empty else (else; end → end) — saves one opcode per site.
		if r.Else != nil && !regionEmpty(r.Else) {
			fe.enc.Else()
			if err := fe.emitRegion(r.Else); err != nil {
				return err
			}
		}
		fe.enc.End()
		fe.labels = fe.labels[:len(fe.labels)-1]
		return nil
	case *ir.Switch:
		return fe.emitSwitch(r)
	case *ir.Dispatch:
		return fe.emitDispatch(r)
	case *ir.Try:
		return fe.emitTry(r)
	default:
		return fmt.Errorf("unknown region %T", r)
	}
}

func (fe *funcEmitter) blockType(results []ir.Type) (wasm.BlockType, error) {
	if len(results) == 0 {
		return wasm.BlockEmpty(), nil
	}
	if len(results) == 1 {
		vt, err := fe.g.valType(results[0])
		if err != nil {
			return wasm.BlockType{}, err
		}
		return wasm.BlockVal(vt), nil
	}
	params := []wasm.ValType{}
	res, err := fe.g.valTypes(results)
	if err != nil {
		return wasm.BlockType{}, err
	}
	idx := fe.g.internFuncType(params, res)
	return wasm.BlockTypeIndex(idx), nil
}

// exprIsI64 reports whether e produces an i64 on the stack. Used by dense
// switches: Wasm br_table needs i32, so i64 tags are subtracted then wrapped.
func exprIsI64(e ir.Expr) bool {
	switch e := e.(type) {
	case *ir.Name:
		if e.Var != nil {
			return e.Var.Typ == ir.TypeI64
		}
		if e.Temp != nil {
			return e.Temp.Typ == ir.TypeI64
		}
	case *ir.Const:
		return e.Op == ir.OpI64Const
	case *ir.Instr:
		if e.Type == ir.TypeI64 {
			return true
		}
		switch e.Op {
		case ir.OpI64Const, ir.OpI64Add, ir.OpI64Sub, ir.OpI64Mul,
			ir.OpI64DivS, ir.OpI64DivU, ir.OpI64RemS, ir.OpI64RemU,
			ir.OpI64And, ir.OpI64Or, ir.OpI64Xor, ir.OpI64Shl,
			ir.OpI64ShrS, ir.OpI64ShrU, ir.OpI64Rotl, ir.OpI64Rotr,
			ir.OpI64ExtendI32S, ir.OpI64ExtendI32U:
			return true
		}
	}
	return false
}

func (fe *funcEmitter) emitSwitch(r *ir.Switch) error {
	if !r.Dense {
		return fmt.Errorf("non-dense switch; lowerer should emit if-chain")
	}
	// Encode as: block for each case + default, then br_table.
	// Layout (wasm3 / spec style):
	//   block $default
	//     block $caseN
	//       ...
	//         block $case0
	//           br_table 0 1 ... N (tag)
	//         end ;; case0 body; br default
	//       end
	//     end
	//   end ;; default body
	min := r.Cases[0].Value
	max := r.Cases[0].Value
	for _, c := range r.Cases {
		if c.Value < min {
			min = c.Value
		}
		if c.Value > max {
			max = c.Value
		}
	}
	width := int(max - min + 1)
	caseByVal := map[int64]*ir.Case{}
	for i := range r.Cases {
		c := &r.Cases[i]
		caseByVal[c.Value] = c
	}

	// Blocks: one per table slot + exit outermost.
	// Depths for br_table targets: innermost block = 0.
	// Push "" placeholders so findLabel depths count these Wasm blocks
	// (a br $outer from a case body must skip them).
	fe.enc.Block(wasm.BlockEmpty()) // exit
	fe.labels = append(fe.labels, "")
	for i := 0; i < width; i++ {
		fe.enc.Block(wasm.BlockEmpty())
		fe.labels = append(fe.labels, "")
	}
	if err := fe.emitExpr(r.Tag); err != nil {
		return err
	}
	// br_table consumes i32. Dense switches on int64/uint64 (e.g. chan/powser
	// end()+2*end()) must subtract the base in i64, then wrap — wrapping first
	// would truncate large bases, and emitting i32.sub on an i64 tag fails validate.
	if exprIsI64(r.Tag) {
		if min != 0 {
			fe.enc.I64Const(min)
			fe.enc.I64Sub()
		}
		fe.enc.I32WrapI64()
	} else if min != 0 {
		fe.enc.I32Const(int32(min))
		fe.enc.I32Sub()
	}
	labels := make([]uint32, width)
	for i := 0; i < width; i++ {
		labels[i] = uint32(i)
	}
	fe.enc.BrTable(labels, uint32(width)) // default = exit at depth width

	for i := 0; i < width; i++ {
		fe.enc.End() // close case block i
		fe.labels = fe.labels[:len(fe.labels)-1]
		val := min + int64(i)
		if c, ok := caseByVal[val]; ok && c.Body != nil {
			if err := fe.emitRegion(c.Body); err != nil {
				return err
			}
		}
		// After popping case i, remaining: (width-1-i) case blocks + exit.
		// Exit is outermost → depth width-i-1.
		fe.enc.Br(uint32(width - i - 1))
	}
	fe.enc.End() // exit
	fe.labels = fe.labels[:len(fe.labels)-1]
	if r.Default != nil {
		if err := fe.emitRegion(r.Default); err != nil {
			return err
		}
	}
	return nil
}

func (fe *funcEmitter) emitDispatch(r *ir.Dispatch) error {
	fe.labels = append(fe.labels, r.Name)
	fe.enc.Loop(wasm.BlockEmpty())
	// Arms as blocks so each can br out or set state and br back.
	// Push "" placeholders for each arm block so findLabel depths count
	// them (same as emitSwitch). Without this, br $dispatch.loop from a
	// nested switch/if inside an early arm resolves to depth 0 and exits
	// an arm wrapper instead of continuing the loop (issue75569).
	n := len(r.Arms)
	for i := 0; i < n; i++ {
		fe.enc.Block(wasm.BlockEmpty())
		fe.labels = append(fe.labels, "")
	}
	if r.State == nil {
		return fmt.Errorf("dispatch without state var")
	}
	idx, ok := fe.localOf[r.State.Name]
	if !ok {
		return fmt.Errorf("dispatch state %s not a local", r.State.Name)
	}
	fe.enc.LocalGet(idx)
	labels := make([]uint32, n)
	for i := 0; i < n; i++ {
		labels[i] = uint32(i)
	}
	fe.enc.BrTable(labels, uint32(n-1))
	for i := 0; i < n; i++ {
		fe.enc.End()
		fe.labels = fe.labels[:len(fe.labels)-1]
		if r.Arms[i] != nil {
			if err := fe.emitRegion(r.Arms[i]); err != nil {
				return err
			}
		}
	}
	fe.enc.End() // loop
	fe.labels = fe.labels[:len(fe.labels)-1]
	return nil
}

func (fe *funcEmitter) emitStmt(s ir.Stmt) error {
	switch s := s.(type) {
	case ir.Region:
		return fe.emitRegion(s)
	case *ir.VarDef:
		return nil // local already allocated
	case *ir.Assign:
		if err := fe.emitExpr(s.Rhs); err != nil {
			return err
		}
		// Results on stack; set destinations from last to first.
		for i := len(s.Lhs) - 1; i >= 0; i-- {
			d := s.Lhs[i]
			name := d.String()
			idx, ok := fe.localOf[name]
			if !ok {
				return fmt.Errorf("assign to unknown local %s", name)
			}
			fe.enc.LocalSet(idx)
		}
		// Side-effecting assign with no lhs: values must be dropped if any.
		if len(s.Lhs) == 0 {
			// call with no results leaves nothing; stores leave nothing.
			// If rhs produced values we don't know count — verifier ensures 0.
		}
		return nil
	case *ir.ExprStmt:
		if err := fe.emitExpr(s.X); err != nil {
			return err
		}
		// Drop any residual values — typically none for calls/stores.
		return nil
	case *ir.Return:
		for _, e := range s.Results {
			if err := fe.emitExpr(e); err != nil {
				return err
			}
		}
		fe.enc.Return()
		return nil
	case *ir.Br:
		for _, a := range s.Args {
			if err := fe.emitExpr(a); err != nil {
				return err
			}
		}
		// Always resolve by label when present — Depth from Verify may omit
		// if-labels that Wasm still counts.
		depth := s.Depth
		if s.Label != "" {
			d, ok := fe.findLabel(s.Label)
			if !ok {
				return fmt.Errorf("br target %s not in scope", s.Label)
			}
			depth = d
		} else if depth < 0 {
			return fmt.Errorf("br with no label and unset depth")
		}
		if s.Cond != nil {
			if err := fe.emitExpr(s.Cond); err != nil {
				return err
			}
			fe.enc.BrIf(uint32(depth))
		} else {
			fe.enc.Br(uint32(depth))
		}
		return nil
	case *ir.Unreachable:
		fe.enc.Unreachable()
		return nil
	default:
		return fmt.Errorf("unknown stmt %T", s)
	}
}

func (fe *funcEmitter) findLabel(name string) (int, bool) {
	for i := len(fe.labels) - 1; i >= 0; i-- {
		if fe.labels[i] == name {
			return len(fe.labels) - 1 - i, true
		}
	}
	return 0, false
}

func (fe *funcEmitter) emitExpr(e ir.Expr) error {
	if e == nil {
		return nil
	}
	switch e := e.(type) {
	case *ir.Const:
		return fe.emitConst(e)
	case *ir.Name:
		return fe.emitName(e)
	case *ir.Instr:
		return fe.emitInstr(e)
	default:
		return fmt.Errorf("unknown expr %T", e)
	}
}

func (fe *funcEmitter) emitConst(c *ir.Const) error {
	switch c.Op {
	case ir.OpI32Const:
		fe.enc.I32Const(int32(c.I64))
	case ir.OpI64Const:
		fe.enc.I64Const(c.I64)
	case ir.OpF32Const:
		fe.enc.F32Const(float32(c.F64))
	case ir.OpF64Const:
		fe.enc.F64Const(c.F64)
	case ir.OpStringLit:
		return fmt.Errorf("string literal remains in low module")
	default:
		return fmt.Errorf("bad const op %s", c.Op)
	}
	return nil
}

func (fe *funcEmitter) emitName(n *ir.Name) error {
	name := n.String()
	if idx, ok := fe.localOf[name]; ok {
		fe.enc.LocalGet(idx)
		return nil
	}
	if idx, ok := fe.g.globals[name]; ok {
		fe.enc.GlobalGet(idx)
		return nil
	}
	return fmt.Errorf("undefined name %s", name)
}

// emitArrayNewData emits array.new_data against the pooled passive segment.
// IR segment-relative offsets (including dynamic ones from $go.stringFromPool)
// are adjusted by the pooled base so payload bytes stay correct.
func (fe *funcEmitter) emitArrayNewData(in *ir.Instr) error {
	idx, err := fe.g.typeIndexOf(in.Type)
	if err != nil {
		return err
	}
	di, ok := fe.g.data[in.Data]
	if !ok {
		return fmt.Errorf("array.new_data unknown data %s", in.Data)
	}
	base := fe.g.dataOff[in.Data]
	// Spec: stack operands are (offset, size) — size is element count.
	switch len(in.Args) {
	case 0:
		// Whole IR segment at its pooled placement.
		fe.enc.I32Const(int32(base))
		n := 0
		if seg := fe.g.m.LookupData(in.Data); seg != nil {
			n = len(seg.Bytes)
			if es := arrayElemByteSize(in.Type); es > 1 {
				n /= es
			}
		}
		fe.enc.I32Const(int32(n))
	case 2:
		// Fold pooled base into a constant offset when possible so we emit
		// one i32.const instead of (const 0; const base; i32.add).
		if c, ok := in.Args[0].(*ir.Const); ok && c.Op == ir.OpI32Const {
			fe.enc.I32Const(int32(c.I64) + int32(base))
		} else {
			if err := fe.emitExpr(in.Args[0]); err != nil {
				return err
			}
			if base != 0 {
				fe.enc.I32Const(int32(base))
				fe.enc.I32Add()
			}
		}
		if err := fe.emitExpr(in.Args[1]); err != nil {
			return err
		}
	default:
		return fmt.Errorf("array.new_data wants 0 or 2 args, got %d", len(in.Args))
	}
	fe.enc.ArrayNewData(idx, di)
	return nil
}

func (fe *funcEmitter) emitInstr(in *ir.Instr) error {
	// array.new_data may need to add a pooled base offset to a dynamic
	// segment-relative offset; emit its operands explicitly.
	if in.Op == ir.OpArrayNewData {
		return fe.emitArrayNewData(in)
	}
	// Emit args first (stack order).
	for _, a := range in.Args {
		if err := fe.emitExpr(a); err != nil {
			return err
		}
	}
	switch in.Op {
	case ir.OpI32Const:
		fe.enc.I32Const(in.I32)
	case ir.OpI64Const:
		if len(in.Args) == 0 {
			fe.enc.I64Const(int64(in.I32))
		}
	case ir.OpF32Const:
		fe.enc.F32Const(math.Float32frombits(uint32(in.I32)))
	case ir.OpF64Const:
		fe.enc.F64Const(math.Float64frombits(uint64(in.I32)))
	case ir.OpRefNull:
		ht, err := fe.g.heapTypeOf(in.Type)
		if err != nil {
			return err
		}
		fe.enc.RefNull(ht)
	case ir.OpRefFunc:
		idx, ok := fe.g.funcs[in.Func]
		if !ok {
			return fmt.Errorf("ref.func unknown %s", in.Func)
		}
		fe.enc.RefFunc(idx)

	case ir.OpLocalGet:
		// Arg already emitted if it was a name... local.get usually takes a name immediate.
		// In our IR, local.get may wrap a Name in Args, already emitted — but that would
		// double-get. Handle: if Args empty, use nothing; if Args is Name, we already
		// emitted local.get via emitName. So OpLocalGet with Name arg is redundant.
		// Prefer: Args[0] is Name — we emitted get already; do nothing more.
		// If no args, error.
		if len(in.Args) == 0 {
			return fmt.Errorf("local.get without name")
		}
		// Already emitted as value; OpLocalGet as wrapper is a no-op after arg emit.
		// But wait: emitName already did local.get. So we're done.
	case ir.OpLocalSet:
		if len(in.Args) < 1 {
			return fmt.Errorf("local.set needs name")
		}
		// Args were emitted: for local.set x, v the IR might be local.set with args [x,v]
		// or Assign. Check arity: typically Assign handles sets.
		// If Instr form: last arg is value (emitted), first is name (also emitted as get — wrong).
		return fmt.Errorf("local.set as instr not supported; use assignment")
	case ir.OpLocalTee:
		// Assign emission + Encoder LocalGet fusion rewrites set+get → tee.
		// Instr-form tee is not used by lower; reject rather than mis-emit.
		return fmt.Errorf("local.tee as instr not used; assignment emit fuses set+get→tee")

	case ir.OpGlobalGet:
		idx, ok := fe.g.globals[in.Global]
		if !ok {
			return fmt.Errorf("unknown global %s", in.Global)
		}
		fe.enc.GlobalGet(idx)
	case ir.OpGlobalSet:
		idx, ok := fe.g.globals[in.Global]
		if !ok {
			return fmt.Errorf("unknown global %s", in.Global)
		}
		// Value is already on the stack from Args.
		fe.enc.GlobalSet(idx)

	case ir.OpCall:
		idx, ok := fe.g.funcs[in.Func]
		if !ok {
			return fmt.Errorf("call unknown function %s", in.Func)
		}
		fe.enc.Call(idx)
	case ir.OpCallRef:
		ty, err := fe.g.typeIndexOf(in.Type)
		if err != nil {
			return err
		}
		fe.enc.CallRef(ty)
	case ir.OpDrop:
		fe.enc.Drop()

	case ir.OpI32Add:
		fe.enc.I32Add()
	case ir.OpI32Sub:
		fe.enc.I32Sub()
	case ir.OpI32Mul:
		fe.enc.I32Mul()
	case ir.OpI32DivS:
		fe.enc.I32DivS()
	case ir.OpI32DivU:
		fe.enc.I32DivU()
	case ir.OpI32RemS:
		fe.enc.I32RemS()
	case ir.OpI32RemU:
		fe.enc.I32RemU()
	case ir.OpI32And:
		fe.enc.I32And()
	case ir.OpI32Or:
		fe.enc.I32Or()
	case ir.OpI32Xor:
		fe.enc.I32Xor()
	case ir.OpI32Shl:
		fe.enc.I32Shl()
	case ir.OpI32ShrS:
		fe.enc.I32ShrS()
	case ir.OpI32ShrU:
		fe.enc.I32ShrU()
	case ir.OpI32Eqz:
		fe.enc.I32Eqz()
	case ir.OpI32Eq:
		fe.enc.I32Eq()
	case ir.OpI32Ne:
		fe.enc.I32Ne()
	case ir.OpI32LtS:
		fe.enc.I32LtS()
	case ir.OpI32LtU:
		fe.enc.I32LtU()
	case ir.OpI32GtS:
		fe.enc.I32GtS()
	case ir.OpI32GtU:
		fe.enc.I32GtU()
	case ir.OpI32LeS:
		fe.enc.I32LeS()
	case ir.OpI32LeU:
		fe.enc.I32LeU()
	case ir.OpI32GeS:
		fe.enc.I32GeS()
	case ir.OpI32GeU:
		fe.enc.I32GeU()
	case ir.OpI32WrapI64:
		fe.enc.I32WrapI64()

	case ir.OpI64Eqz:
		fe.enc.I64Eqz()
	case ir.OpI64Eq:
		fe.enc.I64Eq()
	case ir.OpI64Ne:
		fe.enc.I64Ne()
	case ir.OpI64LtS:
		fe.enc.I64LtS()
	case ir.OpI64LtU:
		fe.enc.I64LtU()
	case ir.OpI64GtS:
		fe.enc.I64GtS()
	case ir.OpI64GtU:
		fe.enc.I64GtU()
	case ir.OpI64LeS:
		fe.enc.I64LeS()
	case ir.OpI64LeU:
		fe.enc.I64LeU()
	case ir.OpI64GeS:
		fe.enc.I64GeS()
	case ir.OpI64GeU:
		fe.enc.I64GeU()
	case ir.OpI64Add:
		fe.enc.I64Add()
	case ir.OpI64Sub:
		fe.enc.I64Sub()
	case ir.OpI64Mul:
		fe.enc.I64Mul()
	case ir.OpI64DivS:
		fe.enc.I64DivS()
	case ir.OpI64DivU:
		fe.enc.I64DivU()
	case ir.OpI64RemS:
		fe.enc.I64RemS()
	case ir.OpI64RemU:
		fe.enc.I64RemU()
	case ir.OpI64And:
		fe.enc.I64And()
	case ir.OpI64Or:
		fe.enc.I64Or()
	case ir.OpI64Xor:
		fe.enc.I64Xor()
	case ir.OpI64Shl:
		fe.enc.I64Shl()
	case ir.OpI64ShrS:
		fe.enc.I64ShrS()
	case ir.OpI64ShrU:
		fe.enc.I64ShrU()
	case ir.OpI64ExtendI32S:
		fe.enc.I64ExtendI32S()
	case ir.OpI64ExtendI32U:
		fe.enc.I64ExtendI32U()

	case ir.OpF32Eq:
		fe.enc.Raw(0x5B)
	case ir.OpF32Ne:
		fe.enc.Raw(0x5C)
	case ir.OpF32Lt:
		fe.enc.Raw(0x5D)
	case ir.OpF32Gt:
		fe.enc.Raw(0x5E)
	case ir.OpF32Le:
		fe.enc.Raw(0x5F)
	case ir.OpF32Ge:
		fe.enc.Raw(0x60)
	case ir.OpF64Eq:
		fe.enc.Raw(0x61)
	case ir.OpF64Ne:
		fe.enc.Raw(0x62)
	case ir.OpF64Lt:
		fe.enc.Raw(0x63)
	case ir.OpF64Gt:
		fe.enc.Raw(0x64)
	case ir.OpF64Le:
		fe.enc.Raw(0x65)
	case ir.OpF64Ge:
		fe.enc.Raw(0x66)
	case ir.OpF32Abs:
		fe.enc.Raw(0x8B)
	case ir.OpF32Neg:
		fe.enc.Raw(0x8C)
	case ir.OpF32Ceil:
		fe.enc.Raw(0x8D)
	case ir.OpF32Floor:
		fe.enc.Raw(0x8E)
	case ir.OpF32Trunc:
		fe.enc.Raw(0x8F)
	case ir.OpF32Nearest:
		fe.enc.Raw(0x90)
	case ir.OpF32Sqrt:
		fe.enc.Raw(0x91)
	case ir.OpF32Add:
		fe.enc.Raw(0x92)
	case ir.OpF32Sub:
		fe.enc.Raw(0x93)
	case ir.OpF32Mul:
		fe.enc.Raw(0x94)
	case ir.OpF32Div:
		fe.enc.Raw(0x95)
	case ir.OpF32Min:
		fe.enc.Raw(0x96)
	case ir.OpF32Max:
		fe.enc.Raw(0x97)
	case ir.OpF32Copysign:
		fe.enc.Raw(0x98)
	case ir.OpF64Abs:
		fe.enc.Raw(0x99)
	case ir.OpF64Neg:
		fe.enc.Raw(0x9A)
	case ir.OpF64Ceil:
		fe.enc.Raw(0x9B)
	case ir.OpF64Floor:
		fe.enc.Raw(0x9C)
	case ir.OpF64Trunc:
		fe.enc.Raw(0x9D)
	case ir.OpF64Nearest:
		fe.enc.Raw(0x9E)
	case ir.OpF64Sqrt:
		fe.enc.Raw(0x9F)
	case ir.OpF64Add:
		fe.enc.Raw(0xA0)
	case ir.OpF64Sub:
		fe.enc.Raw(0xA1)
	case ir.OpF64Mul:
		fe.enc.Raw(0xA2)
	case ir.OpF64Div:
		fe.enc.Raw(0xA3)
	case ir.OpF64Min:
		fe.enc.Raw(0xA4)
	case ir.OpF64Max:
		fe.enc.Raw(0xA5)
	case ir.OpF64Copysign:
		fe.enc.Raw(0xA6)
	case ir.OpI32TruncF32S:
		fe.enc.Raw(0xA8)
	case ir.OpI32TruncF32U:
		fe.enc.Raw(0xA9)
	case ir.OpI32TruncF64S:
		fe.enc.Raw(0xAA)
	case ir.OpI32TruncF64U:
		fe.enc.Raw(0xAB)
	case ir.OpF32ConvertI32S:
		fe.enc.Raw(0xB2)
	case ir.OpF32ConvertI32U:
		fe.enc.Raw(0xB3)
	case ir.OpF32ConvertI64S:
		fe.enc.Raw(0xB4)
	case ir.OpF32ConvertI64U:
		fe.enc.Raw(0xB5)
	case ir.OpF32DemoteF64:
		fe.enc.Raw(0xB6)
	case ir.OpF64ConvertI32S:
		fe.enc.Raw(0xB7)
	case ir.OpF64ConvertI32U:
		fe.enc.Raw(0xB8)
	case ir.OpF64ConvertI64S:
		fe.enc.Raw(0xB9)
	case ir.OpF64ConvertI64U:
		fe.enc.Raw(0xBA)
	case ir.OpF64PromoteF32:
		fe.enc.Raw(0xBB)
	case ir.OpI32ReinterpretF32:
		fe.enc.Raw(0xBC)
	case ir.OpI64ReinterpretF64:
		fe.enc.Raw(0xBD)
	case ir.OpF32ReinterpretI32:
		fe.enc.Raw(0xBE)
	case ir.OpF64ReinterpretI64:
		fe.enc.Raw(0xBF)
	case ir.OpI64TruncF32S:
		fe.enc.Raw(0xAE)
	case ir.OpI64TruncF32U:
		fe.enc.Raw(0xAF)
	case ir.OpI64TruncF64S:
		fe.enc.Raw(0xB0)
	case ir.OpI64TruncF64U:
		fe.enc.Raw(0xB1)
	case ir.OpI32TruncSatF32S:
		fe.enc.Raw(0xFC).Raw(0x00)
	case ir.OpI32TruncSatF32U:
		fe.enc.Raw(0xFC).Raw(0x01)
	case ir.OpI32TruncSatF64S:
		fe.enc.Raw(0xFC).Raw(0x02)
	case ir.OpI32TruncSatF64U:
		fe.enc.Raw(0xFC).Raw(0x03)
	case ir.OpI64TruncSatF32S:
		fe.enc.Raw(0xFC).Raw(0x04)
	case ir.OpI64TruncSatF32U:
		fe.enc.Raw(0xFC).Raw(0x05)
	case ir.OpI64TruncSatF64S:
		fe.enc.Raw(0xFC).Raw(0x06)
	case ir.OpI64TruncSatF64U:
		fe.enc.Raw(0xFC).Raw(0x07)

	case ir.OpStructNew:
		idx, err := fe.g.typeIndexOf(in.Type)
		if err != nil {
			return err
		}
		fe.enc.StructNew(idx)
	case ir.OpStructNewDefault:
		idx, err := fe.g.typeIndexOf(in.Type)
		if err != nil {
			return err
		}
		fe.enc.StructNewDefault(idx)
	case ir.OpStructGet, ir.OpStructGetS, ir.OpStructGetU:
		tname := typeName(in.Type)
		fi, err := fe.g.fieldIndex(tname, in.Field)
		if err != nil {
			return err
		}
		ti, err := fe.g.typeIndexOf(in.Type)
		if err != nil {
			return err
		}
		switch in.Op {
		case ir.OpStructGet:
			fe.enc.StructGet(ti, fi)
		case ir.OpStructGetS:
			fe.enc.StructGetS(ti, fi)
		case ir.OpStructGetU:
			fe.enc.StructGetU(ti, fi)
		}
	case ir.OpStructSet:
		tname := typeName(in.Type)
		fi, err := fe.g.fieldIndex(tname, in.Field)
		if err != nil {
			return err
		}
		ti, err := fe.g.typeIndexOf(in.Type)
		if err != nil {
			return err
		}
		fe.enc.StructSet(ti, fi)

	case ir.OpArrayNew:
		idx, err := fe.g.typeIndexOf(in.Type)
		if err != nil {
			return err
		}
		fe.enc.ArrayNew(idx)
	case ir.OpArrayNewDefault:
		idx, err := fe.g.typeIndexOf(in.Type)
		if err != nil {
			return err
		}
		fe.enc.ArrayNewDefault(idx)
	case ir.OpArrayNewFixed:
		idx, err := fe.g.typeIndexOf(in.Type)
		if err != nil {
			return err
		}
		n := uint32(len(in.Args))
		if in.I32 > 0 {
			n = uint32(in.I32)
		}
		fe.enc.ArrayNewFixed(idx, n)
	case ir.OpArrayGet:
		idx, err := fe.g.typeIndexOf(in.Type)
		if err != nil {
			return err
		}
		fe.enc.ArrayGet(idx)
	case ir.OpArrayGetS:
		idx, err := fe.g.typeIndexOf(in.Type)
		if err != nil {
			return err
		}
		fe.enc.ArrayGetS(idx)
	case ir.OpArrayGetU:
		idx, err := fe.g.typeIndexOf(in.Type)
		if err != nil {
			return err
		}
		fe.enc.ArrayGetU(idx)
	case ir.OpArraySet:
		idx, err := fe.g.typeIndexOf(in.Type)
		if err != nil {
			return err
		}
		fe.enc.ArraySet(idx)
	case ir.OpArrayLen:
		fe.enc.ArrayLen()
	case ir.OpArrayCopy:
		dst, err := fe.g.typeIndexOf(in.Type)
		if err != nil {
			return err
		}
		src, err := fe.g.typeIndexOf(in.Type2)
		if err != nil {
			return err
		}
		fe.enc.ArrayCopy(dst, src)
	case ir.OpArrayFill:
		idx, err := fe.g.typeIndexOf(in.Type)
		if err != nil {
			return err
		}
		fe.enc.ArrayFill(idx)

	case ir.OpRefCast:
		ht, err := fe.g.heapTypeOf(in.Type)
		if err != nil {
			return err
		}
		// ref.cast traps on null; ref.cast null passes null through.
		// Fat-pointer get accessors cast field values (often null zeros)
		// to (ref null any) — must use the nullable form.
		if r, ok := in.Type.(*ir.Ref); ok && r.Null {
			fe.enc.RefCastNull(ht)
		} else {
			fe.enc.RefCast(ht)
		}
	case ir.OpRefTest:
		ht, err := fe.g.heapTypeOf(in.Type)
		if err != nil {
			return err
		}
		if r, ok := in.Type.(*ir.Ref); ok && r.Null {
			fe.enc.RefTestNull(ht)
		} else {
			fe.enc.RefTest(ht)
		}
	case ir.OpRefEq:
		fe.enc.RefEq()
	case ir.OpRefIsNull:
		fe.enc.RefIsNull()
	case ir.OpRefAsNonNull:
		fe.enc.RefAsNonNull()

	case ir.OpMemorySize:
		fe.enc.MemorySize()
	case ir.OpMemoryGrow:
		fe.enc.MemoryGrow()
	case ir.OpMemoryCopy:
		fe.enc.MemoryCopy()
	case ir.OpMemoryFill:
		fe.enc.MemoryFill()

	case ir.OpThrow:
		if !fe.g.panicTagDeclared {
			if err := fe.g.ensurePanicTag(); err != nil {
				return err
			}
		}
		fe.enc.Throw(fe.g.panicTagIdx)
	case ir.OpThrowRef:
		fe.enc.ThrowRef()

	default:
		if in.Op.IsHigh() {
			return fmt.Errorf("high-level op %s in low module", in.Op)
		}
		return fmt.Errorf("unimplemented op %s", in.Op)
	}
	return nil
}
