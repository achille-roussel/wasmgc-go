package pclntab

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"
)

const sourceSep = "\x1e" // ASCII record separator between func name and file

// sourceMapV3 is a Source Map v3 document for Binaryen --input-source-map.
type sourceMapV3 struct {
	Version  int      `json:"version"`
	File     string   `json:"file,omitempty"`
	Sources  []string `json:"sources"`
	Names    []string `json:"names"`
	Mappings string   `json:"mappings"`
}

// SourceMap encodes t as a Source Map v3 JSON document.
// The whole Wasm module is treated as one generated line; column = byte offset.
// sources[i] is funcName + "\x1e" + file so Binaryen remapping preserves both.
func SourceMap(t *Table) ([]byte, error) {
	if t == nil {
		t = &Table{}
	}

	type mark struct {
		off      uint32
		funcName string
		file     string
		line     int
	}
	byOff := map[uint32]mark{}
	put := func(m mark) {
		if prev, ok := byOff[m.off]; ok {
			// Prefer a PC-quality mark (non-empty func) over a bare range entry.
			if prev.funcName != "" && m.funcName == "" {
				return
			}
		}
		byOff[m.off] = m
	}
	for _, f := range t.Funcs {
		put(mark{off: f.EntryOff, funcName: f.Name, file: f.File, line: f.Line})
	}
	for _, pc := range t.PCs {
		name := pc.FuncName
		file := pc.File
		line := pc.Line
		if name == "" {
			if fr, ok := owningFunc(t.Funcs, pc.Offset); ok {
				name = fr.Name
				if file == "" {
					file = fr.File
				}
			}
		}
		put(mark{off: pc.Offset, funcName: name, file: file, line: line})
	}

	marks := make([]mark, 0, len(byOff))
	srcSet := map[string]struct{}{}
	for _, m := range byOff {
		marks = append(marks, m)
		srcSet[m.funcName+sourceSep+m.file] = struct{}{}
	}
	sort.Slice(marks, func(i, j int) bool { return marks[i].off < marks[j].off })

	sources := make([]string, 0, len(srcSet))
	for s := range srcSet {
		sources = append(sources, s)
	}
	sort.Strings(sources)
	srcIdx := make(map[string]int, len(sources))
	for i, s := range sources {
		srcIdx[s] = i
	}

	var mapb strings.Builder
	var prevCol, prevSrc, prevLine, prevColOrig int
	for i, m := range marks {
		if i > 0 {
			mapb.WriteByte(',')
		}
		col := int(m.off)
		src := srcIdx[m.funcName+sourceSep+m.file]
		origLine := m.line - 1
		origCol := 0
		mapb.WriteString(encodeVLQ(col - prevCol))
		mapb.WriteString(encodeVLQ(src - prevSrc))
		mapb.WriteString(encodeVLQ(origLine - prevLine))
		mapb.WriteString(encodeVLQ(origCol - prevColOrig))
		prevCol, prevSrc, prevLine, prevColOrig = col, src, origLine, origCol
	}

	doc := sourceMapV3{
		Version:  3,
		Sources:  sources,
		Names:    []string{},
		Mappings: mapb.String(),
	}
	if doc.Sources == nil {
		doc.Sources = []string{}
	}
	return json.Marshal(doc)
}

// TableFromSourceMap rebuilds a Table from a (possibly wasm-opt remapped) source map.
func TableFromSourceMap(jsonBytes []byte) (*Table, error) {
	var doc sourceMapV3
	if err := json.Unmarshal(jsonBytes, &doc); err != nil {
		return nil, fmt.Errorf("pclntab: source map json: %w", err)
	}
	if doc.Version != 0 && doc.Version != 3 {
		return nil, fmt.Errorf("pclntab: source map version %d", doc.Version)
	}

	type hit struct {
		off      uint32
		funcName string
		file     string
		line     int
	}
	var hits []hit
	col, src, line, origCol := 0, 0, 0, 0
	mappings := doc.Mappings
	i := 0
	for i < len(mappings) {
		switch mappings[i] {
		case ',':
			i++
			continue
		case ';':
			i++
			col = 0
			continue
		}
		fields, n, err := decodeVLQSeq(mappings[i:])
		if err != nil {
			return nil, err
		}
		i += n
		if len(fields) == 0 {
			continue
		}
		col += fields[0]
		if len(fields) < 4 {
			continue
		}
		src += fields[1]
		line += fields[2]
		origCol += fields[3]
		_ = origCol
		if src < 0 || src >= len(doc.Sources) {
			return nil, fmt.Errorf("pclntab: source index %d out of range", src)
		}
		funcName, file := splitSource(doc.Sources[src])
		hits = append(hits, hit{
			off:      uint32(col),
			funcName: funcName,
			file:     file,
			line:     line + 1,
		})
	}

	sort.Slice(hits, func(i, j int) bool {
		if hits[i].off != hits[j].off {
			return hits[i].off < hits[j].off
		}
		if hits[i].funcName != hits[j].funcName {
			return hits[i].funcName < hits[j].funcName
		}
		return hits[i].file < hits[j].file
	})

	// Deduplicate identical offsets, keeping the first after sort.
	uniq := hits[:0]
	for _, h := range hits {
		if len(uniq) > 0 && uniq[len(uniq)-1].off == h.off {
			continue
		}
		uniq = append(uniq, h)
	}
	hits = uniq

	pcs := make([]PCEntry, len(hits))
	for i, h := range hits {
		pcs[i] = PCEntry{
			Offset:   h.off,
			FuncName: h.funcName,
			File:     h.file,
			Line:     h.line,
		}
	}

	type acc struct {
		name   string
		entry  uint32
		maxOff uint32
		file   string
		line   int
	}
	byName := map[string]*acc{}
	for _, h := range hits {
		a, ok := byName[h.funcName]
		if !ok {
			a = &acc{name: h.funcName, entry: h.off, maxOff: h.off, file: h.file, line: h.line}
			byName[h.funcName] = a
			continue
		}
		if h.off < a.entry {
			a.entry = h.off
			a.file = h.file
			a.line = h.line
		}
		if h.off > a.maxOff {
			a.maxOff = h.off
		}
	}

	funcs := make([]FuncRange, 0, len(byName))
	for _, a := range byName {
		funcs = append(funcs, FuncRange{
			Name:     a.name,
			EntryOff: a.entry,
			EndOff:   a.maxOff + 1,
			File:     a.file,
			Line:     a.line,
		})
	}
	sortFuncs(funcs)
	for i := range funcs {
		if i+1 < len(funcs) && funcs[i+1].EntryOff > funcs[i].EntryOff {
			funcs[i].EndOff = funcs[i+1].EntryOff
		}
	}

	return &Table{Funcs: funcs, PCs: pcs}, nil
}

func splitSource(s string) (funcName, file string) {
	name, file, ok := strings.Cut(s, sourceSep)
	if !ok {
		return s, ""
	}
	return name, file
}

const vlqAlphabet = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789+/"

func encodeVLQ(n int) string {
	// Source Map VLQ: sign bit in the least-significant bit of the first digit.
	var u uint
	if n < 0 {
		u = uint((-n)<<1) | 1
	} else {
		u = uint(n) << 1
	}
	var b strings.Builder
	for {
		digit := u & 31
		u >>= 5
		if u != 0 {
			digit |= 32
		}
		b.WriteByte(vlqAlphabet[digit])
		if u == 0 {
			break
		}
	}
	return b.String()
}

func decodeVLQSeq(s string) ([]int, int, error) {
	var out []int
	i := 0
	for i < len(s) && s[i] != ',' && s[i] != ';' {
		v, n, err := decodeVLQ(s[i:])
		if err != nil {
			return nil, 0, err
		}
		out = append(out, v)
		i += n
	}
	return out, i, nil
}

func decodeVLQ(s string) (int, int, error) {
	var n uint
	var shift uint
	i := 0
	for i < len(s) {
		c := s[i]
		i++
		d := strings.IndexByte(vlqAlphabet, c)
		if d < 0 {
			return 0, 0, fmt.Errorf("pclntab: invalid VLQ digit %q", c)
		}
		n |= uint(d&31) << shift
		shift += 5
		if d&32 == 0 {
			val := int(n >> 1)
			if n&1 != 0 {
				val = -val
			}
			return val, i, nil
		}
		if shift > 30 {
			return 0, 0, fmt.Errorf("pclntab: VLQ overflow")
		}
	}
	return 0, 0, fmt.Errorf("pclntab: truncated VLQ")
}
