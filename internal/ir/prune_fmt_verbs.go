package ir

import (
	"strings"
	"unicode/utf8"
)

// PruneDeadFmtVerbs blanks fmt verb-switch arms and flag branches that this
// program cannot reach. Print/Println/Fprint/Fprintln only ever pass verb
// 'v' (118); when no Printf-family entry is live, other verbs and format
// flags (sharpV, plusV, …) are dead. That drops strconv.Quote /
// appendEscapedRune and the IsPrint unicode tables from fmt.Println("hello").
func PruneDeadFmtVerbs(m *Module) {
	if m == nil {
		return
	}
	liveVerb := map[int64]bool{}
	hasPrintf := false
	flagsEverSet := map[string]bool{} // field name → set somewhere

	// Scan only export-reachable funcs. fmt.(*pp).doPrintf is still in the
	// module when this pass runs (DCE is later) even for Println-only
	// programs; treating mere presence as "has Printf" kept %q/%x/%c arms.
	liveFn, _ := reachableFromExports(m)
	scanAll := len(liveFn) == 0
	for _, f := range m.Funcs {
		if !scanAll && !liveFn[f.Name] {
			continue
		}
		switch f.Name {
		case "fmt.Printf", "fmt.Sprintf", "fmt.Fprintf", "fmt.Appendf",
			"fmt.Errorf", "fmt.(*pp).doPrintf":
			hasPrintf = true
		}
		if isPrintfFamilyFunc(f.Name) {
			hasPrintf = true
		}
		// Value-copy helpers store every fmtFlags field; that is not a
		// format-string write. Counting them kept sharpV/%#v arms live.
		if !strings.HasPrefix(f.Name, "$go.vcopy.") && !strings.HasPrefix(f.Name, "$go.vclone.") {
			collectFmtFlagSets(f.Body, flagsEverSet)
		}
		// Constant verbs inside fmt itself (printArg's call fmtPointer(..., 'p'))
		// are not user format verbs — scanning them kept %p/%x arms in Println.
		if !strings.HasPrefix(f.Name, "fmt.") {
			collectPrintArgVerbs(f.Body, liveVerb)
		}
	}
	// Taking fmt.Sprintf (etc.) as a value lowers to ref.func of the $clos
	// wrapper and an indirect call_ref. Those calls are invisible to the
	// direct-call scan, so Println-only and constant-format pruning must
	// both stay off.
	if moduleTakesPrintfFamilyValue(m, liveFn, scanAll) {
		hasPrintf = true
	}
	if hasPrintf {
		// When every live Printf-family call has a constant format, keep
		// only the verbs and flags those strings can produce. A non-constant
		// format (m8_fmt_float's verb+"\\n") stays fully conservative.
		formats, unknown := collectConstPrintfFormats(m, liveFn, scanAll)
		if unknown || len(formats) == 0 {
			return
		}
		liveVerb = map[int64]bool{}
		flagsEverSet = map[string]bool{}
		for _, format := range formats {
			scanFmtFormat(format, liveVerb, flagsEverSet)
		}
		for _, f := range m.Funcs {
			if !scanAll && !liveFn[f.Name] {
				continue
			}
			if strings.HasPrefix(f.Name, "fmt.") {
				continue
			}
			collectPrintArgVerbs(f.Body, liveVerb)
		}
		// Always keep 'v': Print/Println hardcode it, and badVerb re-enters
		// printArg with verb 'v'. Skipping fmt.* verb collection above would
		// otherwise leave only format verbs (e.g. %q) and blank fmtString's
		// 'v' arm → badVerb ↔ printArg recursion.
		liveVerb[int64('v')] = true
		for _, f := range m.Funcs {
			switch f.Name {
			case "fmt.(*pp).fmtString", "fmt.(*pp).fmtBool", "fmt.(*pp).fmtInteger",
				"fmt.(*pp).fmtBytes", "fmt.(*pp).fmtPointer", "fmt.(*pp).printArg",
				"fmt.(*pp).printValue", "fmt.(*fmt).fmtInteger":
				if f.Body != nil {
					pruneVerbRegion(f.Body, liveVerb, flagsEverSet)
				}
			}
		}
		return
	}
	if len(liveVerb) == 0 {
		liveVerb[int64('v')] = true
	}
	// Println paths always use 'v'; keep 'T' only if observed.
	for _, f := range m.Funcs {
		switch f.Name {
		case "fmt.(*pp).fmtString", "fmt.(*pp).fmtBool", "fmt.(*pp).fmtInteger",
			"fmt.(*pp).fmtBytes", "fmt.(*pp).fmtPointer", "fmt.(*pp).printArg",
			"fmt.(*pp).printValue", "fmt.(*fmt).fmtInteger":
			if f.Body != nil {
				pruneVerbRegion(f.Body, liveVerb, flagsEverSet)
			}
		}
	}
}

func collectPrintArgVerbs(r Region, live map[int64]bool) {
	if r == nil {
		return
	}
	switch r := r.(type) {
	case *Seq:
		for _, s := range r.Stmts {
			collectPrintArgVerbsStmt(s, live)
		}
	case *Block:
		collectPrintArgVerbs(r.Body, live)
	case *Loop:
		collectPrintArgVerbs(r.Body, live)
	case *If:
		collectPrintArgVerbs(r.Then, live)
		collectPrintArgVerbs(r.Else, live)
	case *Switch:
		for _, c := range r.Cases {
			collectPrintArgVerbs(c.Body, live)
		}
		collectPrintArgVerbs(r.Default, live)
	case *Try:
		collectPrintArgVerbs(r.Body, live)
		collectPrintArgVerbs(r.Handler, live)
	case *Dispatch:
		for _, arm := range r.Arms {
			collectPrintArgVerbs(arm, live)
		}
	}
}

func collectPrintArgVerbsStmt(s Stmt, live map[int64]bool) {
	switch s := s.(type) {
	case *ExprStmt:
		notePrintArgVerb(s.X, live)
	case *Assign:
		notePrintArgVerb(s.Rhs, live)
	case Region:
		collectPrintArgVerbs(s, live)
	}
}

func notePrintArgVerb(e Expr, live map[int64]bool) {
	in, ok := e.(*Instr)
	if !ok {
		return
	}
	if in.Op == OpCall {
		switch in.Func {
		case "fmt.(*pp).printArg", "fmt.(*pp).printValue",
			"fmt.(*pp).fmtString", "fmt.(*pp).fmtBool",
			"fmt.(*pp).fmtInteger", "fmt.(*pp).fmtBytes",
			"fmt.(*pp).fmtPointer":
			if len(in.Args) >= 1 {
				// verb is last arg for these.
				if c, ok := constI32(in.Args[len(in.Args)-1]); ok {
					live[c] = true
				}
			}
		}
	}
	for _, a := range in.Args {
		notePrintArgVerb(a, live)
	}
}

func collectFmtFlagSets(r Region, set map[string]bool) {
	if r == nil {
		return
	}
	switch r := r.(type) {
	case *Seq:
		for _, s := range r.Stmts {
			collectFmtFlagSetsStmt(s, set)
		}
	case *Block:
		collectFmtFlagSets(r.Body, set)
	case *Loop:
		collectFmtFlagSets(r.Body, set)
	case *If:
		collectFmtFlagSets(r.Then, set)
		collectFmtFlagSets(r.Else, set)
	case *Switch:
		for _, c := range r.Cases {
			collectFmtFlagSets(c.Body, set)
		}
		collectFmtFlagSets(r.Default, set)
	case *Try:
		collectFmtFlagSets(r.Body, set)
		collectFmtFlagSets(r.Handler, set)
	case *Dispatch:
		for _, arm := range r.Arms {
			collectFmtFlagSets(arm, set)
		}
	}
}

func collectFmtFlagSetsStmt(s Stmt, set map[string]bool) {
	switch s := s.(type) {
	case *ExprStmt:
		noteFlagSet(s.X, set)
	case *Assign:
		noteFlagSet(s.Rhs, set)
	case Region:
		collectFmtFlagSets(s, set)
	}
}

func noteFlagSet(e Expr, set map[string]bool) {
	in, ok := e.(*Instr)
	if !ok {
		return
	}
	if in.Op == OpStructSet && len(in.Args) >= 2 {
		// struct.set $go.struct.fmt.fmtFlags FIELD obj, val
		if t, ok := in.Type.(*Ref); ok && strings.Contains(t.Named, "fmtFlags") {
			if in.Field != "" {
				set[in.Field] = true
			}
		}
		// Some emitters put field name in a string immediate.
		if in.Str != "" && strings.Contains(typeName(in.Type), "fmtFlags") {
			set[in.Str] = true
		}
	}
	for _, a := range in.Args {
		noteFlagSet(a, set)
	}
}

func typeName(t Type) string {
	if t == nil {
		return ""
	}
	if r, ok := t.(*Ref); ok {
		return r.Named
	}
	return t.String()
}

func pruneVerbRegion(r Region, liveVerb map[int64]bool, flags map[string]bool) {
	if r == nil {
		return
	}
	switch r := r.(type) {
	case *Seq:
		out := make([]Stmt, 0, len(r.Stmts))
		for _, s := range r.Stmts {
			if iff, ok := s.(*If); ok {
				out = append(out, foldVerbIf(iff, liveVerb, flags)...)
				continue
			}
			if reg, ok := s.(Region); ok {
				pruneVerbRegion(reg, liveVerb, flags)
			}
			out = append(out, s)
		}
		r.Stmts = out
	case *Block:
		pruneVerbRegion(r.Body, liveVerb, flags)
	case *Loop:
		pruneVerbRegion(r.Body, liveVerb, flags)
	case *If:
		// Not in a Seq: force else-only when dead.
		if verbOrFlagDead(r.Cond, liveVerb, flags) {
			pruneVerbRegion(r.Else, liveVerb, flags)
			r.Cond = &Const{Op: OpI32Const, I64: 1}
			r.Then = r.Else
			r.Else = &Seq{}
			return
		}
		pruneVerbRegion(r.Then, liveVerb, flags)
		pruneVerbRegion(r.Else, liveVerb, flags)
	case *Switch:
		for i := range r.Cases {
			pruneVerbRegion(r.Cases[i].Body, liveVerb, flags)
		}
		pruneVerbRegion(r.Default, liveVerb, flags)
	case *Try:
		pruneVerbRegion(r.Body, liveVerb, flags)
		pruneVerbRegion(r.Handler, liveVerb, flags)
	case *Dispatch:
		for _, arm := range r.Arms {
			pruneVerbRegion(arm, liveVerb, flags)
		}
	}
}

func foldVerbIf(iff *If, liveVerb map[int64]bool, flags map[string]bool) []Stmt {
	// Verb-code arms: if i32.eq tag, 'q' → keep else cascade.
	if kind, ok := condKindEq(iff.Cond); ok && kind > 32 && !liveVerb[kind] {
		pruneVerbRegion(iff.Else, liveVerb, flags)
		return regionStmts(iff.Else)
	}
	// i32.or (i32.eq verb, 'o') (i32.eq verb, 'O') — drop when every verb is dead.
	if allOrVerbsDead(iff.Cond, liveVerb) {
		pruneVerbRegion(iff.Else, liveVerb, flags)
		return regionStmts(iff.Else)
	}
	// Direct flag reads: if struct.get … sharpV { A } else { B }.
	// Only when the flag field is never written. Do not touch `if scL2`
	// name-conds that assign sc2 = plusV/sharpV — those must stay.
	if field, ok := condFlagGet(iff.Cond); ok && !flags[field] {
		pruneVerbRegion(iff.Else, liveVerb, flags)
		return regionStmts(iff.Else)
	}
	pruneVerbRegion(iff.Then, liveVerb, flags)
	pruneVerbRegion(iff.Else, liveVerb, flags)
	return []Stmt{iff}
}

func verbOrFlagDead(cond Expr, liveVerb map[int64]bool, flags map[string]bool) bool {
	if kind, ok := condKindEq(cond); ok && kind > 32 && !liveVerb[kind] {
		return true
	}
	if allOrVerbsDead(cond, liveVerb) {
		return true
	}
	if field, ok := condFlagGet(cond); ok && !flags[field] {
		return true
	}
	return false
}

// allOrVerbsDead reports i32.or(i32.eq tag, C…) where every C is a fmt verb
// rune (>32) absent from liveVerb. Kind or-chains (1..26) return false.
func allOrVerbsDead(cond Expr, liveVerb map[int64]bool) bool {
	in, ok := cond.(*Instr)
	if !ok || in.Op != OpI32Or {
		return false
	}
	kinds := collectOrKinds(in)
	if len(kinds) == 0 {
		return false
	}
	for _, k := range kinds {
		if k <= 32 {
			return false
		}
		if liveVerb[k] {
			return false
		}
	}
	return true
}

// condFlagGet matches `struct.get $go.struct.fmt.fmtFlags FIELD …` used as if cond.
func condFlagGet(cond Expr) (string, bool) {
	in, ok := cond.(*Instr)
	if !ok {
		return "", false
	}
	if in.Op == OpStructGet {
		tn := typeName(in.Type)
		if strings.Contains(tn, "fmtFlags") || strings.Contains(tn, "fmt.fmt") {
			if in.Field != "" {
				return in.Field, true
			}
			if in.Str != "" {
				return in.Str, true
			}
		}
		// Nested: struct.get fmtFlags (struct.get fmt (struct.get pp fmt p))
	}
	// Walk: if cond is struct.get of a flags field through nested gets.
	return flagFieldFromGet(cond)
}

func flagFieldFromGet(e Expr) (string, bool) {
	in, ok := e.(*Instr)
	if !ok || in.Op != OpStructGet {
		return "", false
	}
	field := in.Field
	if field == "" {
		field = in.Str
	}
	switch field {
	case "sharpV", "plusV", "sharp", "plus", "minus", "space", "zero",
		"widthPresent", "precPresent", "plusSafe":
		return field, true
	}
	return "", false
}

func isPrintfFamilyFunc(name string) bool {
	name = strings.TrimSuffix(name, "$clos")
	switch name {
	case "fmt.Printf", "fmt.Sprintf", "fmt.Fprintf", "fmt.Appendf", "fmt.Errorf":
		return true
	}
	return false
}

// moduleTakesPrintfFamilyValue reports a non-direct reference to a
// Printf-family function: ref.func of the function or its $clos wrapper,
// including global initializers.
func moduleTakesPrintfFamilyValue(m *Module, liveFn map[string]bool, scanAll bool) bool {
	if m == nil {
		return false
	}
	found := false
	var walkExpr func(Expr)
	walkExpr = func(e Expr) {
		if found || e == nil {
			return
		}
		in, ok := e.(*Instr)
		if !ok {
			return
		}
		if in.Op == OpRefFunc && isPrintfFamilyFunc(in.Func) {
			found = true
			return
		}
		for _, a := range in.Args {
			walkExpr(a)
		}
	}
	var walkRegion func(Region)
	walkRegion = func(r Region) {
		if found || r == nil {
			return
		}
		switch r := r.(type) {
		case *Seq:
			for _, s := range r.Stmts {
				walkPrintfValueStmt(s, walkExpr, walkRegion)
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
		if !scanAll && !liveFn[f.Name] {
			continue
		}
		walkRegion(f.Body)
		if found {
			return true
		}
	}
	for _, g := range m.Globals {
		if g == nil {
			continue
		}
		walkExpr(g.Init)
		if found {
			return true
		}
	}
	return found
}

func walkPrintfValueStmt(s Stmt, walkExpr func(Expr), walkRegion func(Region)) {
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
	case Region:
		walkRegion(s)
	}
}

func collectConstPrintfFormats(m *Module, liveFn map[string]bool, scanAll bool) ([]string, bool) {
	if moduleTakesPrintfFamilyValue(m, liveFn, scanAll) {
		return nil, true
	}
	var formats []string
	unknown := false
	for _, f := range m.Funcs {
		if !scanAll && !liveFn[f.Name] {
			continue
		}
		// fmt.Printf forwards its format parameter to Fprintf; only
		// callers outside package fmt carry the user's format string.
		if strings.HasPrefix(f.Name, "fmt.") {
			continue
		}
		locs := constStringsInFunc(m, f)
		collectPrintfCalls(m, f.Body, locs, &formats, &unknown)
		if unknown {
			return nil, true
		}
	}
	return formats, unknown
}

func collectPrintfCalls(m *Module, r Region, locs map[string]string, formats *[]string, unknown *bool) {
	if r == nil || *unknown {
		return
	}
	switch r := r.(type) {
	case *Seq:
		for _, s := range r.Stmts {
			collectPrintfCallsStmt(m, s, locs, formats, unknown)
		}
	case *Block:
		collectPrintfCalls(m, r.Body, locs, formats, unknown)
	case *Loop:
		collectPrintfCalls(m, r.Body, locs, formats, unknown)
	case *If:
		collectPrintfCallsExpr(m, r.Cond, locs, formats, unknown)
		collectPrintfCalls(m, r.Then, locs, formats, unknown)
		collectPrintfCalls(m, r.Else, locs, formats, unknown)
	case *Switch:
		collectPrintfCallsExpr(m, r.Tag, locs, formats, unknown)
		for _, c := range r.Cases {
			collectPrintfCalls(m, c.Body, locs, formats, unknown)
		}
		collectPrintfCalls(m, r.Default, locs, formats, unknown)
	case *Try:
		collectPrintfCalls(m, r.Body, locs, formats, unknown)
		collectPrintfCalls(m, r.Handler, locs, formats, unknown)
	case *Dispatch:
		for _, arm := range r.Arms {
			collectPrintfCalls(m, arm, locs, formats, unknown)
		}
	}
}

func collectPrintfCallsStmt(m *Module, s Stmt, locs map[string]string, formats *[]string, unknown *bool) {
	switch s := s.(type) {
	case *ExprStmt:
		collectPrintfCallsExpr(m, s.X, locs, formats, unknown)
	case *Assign:
		collectPrintfCallsExpr(m, s.Rhs, locs, formats, unknown)
	case *Return:
		for _, e := range s.Results {
			collectPrintfCallsExpr(m, e, locs, formats, unknown)
		}
	case Region:
		collectPrintfCalls(m, s, locs, formats, unknown)
	}
}

func collectPrintfCallsExpr(m *Module, e Expr, locs map[string]string, formats *[]string, unknown *bool) {
	in, ok := e.(*Instr)
	if !ok {
		return
	}
	if in.Op == OpRefFunc && isPrintfFamilyFunc(in.Func) {
		*unknown = true
		return
	}
	if in.Op == OpCall {
		idx := -1
		switch in.Func {
		case "fmt.Printf", "fmt.Sprintf", "fmt.Errorf":
			idx = 0
		case "fmt.Fprintf", "fmt.Appendf":
			idx = 1
		}
		if idx >= 0 {
			if idx >= len(in.Args) {
				*unknown = true
				return
			}
			s, ok := constStringExpr(m, in.Args[idx], locs)
			if !ok {
				*unknown = true
				return
			}
			*formats = append(*formats, s)
		}
	}
	for _, a := range in.Args {
		collectPrintfCallsExpr(m, a, locs, formats, unknown)
	}
}

func constStringsInFunc(m *Module, f *Func) map[string]string {
	out := map[string]string{}
	dataOf := map[string]string{} // temp → data segment from array.new_data
	conflict := map[string]bool{}
	var walk func(Region)
	walk = func(r Region) {
		if r == nil {
			return
		}
		switch r := r.(type) {
		case *Seq:
			for _, s := range r.Stmts {
				if a, ok := s.(*Assign); ok && len(a.Lhs) == 1 {
					name := destName(a.Lhs[0])
					if name != "" {
						if in, ok := a.Rhs.(*Instr); ok && in.Op == OpArrayNewData && in.Data != "" {
							dataOf[name] = in.Data
						}
						if str, ok := constStringExprData(m, a.Rhs, out, dataOf); ok {
							if prev, exists := out[name]; exists && prev != str {
								conflict[name] = true
							}
							out[name] = str
						} else if _, exists := out[name]; exists {
							conflict[name] = true
						}
					}
				}
				if reg, ok := s.(Region); ok {
					walk(reg)
				}
			}
		case *Block:
			walk(r.Body)
		case *Loop:
			walk(r.Body)
		case *If:
			walk(r.Then)
			walk(r.Else)
		case *Switch:
			for _, c := range r.Cases {
				walk(c.Body)
			}
			walk(r.Default)
		case *Try:
			walk(r.Body)
			walk(r.Handler)
		case *Dispatch:
			for _, arm := range r.Arms {
				walk(arm)
			}
		}
	}
	walk(f.Body)
	for name := range conflict {
		delete(out, name)
	}
	return out
}

func constStringExpr(m *Module, e Expr, locs map[string]string) (string, bool) {
	return constStringExprData(m, e, locs, nil)
}

func constStringExprData(m *Module, e Expr, locs map[string]string, dataOf map[string]string) (string, bool) {
	switch e := e.(type) {
	case *Const:
		if e.Op == OpStringLit {
			return e.Str, true
		}
	case *Name:
		if locs == nil {
			return "", false
		}
		s, ok := locs[nameKey(e)]
		return s, ok
	case *Instr:
		if e.Op == OpStringLit {
			return e.Str, true
		}
		if e.Op == OpStructNew && len(e.Args) >= 3 {
			seg := ""
			switch data := e.Args[0].(type) {
			case *Instr:
				if data.Op == OpArrayNewData {
					seg = data.Data
				}
			case *Name:
				if dataOf != nil {
					seg = dataOf[nameKey(data)]
				}
			}
			if seg == "" {
				return "", false
			}
			off, ok1 := constI32(e.Args[1])
			n, ok2 := constI32(e.Args[2])
			if !ok1 || !ok2 || off < 0 || n < 0 {
				return "", false
			}
			d := m.LookupData(seg)
			if d == nil || int(off+n) > len(d.Bytes) {
				return "", false
			}
			return string(d.Bytes[off : off+n]), true
		}
	}
	return "", false
}

func scanFmtFormat(format string, verbs map[int64]bool, flags map[string]bool) {
	for i := 0; i < len(format); {
		if format[i] != '%' {
			i++
			continue
		}
		i++
		if i >= len(format) {
			return
		}
		if format[i] == '%' {
			i++
			continue
		}
		sharp, plus := false, false
		for i < len(format) {
			switch format[i] {
			case '#':
				sharp = true
				flags["sharp"] = true
			case '0':
				flags["zero"] = true
			case '+':
				plus = true
				flags["plus"] = true
			case '-':
				flags["minus"] = true
			case ' ':
				flags["space"] = true
			default:
				goto flagsDone
			}
			i++
		}
	flagsDone:
		if i < len(format) && format[i] == '[' {
			for i < len(format) && format[i] != ']' {
				i++
			}
			if i < len(format) {
				i++
			}
		}
		if i < len(format) && format[i] == '*' {
			flags["widthPresent"] = true
			i++
			if i < len(format) && format[i] == '[' {
				for i < len(format) && format[i] != ']' {
					i++
				}
				if i < len(format) {
					i++
				}
			}
		} else {
			start := i
			for i < len(format) && format[i] >= '0' && format[i] <= '9' {
				i++
			}
			if i > start {
				flags["widthPresent"] = true
			}
		}
		if i < len(format) && format[i] == '.' {
			flags["precPresent"] = true
			i++
			if i < len(format) && format[i] == '*' {
				i++
				if i < len(format) && format[i] == '[' {
					for i < len(format) && format[i] != ']' {
						i++
					}
					if i < len(format) {
						i++
					}
				}
			} else {
				for i < len(format) && format[i] >= '0' && format[i] <= '9' {
					i++
				}
			}
		}
		if i < len(format) && format[i] == '[' {
			for i < len(format) && format[i] != ']' {
				i++
			}
			if i < len(format) {
				i++
			}
		}
		if i >= len(format) {
			return
		}
		r, size := utf8.DecodeRuneInString(format[i:])
		i += size
		verbs[int64(r)] = true
		if r == 'v' || r == 'w' {
			if sharp {
				flags["sharpV"] = true
			}
			if plus {
				flags["plusV"] = true
			}
		}
	}
}
