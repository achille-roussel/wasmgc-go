// Package pclntab encodes the compact PC-to-line table that wasmgc modules
// carry in the "wasmgc.pclntab" custom section. The JS host decodes it lazily
// the first time a program inspects its call stack.
//
// Encoding (all integers are unsigned LEB128):
//
//	"WPCL" version
//	nstrings  (sharedPrefix len suffix)...
//	nfuncs    (zigzag(nameDelta) zigzag(entryDelta) zigzag(fileDelta) zigzag(lineDelta) flags)...
//	nrefs     (funcIdx)...
//	nranges   (startDelta length)...
//	npcs      (offDelta code [zigzag(funcDelta)] [fileIdx])...
//
// Strings are sorted and each shares sharedPrefix leading bytes with the
// previous one.
//
// code = zigzag(line - prevLine)<<4 | bits. Bit 0: a funcIdx delta follows.
// Bit 1: a new fileIdx follows. Bits 2-3 hold the PC flags.
package pclntab

import (
	"fmt"
	"sort"

	"github.com/achille-roussel/wasmgc-go/internal/wasm"
)

const (
	// SectionName is the Wasm custom-section name for an encoded Table.
	SectionName = "wasmgc.pclntab"

	magic   = "WPCL"
	version = 1

	// SyntheticBase is the first PC of synthetic frames that have no Wasm
	// code of their own (runtime.main, runtime.goexit, ...).
	SyntheticBase = 0x70000000
	// FuncRefBase is the PC range used to look up a function-value reference.
	FuncRefBase = 0x60000000
)

// Func flags.
const (
	FuncCallers = 1 << iota // runtime.Callers
	FuncMain                // runtime.main
	FuncGoexit              // runtime.goexit
	FuncPanic               // runtime.gopanic
	FuncKeep                // must not be inlined by wasm-opt
	FuncHidden              // runtime frame omitted from tracebacks
)

// PC flags.
const (
	PCPanicDefer = 1 << iota // deferRun call from a panic catch handler
	PCPanic                  // explicit panic() call
)

// Func is a Go function described by the table.
type Func struct {
	Name  string
	Entry uint32 // entry PC: the byte before the function's first instruction
	File  string
	Line  int
	Flags uint32
}

// Range is a half-open span of module bytes covered by the table.
type Range struct {
	Start, End uint32
}

// PCEntry maps a module-relative Wasm byte offset to a source position.
// It applies until the next entry or the end of its Range.
type PCEntry struct {
	Offset uint32
	Func   int // index into Table.Funcs
	File   string
	Line   int
	Flags  uint32
}

// Table is a decoded pclntab.
type Table struct {
	Funcs  []Func
	Refs   []int // function-value references: id -> index into Funcs
	Ranges []Range
	PCs    []PCEntry
}

// StackIntrospectionFuncs are the APIs whose reachability requires a pclntab.
var StackIntrospectionFuncs = []string{
	"runtime.Caller",
	"runtime.Callers",
	"runtime.CallersFrames",
	"runtime.FuncForPC",
	"runtime.Stack",
	"runtime.debug.Stack",
	"runtime.debug.PrintStack",
}

// AddSynthetic appends a synthetic function with its own one-byte range and
// returns its index.
func (t *Table) AddSynthetic(f Func) int {
	pc := uint32(SyntheticBase)
	for _, r := range t.Ranges {
		if r.Start >= SyntheticBase && r.End+1 > pc {
			pc = r.End + 1
		}
	}
	f.Entry = pc
	idx := len(t.Funcs)
	t.Funcs = append(t.Funcs, f)
	t.Ranges = append(t.Ranges, Range{pc, pc + 1})
	t.PCs = append(t.PCs, PCEntry{Offset: pc, Func: idx, File: f.File, Line: f.Line})
	return idx
}

// Encode serializes t deterministically.
func Encode(t *Table) []byte {
	seen := map[string]bool{}
	var strs []string
	add := func(s string) {
		if !seen[s] {
			seen[s] = true
			strs = append(strs, s)
		}
	}
	for _, f := range t.Funcs {
		add(f.Name)
		add(f.File)
	}
	for _, pc := range t.PCs {
		add(pc.File)
	}
	sort.Strings(strs)
	idx := make(map[string]uint32, len(strs))
	for i, s := range strs {
		idx[s] = uint32(i)
	}

	buf := append([]byte(magic), version)
	u := func(v uint32) { buf = wasm.AppendU32(buf, v) }

	u(uint32(len(strs)))
	last := ""
	for _, s := range strs {
		k := 0
		for k < len(s) && k < len(last) && s[k] == last[k] {
			k++
		}
		u(uint32(k))
		u(uint32(len(s) - k))
		buf = append(buf, s[k:]...)
		last = s
	}

	u(uint32(len(t.Funcs)))
	var prev [4]int64
	for _, f := range t.Funcs {
		cur := [4]int64{int64(idx[f.Name]), int64(f.Entry), int64(idx[f.File]), int64(lineU32(f.Line))}
		for k := range cur {
			u(zigzag(cur[k] - prev[k]))
		}
		prev = cur
		u(f.Flags)
	}

	u(uint32(len(t.Refs)))
	for _, r := range t.Refs {
		u(uint32(r))
	}

	u(uint32(len(t.Ranges)))
	var off uint32
	for _, r := range t.Ranges {
		u(r.Start - off)
		u(r.End - r.Start)
		off = r.End
	}

	u(uint32(len(t.PCs)))
	off = 0
	prevFunc, prevFile, prevLine := -1, uint32(0xffffffff), int64(0)
	for _, pc := range t.PCs {
		u(pc.Offset - off)
		off = pc.Offset
		line := int64(lineU32(pc.Line))
		file := idx[pc.File]
		code := zigzag(line-prevLine)<<4 | (pc.Flags&3)<<2
		if pc.Func != prevFunc {
			code |= 1
		}
		if file != prevFile {
			code |= 2
		}
		u(code)
		if code&1 != 0 {
			u(zigzag(int64(pc.Func - max(prevFunc, 0))))
		}
		if code&2 != 0 {
			u(file)
		}
		prevFunc, prevFile, prevLine = pc.Func, file, line
	}
	return buf
}

// Decode parses a payload produced by Encode.
func Decode(b []byte) (*Table, error) {
	if len(b) < 5 || string(b[:4]) != magic {
		return nil, fmt.Errorf("pclntab: bad header")
	}
	if b[4] != version {
		return nil, fmt.Errorf("pclntab: unsupported version %d", b[4])
	}
	r := &reader{b: b[5:]}
	strs := make([]string, r.count())
	last := ""
	for i := range strs {
		k := int(r.u())
		if k > len(last) {
			r.fail("bad string prefix")
			k = 0
		}
		last = last[:k] + r.str()
		strs[i] = last
	}
	str := func(i uint32) string {
		if int(i) >= len(strs) {
			r.fail("string index out of range")
			return ""
		}
		return strs[i]
	}

	t := &Table{}
	t.Funcs = make([]Func, r.count())
	var prev [4]int64
	for i := range t.Funcs {
		for k := range prev {
			prev[k] += unzigzag(r.u())
		}
		t.Funcs[i] = Func{Name: str(uint32(prev[0])), Entry: uint32(prev[1]), File: str(uint32(prev[2])), Line: int(prev[3]), Flags: r.u()}
	}
	fn := func(i uint32) int {
		if int(i) >= len(t.Funcs) {
			r.fail("func index out of range")
			return 0
		}
		return int(i)
	}
	if n := r.count(); n > 0 {
		t.Refs = make([]int, n)
		for i := range t.Refs {
			t.Refs[i] = fn(r.u())
		}
	}
	t.Ranges = make([]Range, r.count())
	var off uint32
	for i := range t.Ranges {
		start := off + r.u()
		off = start + r.u()
		t.Ranges[i] = Range{start, off}
	}
	t.PCs = make([]PCEntry, r.count())
	off = 0
	f, file, line := 0, "", int64(0)
	for i := range t.PCs {
		off += r.u()
		code := r.u()
		line += unzigzag(code >> 4)
		if code&1 != 0 {
			f = fn(uint32(int64(f) + unzigzag(r.u())))
		}
		if code&2 != 0 {
			file = str(r.u())
		}
		t.PCs[i] = PCEntry{Offset: off, Func: f, File: file, Line: int(line), Flags: (code >> 2) & 3}
	}
	if r.err == nil && r.i != len(r.b) {
		r.fail("trailing bytes")
	}
	if r.err != nil {
		return nil, r.err
	}
	return t, nil
}

// Lookup returns the entry covering off.
func (t *Table) Lookup(off uint32) (PCEntry, bool) {
	ri := sort.Search(len(t.Ranges), func(i int) bool { return t.Ranges[i].End > off })
	if ri == len(t.Ranges) || t.Ranges[ri].Start > off {
		return PCEntry{}, false
	}
	i := sort.Search(len(t.PCs), func(i int) bool { return t.PCs[i].Offset > off }) - 1
	if i < 0 || t.PCs[i].Offset < t.Ranges[ri].Start {
		return PCEntry{}, false
	}
	return t.PCs[i], true
}

func lineU32(line int) uint32 {
	if line < 0 {
		return 0
	}
	return uint32(line)
}

func zigzag(v int64) uint32 {
	return uint32((v << 1) ^ (v >> 63))
}

func unzigzag(v uint32) int64 {
	return int64(v>>1) ^ -int64(v&1)
}

type reader struct {
	b   []byte
	i   int
	err error
}

func (r *reader) fail(msg string) {
	if r.err == nil {
		r.err = fmt.Errorf("pclntab: %s", msg)
	}
}

func (r *reader) u() uint32 {
	if r.err != nil {
		return 0
	}
	v, n, err := wasm.ReadU32(r.b[r.i:])
	if err != nil {
		r.fail(err.Error())
		return 0
	}
	r.i += n
	return v
}

func (r *reader) count() int {
	n := int(r.u())
	if n > len(r.b)-r.i {
		r.fail("bad count")
		return 0
	}
	return n
}

func (r *reader) str() string {
	n := r.count()
	s := string(r.b[r.i : r.i+n])
	r.i += n
	return s
}
