package ir

import "strings"

// TypeForEscapedKeys returns type keys whose reflect.TypeFor[T]() token
// (or a token global holding it) is used other than as a copy, equality
// comparison, or read-only Type inspection. liveFn nil / scanAll scans
// every function.
func TypeForEscapedKeys(m *Module, liveFn map[string]bool, scanAll bool) map[string]bool {
	escaped := map[string]bool{}
	if m == nil {
		return escaped
	}
	globals := typeForGlobalHolders(m)
	for _, f := range m.Funcs {
		if f == nil || f.Body == nil {
			continue
		}
		if strings.HasPrefix(f.Name, "reflect.TypeFor$") {
			continue
		}
		if !scanAll && liveFn != nil && !liveFn[f.Name] {
			continue
		}
		collectTypeForEscapes(f.Body, globals, escaped)
	}
	for _, g := range m.Globals {
		if g == nil || g.Init == nil {
			continue
		}
		collectTypeForEscapesExpr(g.Init, globals, nil, escaped)
	}
	return escaped
}

func typeForGlobalHolders(m *Module) map[string]string {
	holders := map[string]string{}
	if m == nil {
		return holders
	}
	changed := true
	for changed {
		changed = false
		for _, f := range m.Funcs {
			if f == nil || f.Body == nil || strings.HasPrefix(f.Name, "reflect.TypeFor$") {
				continue
			}
			local := typeForLocalHolders(f.Body, holders)
			walkRegionVals(f.Body, func(e Expr) {
				in, ok := e.(*Instr)
				if !ok || in.Op != OpGlobalSet || in.Global == "" || len(in.Args) == 0 {
					return
				}
				if key := typeForKeyHeld(in.Args[0], local, holders); key != "" && holders[in.Global] != key {
					holders[in.Global] = key
					changed = true
				}
			})
		}
		for _, g := range m.Globals {
			if g == nil || g.Init == nil {
				continue
			}
			if key := typeForKeyHeld(g.Init, nil, holders); key != "" && holders[g.Name] != key {
				holders[g.Name] = key
				changed = true
			}
		}
	}
	return holders
}

func typeForLocalHolders(r Region, globals map[string]string) map[string]string {
	local := map[string]string{}
	if r == nil {
		return local
	}
	changed := true
	for changed {
		changed = false
		walkRegionStmts(r, func(s Stmt) {
			as, ok := s.(*Assign)
			if !ok || as.Rhs == nil {
				return
			}
			key := typeForKeyHeld(as.Rhs, local, globals)
			if key == "" {
				return
			}
			for _, d := range as.Lhs {
				n := destKey(d)
				if n == "" || local[n] == key {
					continue
				}
				local[n] = key
				changed = true
			}
		})
	}
	return local
}

func collectTypeForEscapes(r Region, globals map[string]string, escaped map[string]bool) {
	if r == nil || escaped == nil {
		return
	}
	local := typeForLocalHolders(r, globals)
	var walkE func(Expr, typeForUse)
	walkE = func(e Expr, use typeForUse) {
		if e == nil {
			return
		}
		if key := typeForKeyHeld(e, local, globals); key != "" && !use.safe {
			escaped[key] = true
			escaped[strings.TrimPrefix(key, "*")] = true
		}
		in, ok := e.(*Instr)
		if !ok {
			return
		}
		child := typeForUse{safe: typeForParentIsSafe(in)}
		for _, a := range in.Args {
			walkE(a, child)
		}
	}
	var walkR func(Region)
	walkR = func(reg Region) {
		if reg == nil {
			return
		}
		switch reg := reg.(type) {
		case *Seq:
			for _, s := range reg.Stmts {
				walkS(s, walkE, walkR)
			}
		case *Block:
			walkR(reg.Body)
		case *Loop:
			walkR(reg.Body)
		case *If:
			walkE(reg.Cond, typeForUse{safe: true})
			walkR(reg.Then)
			walkR(reg.Else)
		case *Switch:
			walkE(reg.Tag, typeForUse{safe: true})
			for i := range reg.Cases {
				walkR(reg.Cases[i].Body)
			}
			walkR(reg.Default)
		case *Try:
			walkR(reg.Body)
			walkR(reg.Handler)
		case *Dispatch:
			for i := range reg.Arms {
				walkR(reg.Arms[i])
			}
		}
	}
	walkR(r)
}

func walkS(s Stmt, walkE func(Expr, typeForUse), walkR func(Region)) {
	switch s := s.(type) {
	case *ExprStmt:
		walkE(s.X, typeForUse{safe: typeForExprStmtSafe(s.X)})
	case *Assign:
		// Copy of a TypeFor token into a local is not an escape; nested
		// consumers inside the RHS (New(TypeFor()), StructOf fields, …)
		// are classified by their parent instruction.
		walkE(s.Rhs, typeForUse{safe: isTypeForCopyExpr(s.Rhs)})
	case *Return:
		for _, e := range s.Results {
			walkE(e, typeForUse{safe: false})
		}
	case *Br:
		walkE(s.Cond, typeForUse{safe: true})
		for _, e := range s.Args {
			walkE(e, typeForUse{safe: false})
		}
	case Region:
		walkR(s)
	}
}

func collectTypeForEscapesExpr(e Expr, globals, local map[string]string, escaped map[string]bool) {
	if e == nil {
		return
	}
	// Global initializers that merely store a TypeFor token are holders,
	// not escapes. Nested allocating consumers still escape.
	collectTypeForEscapes(&Seq{Stmts: []Stmt{&ExprStmt{X: e}}}, globals, escaped)
	_ = local
}

type typeForUse struct{ safe bool }

func typeForExprStmtSafe(e Expr) bool {
	in, ok := e.(*Instr)
	if !ok {
		// Bare TypeFor() discarded as a statement is not a value construction.
		return true
	}
	if in.Op == OpGlobalSet {
		return true
	}
	if in.Op == OpCall && strings.HasPrefix(in.Func, "reflect.TypeFor$") {
		return true
	}
	return typeForParentIsSafe(in)
}

func isTypeForCopyExpr(e Expr) bool {
	switch e := e.(type) {
	case *Name:
		return true
	case *Instr:
		if e.Op == OpCall && strings.HasPrefix(e.Func, "reflect.TypeFor$") {
			return true
		}
		if e.Op == OpGlobalGet {
			return true
		}
		if (e.Op == OpRefCast || e.Op == OpRefAsNonNull) && len(e.Args) == 1 {
			return isTypeForCopyExpr(e.Args[0])
		}
	}
	return false
}

func typeForParentIsSafe(in *Instr) bool {
	if in == nil {
		return false
	}
	switch in.Op {
	case OpGlobalSet, OpRefCast, OpRefAsNonNull, OpRefIsNull, OpRefTest, OpRefEq,
		OpI32Eq, OpI32Ne, OpStructGet, OpStructGetS, OpStructGetU,
		OpArrayGet, OpArrayGetS, OpArrayGetU, OpSliceGet, OpMapGet:
		return true
	case OpConv:
		return in.Str == "iface.eq"
	case OpCall:
		return isReflectTypeInspectCall(in.Func) || strings.HasPrefix(in.Func, "reflect.TypeFor$")
	case OpIfaceCall:
		return isReflectTypeIfaceInspect(in)
	case OpCallRef:
		return isReflectTypeCallRefInspect(in)
	}
	return false
}

func isReflectTypeIfaceInspect(in *Instr) bool {
	if in == nil {
		return false
	}
	if isReflectTypeInspectCall(in.Func) {
		return true
	}
	if in.Global != "reflect.Type" && !strings.Contains(in.Global, "reflect.Type") &&
		!strings.Contains(in.Str, "reflect_Type") {
		return false
	}
	return isReflectTypeInspectMethod(in.Func)
}

func isReflectTypeCallRefInspect(in *Instr) bool {
	if in == nil {
		return false
	}
	name := refTypeName(in.Type)
	if name == "" {
		if r, ok := in.Type.(*Ref); ok {
			name = r.Named
		}
	}
	if !strings.Contains(name, "reflect_Type") && !strings.Contains(in.Str, "reflect_Type") {
		return false
	}
	for _, m := range reflectTypeInspectMethods {
		if strings.HasSuffix(name, "."+m) || strings.HasSuffix(in.Str, "."+m) {
			return true
		}
	}
	return false
}

var reflectTypeInspectMethods = []string{
	"Kind", "String", "Name", "PkgPath", "Size", "Align", "FieldAlign",
	"NumMethod", "NumField", "NumIn", "NumOut", "Len", "ChanDir", "Bits",
	"Comparable", "Elem", "Key", "Field", "In", "Out", "Method",
	"AssignableTo", "ConvertibleTo", "Implements", "Equal",
}

func isReflectTypeInspectMethod(name string) bool {
	for _, m := range reflectTypeInspectMethods {
		if name == m {
			return true
		}
	}
	return false
}

func typeForKeyHeld(e Expr, local, globals map[string]string) string {
	if key := typeForCallKey(e); key != "" {
		return key
	}
	switch e := e.(type) {
	case *Name:
		if e.Raw != "" {
			if k := local[e.Raw]; k != "" {
				return k
			}
		}
		if e.Var != nil {
			if k := local[e.Var.Name]; k != "" {
				return k
			}
		}
		if e.Temp != nil {
			if k := local[e.Temp.Name]; k != "" {
				return k
			}
		}
	case *Instr:
		if e.Op == OpGlobalGet && globals != nil {
			if k := globals[e.Global]; k != "" {
				return k
			}
		}
		if (e.Op == OpRefCast || e.Op == OpRefAsNonNull) && len(e.Args) == 1 {
			return typeForKeyHeld(e.Args[0], local, globals)
		}
	}
	return ""
}

func markEscapedTypeForKeys(inst map[string]bool, escaped map[string]bool) {
	for key := range escaped {
		instantiateTypeForKey(inst, key, "")
	}
}
