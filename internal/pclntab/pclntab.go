// Package pclntab encodes a compact PC/line table for wasmgc modules.
//
// The table is stored in a custom section named "wasmgc.pclntab". After
// wasm-opt, the table is rebuilt from a Binaryen source map because unknown
// custom sections may be dropped.
package pclntab

import (
	"fmt"
	"sort"

	"github.com/achille-roussel/wasmgc-go/internal/wasm"
)

const (
	magic0   = 'W'
	magic1   = 'P'
	magic2   = 'C'
	magic3   = 'L'
	version1 = 1

	// SectionName is the Wasm custom-section name for an encoded Table.
	SectionName = "wasmgc.pclntab"
)

// PCEntry is one program-counter to source mapping.
type PCEntry struct {
	Offset   uint32 // module-relative Wasm byte offset
	FuncName string
	File     string
	Line     int
}

// FuncRange is the Wasm byte range of one function body.
type FuncRange struct {
	Name     string
	EntryOff uint32 // first byte of function body instructions (module-relative)
	EndOff   uint32 // exclusive
	File     string
	Line     int // entry / defer-return line (closing brace //line-aware)
}

// Table is a decoded pclntab.
type Table struct {
	Funcs []FuncRange
	PCs   []PCEntry // sorted by Offset ascending; deterministic
}

// StackIntrospectionFuncs are runtime entry points that need a pclntab.
// runtime.FuncForPC alone does not force pclntab (reflect uses synthetic PCs).
// debug.Stack and PrintStack call runtime.Stack, so listing Stack is enough.
var StackIntrospectionFuncs = []string{
	"runtime.Caller",
	"runtime.Callers",
	"runtime.CallersFrames",
	"runtime.Stack",
}

// ModuleNeedsPCLN reports whether a module that uses stack introspection
// needs a pclntab custom section.
func ModuleNeedsPCLN(hasCaller bool) bool {
	return hasCaller
}

// AppendCustomSection appends a Wasm custom section to an already-encoded module.
// Custom sections at the end do not shift code offsets.
func AppendCustomSection(wasmBytes []byte, name string, payload []byte) []byte {
	return wasm.AppendCustomSection(wasmBytes, name, payload)
}

// Encode serializes t into the wasmgc.pclntab custom-section payload.
// Encoding is deterministic: strings, funcs, and PCs are sorted.
func Encode(t *Table) []byte {
	if t == nil {
		t = &Table{}
	}
	funcs := append([]FuncRange(nil), t.Funcs...)
	pcs := append([]PCEntry(nil), t.PCs...)
	sortFuncs(funcs)
	sortPCs(pcs)

	strs := collectStrings(funcs, pcs)
	idx := make(map[string]uint32, len(strs))
	for i, s := range strs {
		idx[s] = uint32(i)
	}

	buf := []byte{magic0, magic1, magic2, magic3, version1}
	buf = wasm.AppendU32(buf, uint32(len(strs)))
	for _, s := range strs {
		buf = wasm.AppendU32(buf, uint32(len(s)))
		buf = append(buf, s...)
	}

	buf = wasm.AppendU32(buf, uint32(len(funcs)))
	for _, f := range funcs {
		buf = wasm.AppendU32(buf, idx[f.Name])
		buf = wasm.AppendU32(buf, f.EntryOff)
		buf = wasm.AppendU32(buf, f.EndOff)
		buf = wasm.AppendU32(buf, idx[f.File])
		buf = wasm.AppendU32(buf, lineU32(f.Line))
	}

	buf = wasm.AppendU32(buf, uint32(len(pcs)))
	var prev uint32
	for i, pc := range pcs {
		off := pc.Offset
		if i == 0 {
			buf = wasm.AppendU32(buf, off)
		} else {
			buf = wasm.AppendU32(buf, off-prev)
		}
		prev = off
		buf = wasm.AppendU32(buf, idx[pc.File])
		buf = wasm.AppendU32(buf, lineU32(pc.Line))
		buf = wasm.AppendU32(buf, funcIndex(funcs, pc))
	}
	return buf
}

// Decode parses a wasmgc.pclntab payload produced by Encode.
func Decode(b []byte) (*Table, error) {
	if len(b) < 5 {
		return nil, fmt.Errorf("pclntab: truncated header")
	}
	if b[0] != magic0 || b[1] != magic1 || b[2] != magic2 || b[3] != magic3 {
		return nil, fmt.Errorf("pclntab: bad magic")
	}
	if b[4] != version1 {
		return nil, fmt.Errorf("pclntab: unsupported version %d", b[4])
	}
	r := reader{b: b[5:]}

	nstrings, err := r.uleb()
	if err != nil {
		return nil, err
	}
	strs := make([]string, nstrings)
	for i := range strs {
		s, err := r.str()
		if err != nil {
			return nil, err
		}
		strs[i] = s
	}

	nfuncs, err := r.uleb()
	if err != nil {
		return nil, err
	}
	funcs := make([]FuncRange, nfuncs)
	for i := range funcs {
		nameIdx, err := r.uleb()
		if err != nil {
			return nil, err
		}
		entry, err := r.uleb()
		if err != nil {
			return nil, err
		}
		end, err := r.uleb()
		if err != nil {
			return nil, err
		}
		fileIdx, err := r.uleb()
		if err != nil {
			return nil, err
		}
		line, err := r.uleb()
		if err != nil {
			return nil, err
		}
		name, err := strAt(strs, nameIdx)
		if err != nil {
			return nil, err
		}
		file, err := strAt(strs, fileIdx)
		if err != nil {
			return nil, err
		}
		funcs[i] = FuncRange{
			Name:     name,
			EntryOff: entry,
			EndOff:   end,
			File:     file,
			Line:     int(line),
		}
	}

	npcs, err := r.uleb()
	if err != nil {
		return nil, err
	}
	pcs := make([]PCEntry, npcs)
	var prev uint32
	for i := range pcs {
		delta, err := r.uleb()
		if err != nil {
			return nil, err
		}
		var off uint32
		if i == 0 {
			off = delta
		} else {
			off = prev + delta
		}
		prev = off
		fileIdx, err := r.uleb()
		if err != nil {
			return nil, err
		}
		line, err := r.uleb()
		if err != nil {
			return nil, err
		}
		funcIdx, err := r.uleb()
		if err != nil {
			return nil, err
		}
		file, err := strAt(strs, fileIdx)
		if err != nil {
			return nil, err
		}
		var funcName string
		if int(funcIdx) < len(funcs) {
			funcName = funcs[funcIdx].Name
		} else if nfuncs > 0 {
			return nil, fmt.Errorf("pclntab: func index %d out of range", funcIdx)
		}
		pcs[i] = PCEntry{
			Offset:   off,
			FuncName: funcName,
			File:     file,
			Line:     int(line),
		}
	}
	if r.left() != 0 {
		return nil, fmt.Errorf("pclntab: trailing %d bytes", r.left())
	}
	return &Table{Funcs: funcs, PCs: pcs}, nil
}

// Lookup returns the PCEntry with the greatest Offset ≤ off.
// FuncName is taken from the PC entry when set, otherwise from the owning FuncRange.
func Lookup(t *Table, off uint32) (PCEntry, bool) {
	if t == nil || len(t.PCs) == 0 {
		return PCEntry{}, false
	}
	i := sort.Search(len(t.PCs), func(i int) bool {
		return t.PCs[i].Offset > off
	})
	if i == 0 {
		return PCEntry{}, false
	}
	pc := t.PCs[i-1]
	if pc.FuncName == "" {
		if fr, ok := owningFunc(t.Funcs, off); ok {
			pc.FuncName = fr.Name
		}
	}
	return pc, true
}

func owningFunc(funcs []FuncRange, off uint32) (FuncRange, bool) {
	for _, f := range funcs {
		if f.EntryOff <= off && off < f.EndOff {
			return f, true
		}
	}
	return FuncRange{}, false
}

func collectStrings(funcs []FuncRange, pcs []PCEntry) []string {
	seen := map[string]struct{}{}
	add := func(s string) {
		seen[s] = struct{}{}
	}
	for _, f := range funcs {
		add(f.Name)
		add(f.File)
	}
	for _, pc := range pcs {
		add(pc.FuncName)
		add(pc.File)
	}
	out := make([]string, 0, len(seen))
	for s := range seen {
		out = append(out, s)
	}
	sort.Strings(out)
	return out
}

func sortFuncs(funcs []FuncRange) {
	sort.Slice(funcs, func(i, j int) bool {
		if funcs[i].EntryOff != funcs[j].EntryOff {
			return funcs[i].EntryOff < funcs[j].EntryOff
		}
		return funcs[i].Name < funcs[j].Name
	})
}

func sortPCs(pcs []PCEntry) {
	sort.Slice(pcs, func(i, j int) bool {
		if pcs[i].Offset != pcs[j].Offset {
			return pcs[i].Offset < pcs[j].Offset
		}
		if pcs[i].FuncName != pcs[j].FuncName {
			return pcs[i].FuncName < pcs[j].FuncName
		}
		if pcs[i].File != pcs[j].File {
			return pcs[i].File < pcs[j].File
		}
		return pcs[i].Line < pcs[j].Line
	})
}

func funcIndex(funcs []FuncRange, pc PCEntry) uint32 {
	if pc.FuncName != "" {
		for i, f := range funcs {
			if f.Name == pc.FuncName {
				return uint32(i)
			}
		}
	}
	if fr, ok := owningFunc(funcs, pc.Offset); ok {
		for i, f := range funcs {
			if f.Name == fr.Name && f.EntryOff == fr.EntryOff {
				return uint32(i)
			}
		}
	}
	return 0
}

func lineU32(line int) uint32 {
	if line < 0 {
		return 0
	}
	return uint32(line)
}

func strAt(strs []string, idx uint32) (string, error) {
	if int(idx) >= len(strs) {
		return "", fmt.Errorf("pclntab: string index %d out of range", idx)
	}
	return strs[idx], nil
}

type reader struct {
	b []byte
	i int
}

func (r *reader) left() int { return len(r.b) - r.i }

func (r *reader) uleb() (uint32, error) {
	v, n, err := wasm.ReadU32(r.b[r.i:])
	if err != nil {
		return 0, fmt.Errorf("pclntab: %w", err)
	}
	r.i += n
	return v, nil
}

func (r *reader) str() (string, error) {
	n, err := r.uleb()
	if err != nil {
		return "", err
	}
	if r.i+int(n) > len(r.b) {
		return "", fmt.Errorf("pclntab: truncated string")
	}
	s := string(r.b[r.i : r.i+int(n)])
	r.i += int(n)
	return s, nil
}
