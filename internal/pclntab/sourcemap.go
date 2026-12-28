package pclntab

import (
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"

	"github.com/achille-roussel/wasmgc-go/internal/wasm"
)

type sourceMapV3 struct {
	Version  int      `json:"version"`
	Sources  []string `json:"sources"`
	Names    []string `json:"names"`
	Mappings string   `json:"mappings"`
}

// SourceMap encodes the PC entries of t as a Source Map v3 document for
// wasm-opt --input-source-map. Each entry's identity (function, file, flags)
// is carried as an index in the sources array, and its line as the original
// line, so Remap can rebuild the table from the optimized output.
func SourceMap(t *Table) ([]byte, error) {
	type key struct {
		fn    int
		file  string
		flags uint32
	}
	ids := map[key]int{}
	var sources []string
	var b strings.Builder
	var prevCol, prevSrc, prevLine int
	first := true
	for i, pc := range t.PCs {
		if pc.Offset >= SyntheticBase {
			continue
		}
		if pc.Offset == t.Funcs[pc.Func].Entry {
			// Entry PCs sit on the locals declaration; mark the first
			// instruction instead so wasm-opt carries the function identity.
			pc.Offset++
			if i+1 < len(t.PCs) && t.PCs[i+1].Offset == pc.Offset {
				continue
			}
		}
		k := key{pc.Func, pc.File, pc.Flags}
		src, ok := ids[k]
		if !ok {
			src = len(sources)
			ids[k] = src
			sources = append(sources, strconv.Itoa(pc.Func)+":"+strconv.Itoa(int(pc.Flags))+":"+pc.File)
		}
		col, line := int(pc.Offset), int(lineU32(pc.Line))
		if !first {
			b.WriteByte(',')
		}
		first = false
		encodeVLQ(&b, col-prevCol)
		encodeVLQ(&b, src-prevSrc)
		encodeVLQ(&b, line-prevLine)
		encodeVLQ(&b, 0)
		prevCol, prevSrc, prevLine = col, src, line
	}
	if sources == nil {
		sources = []string{}
	}
	return json.Marshal(sourceMapV3{Version: 3, Sources: sources, Names: []string{}, Mappings: b.String()})
}

// ExpandCalls returns a copy of t with an entry on every call instruction of
// module's recorded functions. wasm-opt only carries locations attached to
// instructions, so collapsed runs must be spelled out before optimization.
func ExpandCalls(t *Table, module []byte) (*Table, error) {
	code, _, err := wasm.CodeFuncRanges(module)
	if err != nil {
		return nil, err
	}
	out := *t
	out.PCs = make([]PCEntry, 0, len(t.PCs)*2)
	i := 0
	for _, c := range code {
		for i < len(t.PCs) && t.PCs[i].Offset < c.InstrStart-1 {
			out.PCs = append(out.PCs, t.PCs[i])
			i++
		}
		if i == len(t.PCs) || t.PCs[i].Offset >= c.InstrEnd {
			continue
		}
		calls, err := wasm.CallOffsets(module, c)
		if err != nil {
			return nil, err
		}
		for _, off := range calls {
			for i < len(t.PCs) && t.PCs[i].Offset <= off {
				out.PCs = append(out.PCs, t.PCs[i])
				i++
			}
			if len(out.PCs) == 0 || out.PCs[len(out.PCs)-1].Offset < c.InstrStart-1 {
				continue
			}
			last := out.PCs[len(out.PCs)-1]
			if last.Offset != off {
				last.Offset = off
				out.PCs = append(out.PCs, last)
			}
		}
	}
	out.PCs = append(out.PCs, t.PCs[i:]...)
	return &out, nil
}

// Remap rebuilds orig for an optimized module using the source map wasm-opt
// wrote with --output-source-map.
func Remap(orig *Table, outMap, module []byte) (*Table, error) {
	var doc sourceMapV3
	if err := json.Unmarshal(outMap, &doc); err != nil {
		return nil, fmt.Errorf("pclntab: source map json: %w", err)
	}
	type ident struct {
		fn    int
		file  string
		flags uint32
	}
	idents := make([]ident, len(doc.Sources))
	for i, s := range doc.Sources {
		a, rest, ok1 := strings.Cut(s, ":")
		fl, file, ok2 := strings.Cut(rest, ":")
		fn, err1 := strconv.Atoi(a)
		flags, err2 := strconv.Atoi(fl)
		if !ok1 || !ok2 || err1 != nil || err2 != nil || fn < 0 || fn >= len(orig.Funcs) {
			return nil, fmt.Errorf("pclntab: bad source %q", s)
		}
		idents[i] = ident{fn, file, uint32(flags)}
	}

	var hits []PCEntry
	col, src, line := 0, 0, 0
	m := doc.Mappings
	for i := 0; i < len(m); {
		switch m[i] {
		case ',':
			i++
			continue
		case ';':
			i++
			col = 0
			continue
		}
		var f [5]int
		n := 0
		for i < len(m) && m[i] != ',' && m[i] != ';' {
			v, k, err := decodeVLQ(m[i:])
			if err != nil {
				return nil, err
			}
			if n < len(f) {
				f[n] = v
			}
			n++
			i += k
		}
		col += f[0]
		if n < 4 {
			continue
		}
		src += f[1]
		line += f[2]
		if src < 0 || src >= len(idents) {
			return nil, fmt.Errorf("pclntab: source index %d out of range", src)
		}
		id := idents[src]
		hits = append(hits, PCEntry{Offset: uint32(col), Func: id.fn, File: id.file, Line: line, Flags: id.flags})
	}
	sort.SliceStable(hits, func(i, j int) bool { return hits[i].Offset < hits[j].Offset })

	code, _, err := wasm.CodeFuncRanges(module)
	if err != nil {
		return nil, err
	}

	t := &Table{
		Funcs: append([]Func(nil), orig.Funcs...),
		Refs:  append([]int(nil), orig.Refs...),
	}
	entry := make([]uint32, len(t.Funcs))
	h := 0
	for _, c := range code {
		for h < len(hits) && hits[h].Offset < c.InstrStart {
			h++
		}
		start := h
		for h < len(hits) && hits[h].Offset < c.InstrEnd {
			h++
		}
		if start == h {
			continue
		}
		start0 := c.InstrStart - 1
		t.Ranges = append(t.Ranges, Range{start0, c.InstrEnd})
		// The function that starts this body gets the body's start as entry.
		owner := hits[start].Func
		if entry[owner] == 0 || entry[owner]&0x80000000 != 0 {
			entry[owner] = start0
		}
		last := len(t.PCs)
		head := t.Funcs[hits[start].Func]
		t.PCs = append(t.PCs, PCEntry{Offset: start0, Func: hits[start].Func, File: head.File, Line: head.Line})
		body := hits[start:h]
		for _, pc := range body {
			if entry[pc.Func] == 0 {
				entry[pc.Func] = pc.Offset | 0x80000000
			}
		}
		// Only call instructions are observed, so keep the location in
		// effect at each of them.
		if calls, err := wasm.CallOffsets(module, c); err == nil {
			sites := make([]PCEntry, 0, len(calls))
			k := -1
			for _, off := range calls {
				for k+1 < len(body) && body[k+1].Offset <= off {
					k++
				}
				if k < 0 {
					continue
				}
				pc := body[k]
				pc.Offset = off
				sites = append(sites, pc)
			}
			body = sites
		}
		for _, pc := range body {
			if n := len(t.PCs); n > last {
				p := &t.PCs[n-1]
				if p.Offset == pc.Offset {
					*p = pc
					continue
				}
				if p.Func == pc.Func && p.File == pc.File && p.Line == pc.Line && p.Flags == pc.Flags {
					continue
				}
			}
			t.PCs = append(t.PCs, pc)
		}
	}

	synth := uint32(SyntheticBase)
	for i := range t.Funcs {
		f := &t.Funcs[i]
		if e := entry[i] &^ 0x80000000; e != 0 {
			if pc, ok := t.Lookup(e); ok && pc.Func == i {
				f.Entry = e
				continue
			}
		}
		// Synthetic frames and functions with no remaining code keep a
		// resolvable entry PC.
		f.Entry = synth
		t.Ranges = append(t.Ranges, Range{synth, synth + 1})
		t.PCs = append(t.PCs, PCEntry{Offset: synth, Func: i, File: f.File, Line: f.Line})
		synth += 2
	}
	return t, nil
}

const vlqAlphabet = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789+/"

func encodeVLQ(b *strings.Builder, n int) {
	var u uint
	if n < 0 {
		u = uint((-n)<<1) | 1
	} else {
		u = uint(n) << 1
	}
	for {
		d := u & 31
		u >>= 5
		if u != 0 {
			d |= 32
		}
		b.WriteByte(vlqAlphabet[d])
		if u == 0 {
			return
		}
	}
}

func decodeVLQ(s string) (int, int, error) {
	var n uint
	var shift uint
	for i := 0; i < len(s); i++ {
		d := strings.IndexByte(vlqAlphabet, s[i])
		if d < 0 {
			return 0, 0, fmt.Errorf("pclntab: invalid VLQ digit %q", s[i])
		}
		n |= uint(d&31) << shift
		shift += 5
		if d&32 == 0 {
			v := int(n >> 1)
			if n&1 != 0 {
				v = -v
			}
			return v, i + 1, nil
		}
		if shift > 30 {
			return 0, 0, fmt.Errorf("pclntab: VLQ overflow")
		}
	}
	return 0, 0, fmt.Errorf("pclntab: truncated VLQ")
}
