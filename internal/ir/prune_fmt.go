package ir

import "strings"

// PruneDeadFmtTypeCases blanks unreachable fmt formatting arms so DCE can
// drop strconv float helpers, fmtsort, etc. (M8 fmt hello size budget).
//
//  1. Type-switch arms in printArg / handleMethods guarded by
//     ref.eq … $go.type.KEY when KEY has no $go.itab.any.@.KEY.
//  2. Kind-switch arms in printValue (if i32.eq tag, N) for kinds whose
//     concrete types are never boxed as any in this program.
func PruneDeadFmtTypeCases(m *Module) {
	if m == nil {
		return
	}
	boxed := map[string]bool{}
	const p = "$go.itab.any.@."
	// Only itabs that export-reachability would keep (same graph as
	// PruneUnreachable). Counting every $go.itab.any.@.* global includes
	// dead fmt.Scan/time bodies and kept fmtFloat in Println("hello"); using
	// AssertItabs alone misses Stringer methods reached only via itab RefFunc
	// (abi/idata Sprintf("%g")).
	for name := range liveAnyItabGlobals(m) {
		key := strings.TrimPrefix(name, p)
		if isFmtPrinterBoxedKey(key) {
			continue
		}
		boxed[key] = true
	}
	// Concrete keys from live iface makes. Passing an interface to ...any
	// keeps the original itab (error, reflect.Type, io.Writer, …).
	for key := range liveItabTypeKeys(m) {
		if isFmtPrinterBoxedKey(key) {
			continue
		}
		boxed[key] = true
	}
	// Always keep string/bool arms — Println paths and nil formatting use them.
	boxed["string"] = true
	boxed["bool"] = true
	// printReachable: concretes boxed at user call sites (main / non-fmt).
	// reflect.Value.Interface and fmt internals keep int/[]uint8 any-itabs
	// alive even for Println("hello"); those must not keep printArg's Int
	// arms or printValue's Struct/Ptr walks.
	printReachable := userPrintedAnyKeys(m)
	for k := range printReachable {
		if isFmtPrinterBoxedKey(k) || isPanicOnlyBoxedKey(k) {
			delete(printReachable, k)
		}
	}
	printReachable["string"] = true
	printReachable["bool"] = true
	// printValue walks struct fields and array/slice/map elems via reflect
	// without boxing those constituents as any. Mark them so named Formatter
	// types ([5]byteFormatter) and float/int arms stay live.
	markBoxedStructFieldTypes(m, boxed)
	markBoxedStructFieldTypes(m, printReachable)
	for k := range printReachable {
		boxed[k] = true
	}

	liveKinds := kindsFromBoxed(m, printReachable)

	for _, f := range m.Funcs {
		switch f.Name {
		case "fmt.(*pp).printArg":
			// Type-switch arms follow user-printed concretes only.
			if f.Body != nil {
				pruneFmtRegion(f.Body, printReachable, map[string]string{}, nil)
			}
		case "fmt.(*pp).handleMethods":
			// Stringer/error/Formatter asserts need the broader boxed set.
			if f.Body != nil {
				pruneFmtRegion(f.Body, boxed, map[string]string{}, nil)
			}
		case "fmt.(*pp).printValue":
			if f.Body != nil {
				pruneFmtRegion(f.Body, boxed, map[string]string{}, liveKinds)
			}
		}
	}
}

// userPrintedAnyKeys returns concrete keys from $go.itab.any.@.* globals
// loaded in packages that call fmt.Print*/Sprint*/Fprint*. Call sites box
// ...any args, but tables like math.floatTests []any are filled in package
// init — Sprint(tt.val) then passes an already-boxed any with no new itab
// get. Scanning only Print callers misses those; scanning every non-fmt
// func reintroduces errors.init / time.init / panic helpers. Restricting to
// packages that call fmt print covers init tables without fmt.pp leakage.
func userPrintedAnyKeys(m *Module) map[string]bool {
	out := map[string]bool{}
	if m == nil {
		return out
	}
	pkgs := map[string]bool{}
	for _, f := range m.Funcs {
		if f == nil || f.Body == nil {
			continue
		}
		if isReflectOrFmtFunc(f.Name) {
			continue
		}
		if funcCallsFmtPrint(f) {
			if p := packageOfFunc(f.Name); p != "" {
				pkgs[p] = true
			}
		}
	}
	if len(pkgs) == 0 {
		return out
	}
	for _, f := range m.Funcs {
		if f == nil || f.Body == nil {
			continue
		}
		if isReflectOrFmtFunc(f.Name) {
			continue
		}
		if !pkgs[packageOfFunc(f.Name)] {
			continue
		}
		collectAnyItabKeys(f.Body, out)
	}
	return out
}

// packageOfFunc returns the Go package path prefix of an IR func name
// (math.TestFloatMinMax → math, fmt_test.TestSprintf → fmt_test).
func packageOfFunc(name string) string {
	if i := strings.IndexByte(name, '.'); i > 0 {
		return name[:i]
	}
	return ""
}

func isReflectOrFmtFunc(name string) bool {
	return strings.HasPrefix(name, "fmt.") ||
		strings.HasPrefix(name, "reflect.") ||
		strings.HasPrefix(name, "internal/reflectlite.")
}

func funcCallsFmtPrint(f *Func) bool {
	found := false
	var walk func(Region)
	var walkStmt func(Stmt)
	var walkExpr func(Expr)
	walkExpr = func(e Expr) {
		if found || e == nil {
			return
		}
		in, ok := e.(*Instr)
		if !ok {
			return
		}
		if in.Op == OpCall && isFmtPrintFunc(in.Func) {
			found = true
			return
		}
		for _, a := range in.Args {
			walkExpr(a)
		}
	}
	walkStmt = func(s Stmt) {
		if found || s == nil {
			return
		}
		switch s := s.(type) {
		case *ExprStmt:
			walkExpr(s.X)
		case *Assign:
			walkExpr(s.Rhs)
		case *Return:
			for _, e := range s.Results {
				walkExpr(e)
			}
		case Region:
			walk(s)
		}
	}
	walk = func(r Region) {
		if found || r == nil {
			return
		}
		switch r := r.(type) {
		case *Seq:
			for _, s := range r.Stmts {
				walkStmt(s)
			}
		case *Block:
			walk(r.Body)
		case *Loop:
			walk(r.Body)
		case *If:
			walkExpr(r.Cond)
			walk(r.Then)
			walk(r.Else)
		case *Switch:
			walkExpr(r.Tag)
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
	return found
}

func isFmtPrintFunc(name string) bool {
	switch name {
	case "fmt.Print", "fmt.Println", "fmt.Printf",
		"fmt.Sprint", "fmt.Sprintln", "fmt.Sprintf",
		"fmt.Fprint", "fmt.Fprintln", "fmt.Fprintf",
		"fmt.Append", "fmt.Appendln", "fmt.Appendf",
		"fmt.Errorf":
		return true
	}
	return false
}

func collectAnyItabKeys(r Region, out map[string]bool) {
	if r == nil {
		return
	}
	switch r := r.(type) {
	case *Seq:
		for _, s := range r.Stmts {
			collectAnyItabKeysStmt(s, out)
		}
	case *Block:
		collectAnyItabKeys(r.Body, out)
	case *Loop:
		collectAnyItabKeys(r.Body, out)
	case *If:
		collectAnyItabKeysExpr(r.Cond, out)
		collectAnyItabKeys(r.Then, out)
		collectAnyItabKeys(r.Else, out)
	case *Switch:
		collectAnyItabKeysExpr(r.Tag, out)
		for _, c := range r.Cases {
			collectAnyItabKeys(c.Body, out)
		}
		collectAnyItabKeys(r.Default, out)
	case *Try:
		collectAnyItabKeys(r.Body, out)
		collectAnyItabKeys(r.Handler, out)
	case *Dispatch:
		for _, arm := range r.Arms {
			collectAnyItabKeys(arm, out)
		}
	}
}

func collectAnyItabKeysStmt(s Stmt, out map[string]bool) {
	switch s := s.(type) {
	case *ExprStmt:
		collectAnyItabKeysExpr(s.X, out)
	case *Assign:
		collectAnyItabKeysExpr(s.Rhs, out)
	case *Return:
		for _, e := range s.Results {
			collectAnyItabKeysExpr(e, out)
		}
	case *Br:
		collectAnyItabKeysExpr(s.Cond, out)
		for _, e := range s.Args {
			collectAnyItabKeysExpr(e, out)
		}
	case Region:
		collectAnyItabKeys(s, out)
	}
}

func collectAnyItabKeysExpr(e Expr, out map[string]bool) {
	if e == nil {
		return
	}
	in, ok := e.(*Instr)
	if !ok {
		return
	}
	const p = "$go.itab.any.@."
	if in.Op == OpGlobalGet && strings.HasPrefix(in.Global, p) {
		out[strings.TrimPrefix(in.Global, p)] = true
	}
	for _, a := range in.Args {
		collectAnyItabKeysExpr(a, out)
	}
}

// reflect.Kind values (must match reflect package).
const (
	kindBool       = 1
	kindInt        = 2
	kindInt8       = 3
	kindInt16      = 4
	kindInt32      = 5
	kindInt64      = 6
	kindUint       = 7
	kindUint8      = 8
	kindUint16     = 9
	kindUint32     = 10
	kindUint64     = 11
	kindUintptr    = 12
	kindFloat32    = 13
	kindFloat64    = 14
	kindComplex64  = 15
	kindComplex128 = 16
	kindArray      = 17
	kindChan       = 18
	kindFunc       = 19
	kindInterface  = 20
	kindMap        = 21
	kindPtr        = 22
	kindSlice      = 23
	kindString     = 24
	kindStruct     = 25
	kindUnsafePtr  = 26
)

// markBoxedStructFieldTypes adds Go type keys for fields of boxed structs so
// printValue's Kind arms (float64, complex128, int, …) are not blanked when
// those types only appear as struct/array/slice/map constituents (never boxed
// as any themselves).
func markBoxedStructFieldTypes(m *Module, boxed map[string]bool) {
	queue := make([]string, 0, len(boxed))
	for k := range boxed {
		queue = append(queue, k)
		// Type keys like struct{C:complex128}, [2]complex128, []complex64,
		// map[K]complex128 — anonymous struct TypeDefs use $go.struct.anon.*
		// names that LookupType("$go.struct."+key) misses, so scan keys too.
		markScalarKeysFromTypeKey(k, boxed)
		markTypeKeyConstituents(k, boxed, &queue)
	}
	seen := map[string]bool{}
	for len(queue) > 0 {
		key := queue[0]
		queue = queue[1:]
		if seen[key] {
			continue
		}
		seen[key] = true
		markScalarKeysFromTypeKey(key, boxed)
		markTypeKeyConstituents(key, boxed, &queue)
		// *T boxes still need T's fields (Println of *Struct via Interface).
		structKey := strings.TrimPrefix(key, "*")
		td := m.LookupType("$go.struct." + structKey)
		if td == nil || td.Kind != TypeStruct {
			continue
		}
		for _, f := range td.Fields {
			markFmtFieldType(m, f.Type, boxed, &queue)
		}
	}
}

// markTypeKeyConstituents records named array/slice/map/pointer/chan/struct
// constituents so handleMethods keeps Formatter/Stringer arms for types that
// printValue reaches only through reflect (fmt.Printf("%v", [5]T{})).
func markTypeKeyConstituents(key string, boxed map[string]bool, queue *[]string) {
	for _, c := range typeKeyConstituents(key) {
		if c == "" || boxed[c] {
			continue
		}
		boxed[c] = true
		if queue != nil {
			*queue = append(*queue, c)
		}
	}
}

func typeKeyConstituents(key string) []string {
	var out []string
	var walk func(string)
	walk = func(k string) {
		k = strings.TrimSpace(k)
		if k == "" {
			return
		}
		switch {
		case strings.HasPrefix(k, "*"):
			elem := k[1:]
			out = append(out, elem)
			walk(elem)
		case strings.HasPrefix(k, "[]"):
			elem := k[2:]
			out = append(out, elem)
			walk(elem)
		case strings.HasPrefix(k, "["):
			rest := k[1:]
			if i := indexByteDepth0(rest, ']'); i >= 0 && i+1 < len(rest) {
				elem := rest[i+1:]
				out = append(out, elem)
				walk(elem)
			}
		case strings.HasPrefix(k, "map["):
			rest := k[4:]
			i := indexByteDepth0(rest, ']')
			if i < 0 {
				return
			}
			mk, mv := rest[:i], rest[i+1:]
			out = append(out, mk, mv)
			walk(mk)
			walk(mv)
		case strings.HasPrefix(k, "chan_"):
			elem := k[5:]
			out = append(out, elem)
			walk(elem)
		case strings.HasPrefix(k, "<-chan_"):
			elem := k[7:]
			out = append(out, elem)
			walk(elem)
		case strings.HasPrefix(k, "chan<-_"):
			elem := k[7:]
			out = append(out, elem)
			walk(elem)
		case strings.HasPrefix(k, "struct{"):
			for _, ft := range structKeyFieldTypes(k) {
				out = append(out, ft)
				walk(ft)
			}
		default:
			// Named generic / nested keys: pkg.T$arg, pkg.T$x1$outer$arg.
			if i := strings.IndexByte(k, '$'); i > 0 {
				for _, part := range splitTypeKeyArgs(k[i+1:]) {
					if strings.HasPrefix(part, "x") && len(part) > 1 && part[1] >= '0' && part[1] <= '9' {
						continue
					}
					out = append(out, part)
					walk(part)
				}
			}
		}
	}
	walk(key)
	return out
}

func structKeyFieldTypes(key string) []string {
	if !strings.HasPrefix(key, "struct{") || !strings.HasSuffix(key, "}") {
		return nil
	}
	body := key[len("struct{") : len(key)-1]
	if body == "" {
		return nil
	}
	var fields []string
	start := 0
	depth := 0
	for i := 0; i < len(body); i++ {
		switch body[i] {
		case '{', '[', '(':
			depth++
		case '}', ']', ')':
			if depth > 0 {
				depth--
			}
		case ';':
			if depth == 0 {
				fields = append(fields, body[start:i])
				start = i + 1
			}
		}
	}
	fields = append(fields, body[start:])
	var types []string
	for _, f := range fields {
		f = stripStructKeyTag(f)
		colon := indexByteDepth0(f, ':')
		if colon < 0 || colon+1 >= len(f) {
			continue
		}
		types = append(types, f[colon+1:])
	}
	return types
}

func stripStructKeyTag(field string) string {
	// Tags are encoded as _`...` with spaces replaced by _.
	if i := strings.Index(field, "_`"); i >= 0 {
		return field[:i]
	}
	return field
}

func splitTypeKeyArgs(s string) []string {
	if s == "" {
		return nil
	}
	var parts []string
	start := 0
	depth := 0
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '{', '[', '(':
			depth++
		case '}', ']', ')':
			if depth > 0 {
				depth--
			}
		case '$':
			if depth == 0 {
				parts = append(parts, s[start:i])
				start = i + 1
			}
		}
	}
	parts = append(parts, s[start:])
	return parts
}

func indexByteDepth0(s string, b byte) int {
	depth := 0
	for i := 0; i < len(s); i++ {
		c := s[i]
		if depth == 0 && c == b {
			return i
		}
		switch c {
		case '{', '[', '(':
			depth++
		case '}', ']', ')':
			if depth > 0 {
				depth--
			}
		}
	}
	return -1
}

// markScalarKeysFromTypeKey sets boxed["complex128"] / ["float64"] / … when
// those names appear inside a Go type key (field, elem, or map value).
func markScalarKeysFromTypeKey(key string, boxed map[string]bool) {
	base := strings.TrimPrefix(key, "*")
	// Longer names first so "complex128" is not confused with a prefix check
	// against "complex64".
	for _, name := range []string{
		"complex128", "complex64",
		"float64", "float32",
		"uint64", "uint32", "uint16", "uint8", "uintptr", "uint",
		"int64", "int32", "int16", "int8", "int",
		"bool", "string", "byte", "rune",
	} {
		if typeKeyMentions(base, name) {
			boxed[name] = true
		}
	}
}

// typeKeyMentions reports whether name appears as a type identifier in key
// (not as a substring of a longer identifier).
func typeKeyMentions(key, name string) bool {
	for len(key) > 0 {
		i := strings.Index(key, name)
		if i < 0 {
			return false
		}
		beforeOK := i == 0 || !isTypeKeyIdentByte(key[i-1])
		after := i + len(name)
		afterOK := after >= len(key) || !isTypeKeyIdentByte(key[after])
		if beforeOK && afterOK {
			return true
		}
		key = key[i+1:]
	}
	return false
}

func isTypeKeyIdentByte(b byte) bool {
	return b == '_' || b == '.' ||
		(b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9')
}

func markFmtFieldType(m *Module, t Type, boxed map[string]bool, queue *[]string) {
	switch t := t.(type) {
	case *NumType:
		switch t.Kind {
		case F32:
			boxed["float32"] = true
		case F64:
			boxed["float64"] = true
		case I64:
			// IR collapses int64/uint64 to i64; keep both Kind families.
			boxed["int64"] = true
			boxed["uint64"] = true
		case I32:
			boxed["int"] = true
			boxed["int32"] = true
			boxed["uint"] = true
			boxed["uint32"] = true
			boxed["uintptr"] = true
		case I8:
			boxed["int8"] = true
			boxed["uint8"] = true
			boxed["byte"] = true
		case I16:
			boxed["int16"] = true
			boxed["uint16"] = true
		}
	case *Ref:
		switch {
		case t.Named == "$go.string":
			boxed["string"] = true
		case t.Named == "$go.complex64":
			boxed["complex64"] = true
		case t.Named == "$go.complex128":
			boxed["complex128"] = true
		case strings.HasPrefix(t.Named, "$go.struct."):
			key := strings.TrimPrefix(t.Named, "$go.struct.")
			if !boxed[key] {
				boxed[key] = true
				*queue = append(*queue, key)
			}
		case strings.HasPrefix(t.Named, "$go.slice."):
			boxed["[]byte"] = true // ensures slice kind; elem handled below
			if td := m.LookupType(t.Named); td != nil {
				for _, f := range td.Fields {
					if f.Name == "data" {
						markFmtFieldType(m, f.Type, boxed, queue)
					}
				}
			}
		case strings.HasPrefix(t.Named, "$go.array.") || t.Named == "$go.bytes" || t.Named == "$go.i16s":
			boxed["array"] = true // kindsFromBoxed treats array via always-live kindArray
			if td := m.LookupType(t.Named); td != nil && td.Elem != nil {
				markFmtFieldType(m, td.Elem, boxed, queue)
			}
		case strings.HasPrefix(t.Named, "$go.box."):
			// ignore
		case t.Named == "$go.iface":
			boxed["interface"] = true
		case t.Named == "$go.hmap" || strings.HasPrefix(t.Named, "$go.hmap."):
			// Map fields erase to hmap refs; kindsFromBoxed keys on "map[".
			boxed["map["] = true
		case t.Named == "$go.chan" || strings.HasPrefix(t.Named, "$go.chan."):
			boxed["chan "] = true
		}
	}
}

// isFmtPrinterBoxedKey reports fmt printer/pool concretes that are not
// Println arguments (see desc.isFmtPrinterConcrete).
func isFmtPrinterBoxedKey(key string) bool {
	switch strings.TrimPrefix(key, "*") {
	case "fmt.pp", "fmt.fmt", "fmt.fmtFlags", "fmt.buffer":
		return true
	}
	return false
}

// isPanicOnlyBoxedKey reports runtime panic values boxed as any by
// throwPanic. They must not keep printValue's Struct/Ptr walks alive.
func isPanicOnlyBoxedKey(key string) bool {
	switch strings.TrimPrefix(key, "*") {
	case "runtime.plainError", "runtime.errorString":
		return true
	}
	return false
}

func kindsFromBoxed(m *Module, boxed map[string]bool) map[int64]bool {
	// Only keep composite kinds when a matching concrete is boxed. Always
	// keeping Ptr/Slice/Array/Struct forced printValue's full walks (and
	// fmtPointer) into fmt.Println("hello").
	live := map[int64]bool{
		0:             true, // Invalid
		kindBool:      true,
		kindString:    true,
		kindInterface: true, // nil iface / formatting
	}
	hasFloat := boxed["float32"] || boxed["float64"] ||
		boxed["*float32"] || boxed["*float64"]
	hasComplex := boxed["complex64"] || boxed["complex128"] ||
		boxed["*complex64"] || boxed["*complex128"]
	hasMap := false
	hasChan := false
	hasFunc := false
	hasInt := false
	hasUint := false
	hasPtr := false
	hasSlice := false
	hasArray := boxed["array"] // synthetic key from markFmtFieldType
	hasStruct := false
	for k := range boxed {
		if isPanicOnlyBoxedKey(k) || isFmtPrinterBoxedKey(k) {
			continue
		}
		base := strings.TrimPrefix(k, "*")
		if strings.HasPrefix(k, "*") {
			hasPtr = true
		}
		switch {
		case strings.HasPrefix(base, "map["):
			hasMap = true
		case strings.HasPrefix(base, "chan ") || strings.HasPrefix(base, "<-chan") || strings.HasPrefix(base, "chan<-"):
			hasChan = true
		case strings.HasPrefix(base, "func"):
			hasFunc = true
		case strings.HasPrefix(base, "[]"):
			hasSlice = true
		case strings.HasPrefix(base, "["):
			hasArray = true
		case strings.HasPrefix(base, "struct{") || base == "struct{}":
			hasStruct = true
		case base == "int" || base == "int8" || base == "int16" || base == "int32" || base == "int64":
			hasInt = true
		case base == "uint" || base == "uint8" || base == "uint16" || base == "uint32" || base == "uint64" || base == "uintptr" || base == "byte" || base == "rune":
			hasUint = true
		default:
			// Named struct types (main.T): confirm via $go.struct.* TypeDef
			// so errorString / plainError do not keep the struct walk.
			if m != nil {
				if td := m.LookupType("$go.struct." + base); td != nil && td.Kind == TypeStruct {
					hasStruct = true
				}
			}
		}
	}
	// *int from iter.init counts as int present.
	if boxed["*int"] || boxed["int"] {
		hasInt = true
	}
	if hasFloat {
		live[kindFloat32] = true
		live[kindFloat64] = true
	}
	if hasComplex {
		live[kindComplex64] = true
		live[kindComplex128] = true
	}
	if hasMap {
		live[kindMap] = true
	}
	if hasChan {
		live[kindChan] = true
	}
	if hasFunc {
		live[kindFunc] = true
	}
	if hasInt {
		live[kindInt] = true
		live[kindInt8] = true
		live[kindInt16] = true
		live[kindInt32] = true
		live[kindInt64] = true
	}
	if hasUint {
		live[kindUint] = true
		live[kindUint8] = true
		live[kindUint16] = true
		live[kindUint32] = true
		live[kindUint64] = true
		live[kindUintptr] = true
	}
	if hasPtr {
		live[kindPtr] = true
	}
	if hasSlice {
		live[kindSlice] = true
	}
	if hasArray {
		live[kindArray] = true
	}
	if hasStruct {
		live[kindStruct] = true
		// Zero-size [0]T / [0]struct{} fields are omitted from
		// $go.struct.* layouts (convT64_criteria / convF_criteria) but
		// still surface via reflect.Field; keep Array/Slice walks.
		live[kindArray] = true
		live[kindSlice] = true
	}
	// Array/slice %s/%q/%x/%X paths check elem.Kind()==Uint8 before
	// fmtBytes. That i32.eq shares the kind-arm shape; blanking Uint8
	// when only [N]byteFormatter (named byte) is boxed broke %s→string
	// (fmt_array_formatter e2e).
	if hasSlice || hasArray || live[kindArray] || live[kindSlice] {
		live[kindUint8] = true
	}
	live[kindUnsafePtr] = boxed["unsafe.Pointer"]
	return live
}

func pruneFmtRegion(r Region, boxed map[string]bool, typeOfVar map[string]string, liveKinds map[int64]bool) {
	if r == nil {
		return
	}
	switch r := r.(type) {
	case *Seq:
		for _, s := range r.Stmts {
			pruneFmtStmt(s, boxed, typeOfVar, liveKinds)
		}
	case *Block:
		pruneFmtRegion(r.Body, boxed, typeOfVar, liveKinds)
	case *Loop:
		pruneFmtRegion(r.Body, boxed, typeOfVar, liveKinds)
	case *If:
		cleared := false
		if key, ok := condTypeKey(r.Cond, typeOfVar); ok && !boxed[key] {
			// Drop the arm and the itab/type load in Cond so DCE can
			// collect unused error/Stringer itabs (and strconv.Quote).
			r.Then = &Seq{}
			r.Cond = &Const{Op: OpI32Const, I64: 0}
			cleared = true
		} else if liveKinds != nil {
			// Only blank arms whose tags are real reflect.Kind values
			// (1..kindUnsafePtr). Verb runes ('s'=115, 'q'=113, …) share the
			// same i32.eq / i32.or shape inside printValue; treating them as
			// kinds blanks the byte-array %s/%q/%x/%X path (TestSprintf).
			if kind, ok := condKindEq(r.Cond); ok && isReflectKind(kind) && !liveKinds[kind] {
				r.Then = &Seq{}
				r.Cond = &Const{Op: OpI32Const, I64: 0}
				cleared = true
			} else if allOrKindsDead(r.Cond, liveKinds) {
				r.Then = &Seq{}
				r.Cond = &Const{Op: OpI32Const, I64: 0}
				cleared = true
			}
		}
		if !cleared {
			pruneFmtRegion(r.Then, boxed, typeOfVar, liveKinds)
		}
		pruneFmtRegion(r.Else, boxed, typeOfVar, liveKinds)
	case *Switch:
		for i := range r.Cases {
			pruneFmtRegion(r.Cases[i].Body, boxed, typeOfVar, liveKinds)
		}
		pruneFmtRegion(r.Default, boxed, typeOfVar, liveKinds)
	case *Try:
		pruneFmtRegion(r.Body, boxed, typeOfVar, liveKinds)
		pruneFmtRegion(r.Handler, boxed, typeOfVar, liveKinds)
	case *Dispatch:
		for _, arm := range r.Arms {
			pruneFmtRegion(arm, boxed, typeOfVar, liveKinds)
		}
	}
}

func pruneFmtStmt(s Stmt, boxed map[string]bool, typeOfVar map[string]string, liveKinds map[int64]bool) {
	switch s := s.(type) {
	case *Assign:
		noteTypeEqAssign(s, typeOfVar)
		if r, ok := s.Rhs.(Region); ok {
			pruneFmtRegion(r, boxed, typeOfVar, liveKinds)
		}
	case Region:
		pruneFmtRegion(s, boxed, typeOfVar, liveKinds)
	}
}

func regionStmts(r Region) []Stmt {
	if r == nil {
		return nil
	}
	if seq, ok := r.(*Seq); ok {
		return seq.Stmts
	}
	return []Stmt{r}
}

func noteTypeEqAssign(s *Assign, typeOfVar map[string]string) {
	if len(s.Lhs) != 1 {
		return
	}
	dst := destName(s.Lhs[0])
	if dst == "" {
		return
	}
	if key, ok := typeKeyFromExpr(s.Rhs); ok {
		typeOfVar[dst] = key
		return
	}
	if n, ok := s.Rhs.(*Name); ok {
		src := nameKey(n)
		if key, ok := typeOfVar[src]; ok {
			typeOfVar[dst] = key
		}
	}
}

func destName(d Dest) string {
	if d.Var != nil {
		return d.Var.Name
	}
	if d.Temp != nil {
		return d.Temp.Name
	}
	return d.Name
}

func nameKey(n *Name) string {
	if n.Var != nil {
		return n.Var.Name
	}
	if n.Temp != nil {
		return n.Temp.Name
	}
	return n.Raw
}

func condTypeKey(cond Expr, typeOfVar map[string]string) (string, bool) {
	if n, ok := cond.(*Name); ok {
		if key, ok := typeOfVar[nameKey(n)]; ok {
			return key, true
		}
	}
	if key, ok := typeKeyFromExpr(cond); ok {
		return key, true
	}
	return "", false
}

func typeKeyFromExpr(e Expr) (string, bool) {
	in, ok := e.(*Instr)
	if !ok {
		return "", false
	}
	if in.Op == OpRefEq {
		for _, a := range in.Args {
			if k, ok := typeGlobalKey(a); ok {
				return k, true
			}
		}
	}
	if in.Op == OpI32Eqz || in.Op == OpI32Eq || in.Op == OpI32Ne {
		for _, a := range in.Args {
			if k, ok := typeKeyFromExpr(a); ok {
				return k, true
			}
		}
	}
	return "", false
}

func typeGlobalKey(e Expr) (string, bool) {
	switch e := e.(type) {
	case *Instr:
		if e.Op == OpGlobalGet && strings.HasPrefix(e.Global, "$go.type.") {
			return strings.TrimPrefix(e.Global, "$go.type."), true
		}
		// Error/Stringer type switches compare itab type pointers:
		// global.get $go.itab.error.@.*time.ParseError
		if e.Op == OpGlobalGet && strings.HasPrefix(e.Global, "$go.itab.") {
			if i := strings.Index(e.Global, ".@."); i >= 0 {
				return e.Global[i+3:], true
			}
		}
		for _, a := range e.Args {
			if k, ok := typeGlobalKey(a); ok {
				return k, true
			}
		}
	}
	return "", false
}

// condKindEq matches `i32.eq tag, N` or `i32.or (i32.eq tag, A) (i32.eq tag, B)…`
// used by printValue's kind cascade. Returns a single kind when Cond is a
// plain equality; for or-chains returns the first kind (caller checks each
// via recursive prune on nested ifs — or-chains are one if for int family).
func condKindEq(cond Expr) (int64, bool) {
	in, ok := cond.(*Instr)
	if !ok {
		return 0, false
	}
	if in.Op == OpI32Eq && len(in.Args) == 2 {
		if c, ok := constI32(in.Args[1]); ok {
			return c, true
		}
		if c, ok := constI32(in.Args[0]); ok {
			return c, true
		}
	}
	// i32.or of several i32.eq tag, K — if ANY kind in the or is live we
	// must keep the arm. Return ok=false so we don't clear; a dedicated
	// helper clears only when ALL or'd kinds are dead.
	if in.Op == OpI32Or {
		kinds := collectOrKinds(in)
		if len(kinds) == 0 {
			return 0, false
		}
		// Signal "or-chain" by returning a sentinel; handled in prune via
		// allOrKindsDead.
		return -1, false
	}
	return 0, false
}

func allOrKindsDead(cond Expr, liveKinds map[int64]bool) bool {
	in, ok := cond.(*Instr)
	if !ok || in.Op != OpI32Or {
		return false
	}
	kinds := collectOrKinds(in)
	if len(kinds) == 0 {
		return false
	}
	// Verb/int switches use the same i32.or(eq…) shape. If any tag is
	// outside the reflect.Kind range, this is not a kind cascade — keep it.
	for _, k := range kinds {
		if !isReflectKind(k) {
			return false
		}
	}
	for _, k := range kinds {
		if liveKinds[k] {
			return false
		}
	}
	return true
}

// isReflectKind reports whether n is a reflect.Kind discriminant (Invalid=0
// through UnsafePointer=26). Fmt verb runes and other int switches use larger
// constants and must not be pruned as dead kinds.
func isReflectKind(n int64) bool {
	return n >= 0 && n <= kindUnsafePtr
}

func collectOrKinds(in *Instr) []int64 {
	var out []int64
	var walk func(Expr)
	walk = func(e Expr) {
		in, ok := e.(*Instr)
		if !ok {
			return
		}
		if in.Op == OpI32Or {
			for _, a := range in.Args {
				walk(a)
			}
			return
		}
		if in.Op == OpI32Eq && len(in.Args) == 2 {
			if c, ok := constI32(in.Args[1]); ok {
				out = append(out, c)
				return
			}
			if c, ok := constI32(in.Args[0]); ok {
				out = append(out, c)
			}
		}
	}
	walk(in)
	return out
}

func constI32(e Expr) (int64, bool) {
	switch e := e.(type) {
	case *Const:
		if e.Op == OpI32Const {
			return e.I64, true
		}
	}
	return 0, false
}
