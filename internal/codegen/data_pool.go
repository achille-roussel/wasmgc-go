package codegen

import (
	"bytes"
	"sort"

	"github.com/achille-roussel/wasmgc-go/internal/ir"
)

// dataPool packs IR passive data segments into one concatenated buffer with
// exact deduplication and substring sharing. Offsets are byte offsets into
// the single Wasm passive data segment (index 0).
//
// Wasm array.new_data takes a byte offset into the segment regardless of
// element type; the GC spec does not require element-size alignment, so one
// merged segment is valid for $go.bytes, i16, i32, i64, f32, and f64 arrays.
type dataPool struct {
	bytes []byte
	off   map[string]int // IR data name → byte offset in pool
}

// buildDataPool merges datas into one passive payload.
//
// Placement is deterministic and size-aware:
//  1. Exact-duplicate payloads share one placement.
//  2. Unique payloads are ordered by descending length (so shorter slices
//     can reuse substrings of earlier placements), then descending
//     reference frequency, then lexicographic content.
//  3. Each unique payload is either found via bytes.Index in the growing
//     buffer (substring / suffix sharing) or appended.
func buildDataPool(datas []*ir.Data) dataPool {
	return buildDataPoolWithFreq(datas, nil)
}

func buildDataPoolWithFreq(datas []*ir.Data, freq map[string]int) dataPool {
	p := dataPool{off: make(map[string]int, len(datas))}
	if len(datas) == 0 {
		return p
	}

	type uniq struct {
		key   string
		bytes []byte
		freq  int
	}
	seen := make(map[string]*uniq, len(datas))
	unique := make([]*uniq, 0, len(datas))
	for _, d := range datas {
		if d == nil {
			continue
		}
		key := string(d.Bytes)
		if u, ok := seen[key]; ok {
			u.freq += freqOf(freq, d.Name)
			continue
		}
		u := &uniq{
			key:   key,
			bytes: append([]byte(nil), d.Bytes...),
			freq:  freqOf(freq, d.Name),
		}
		seen[key] = u
		unique = append(unique, u)
	}

	sort.SliceStable(unique, func(i, j int) bool {
		if li, lj := len(unique[i].bytes), len(unique[j].bytes); li != lj {
			return li > lj
		}
		if unique[i].freq != unique[j].freq {
			return unique[i].freq > unique[j].freq
		}
		return unique[i].key < unique[j].key
	})

	pos := make(map[string]int, len(unique))
	var buf []byte
	for _, u := range unique {
		if len(u.bytes) == 0 {
			pos[u.key] = 0
			continue
		}
		if i := bytes.Index(buf, u.bytes); i >= 0 {
			pos[u.key] = i
			continue
		}
		pos[u.key] = len(buf)
		buf = append(buf, u.bytes...)
	}

	for _, d := range datas {
		if d == nil {
			continue
		}
		p.off[d.Name] = pos[string(d.Bytes)]
	}
	p.bytes = buf
	return p
}

func freqOf(freq map[string]int, name string) int {
	if freq == nil {
		return 0
	}
	return freq[name]
}

// countDataRefs returns how often each IR data name appears in array.new_data.
func countDataRefs(m *ir.Module) map[string]int {
	freq := map[string]int{}
	if m == nil {
		return freq
	}
	add := func(e ir.Expr) {
		in, ok := e.(*ir.Instr)
		if !ok || in.Op != ir.OpArrayNewData || in.Data == "" {
			return
		}
		freq[in.Data]++
	}
	for _, f := range m.Funcs {
		if f == nil || f.Body == nil {
			continue
		}
		walkExprs(f.Body, add)
	}
	for _, g := range m.Globals {
		if g == nil || g.Init == nil {
			continue
		}
		walkExprTree(g.Init, add)
	}
	return freq
}

func walkExprTree(e ir.Expr, fn func(ir.Expr)) {
	if e == nil {
		return
	}
	fn(e)
	if in, ok := e.(*ir.Instr); ok {
		for _, a := range in.Args {
			walkExprTree(a, fn)
		}
	}
}
