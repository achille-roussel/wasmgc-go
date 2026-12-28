package ir

import "fmt"

// Module is one compilation unit: types, globals, data, functions.
type Module struct {
	Types   []*TypeDef
	Globals []*Global
	Data    []*Data
	Funcs   []*Func
	// Low is false until the runtime-lowering pass finishes.
	// Codegen refuses a module that is not Low.
	Low bool
	// AssertItabs lists $go.itab.<J>.@.<C> globals that iface→iface asserts
	// may global.get. Nil means unrestricted (tests / pre-desc modules).
	AssertItabs map[string]bool
	// Filename is the source path for diagnostics (set by the parser).
	Filename string
	// DynHelperBodies holds pre-stub reflect dyn helper functions across
	// desc.Populate passes. The first pass may stub them before RuntimeOps
	// makes SliceOf/PointerTo reachable; a later pass restores the bodies.
	DynHelperBodies map[string]*Func
	// FuncPCRefs maps function-value PC ids (runtime.registerFuncPC) to
	// Go function names.
	FuncPCRefs []string
	// MapHash records map key types across desc.Populate passes, since
	// RuntimeOps replaces the high-level map ops that carry them.
	MapHash *MapHashInfo

	// Lazy name→first-index maps for LookupFunc / LookupType. Not kept in
	// sync on writes to Funcs/Types; rebuilt when slice length or backing
	// array pointer changes (see lookup.go).
	funcIndex nameIndex
	typeIndex nameIndex
}

// MapHashInfo is the set of map key types seen in a module.
type MapHashInfo struct {
	// Keys holds desc.TypeKey strings of statically known map keys.
	Keys map[string]bool
	// Unknown is set when a map access does not name its key type.
	Unknown bool
	// Aggregates holds struct/array keys given a $go.dispatchHash arm.
	Aggregates map[string]bool
}

// Global is a module-level mutable or immutable value.
type Global struct {
	Name string
	Typ  Type
	Mut  bool
	Init Expr // may be nil (zero / null)
	Pos  Pos
}

// Data is a passive data segment for array.new_data (string / []byte literals).
type Data struct {
	Name  string
	Bytes []byte
	Pos   Pos
}

// Func is one function.
type Func struct {
	Name    string
	Export  string // empty if not exported; otherwise export name
	Params  []*Var
	Results []Type
	Body    Region // typically *Seq
	// HasDispatch is set when Body contains a Dispatch region.
	HasDispatch bool
	Pos         Pos
	// GoName is the Go-style function name reported by stack traces
	// (e.g. "main.main.func1"). Empty for compiler-generated helpers,
	// which are omitted from tracebacks.
	GoName string

	// Locals collected from var declarations in the body (not including params).
	// Filled by the parser / lowerer; the verifier checks consistency.
	Locals []*Var
}

// LookupType returns the TypeDef with the given name, or nil.
// Nil-receiver behaviour matches the historical linear scan (panics).
func (m *Module) LookupType(name string) *TypeDef {
	got := m.lookupTypeIndexed(name)
	if LookupCheck {
		want := lookupTypeLinear(m.Types, name)
		if got != want {
			panic(fmt.Sprintf("LookupType(%q) index=%v linear=%v", name, got, want))
		}
	}
	return got
}

// LookupFunc returns the Func with the given name, or nil.
// Nil-receiver behaviour matches the historical linear scan (panics).
func (m *Module) LookupFunc(name string) *Func {
	got := m.lookupFuncIndexed(name)
	if LookupCheck {
		want := lookupFuncLinear(m.Funcs, name)
		if got != want {
			panic(fmt.Sprintf("LookupFunc(%q) index=%v linear=%v", name, got, want))
		}
	}
	return got
}

// LookupExport returns the first Func with the given Wasm export name, or nil.
func (m *Module) LookupExport(export string) *Func {
	if m == nil || export == "" {
		return nil
	}
	for _, f := range m.Funcs {
		if f.Export == export {
			return f
		}
	}
	return nil
}

// RunEntryName is the preferred IR name for the Wasm export "run" wrapper.
// When the program defines func run (also IR-named main.run), Finish uses
// AltRunEntryName instead so the user function is not mistaken for the entry.
const (
	RunEntryName    = "main.run"
	AltRunEntryName = "$go.run"
)

// LookupGlobal returns the Global with the given name, or nil.
func (m *Module) LookupGlobal(name string) *Global {
	for _, g := range m.Globals {
		if g.Name == name {
			return g
		}
	}
	return nil
}

// LookupData returns the Data segment with the given name, or nil.
func (m *Module) LookupData(name string) *Data {
	for _, d := range m.Data {
		if d.Name == name {
			return d
		}
	}
	return nil
}

// InternType adds t if no type of that name exists, or returns the existing one.
func (m *Module) InternType(t *TypeDef) *TypeDef {
	if existing := m.LookupType(t.Name); existing != nil {
		return existing
	}
	m.Types = append(m.Types, t)
	return t
}
