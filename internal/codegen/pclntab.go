package codegen

import (
	"fmt"

	"github.com/achille-roussel/wasmgc-go/internal/ir"
	"github.com/achille-roussel/wasmgc-go/internal/pclntab"
	"github.com/achille-roussel/wasmgc-go/internal/wasm"
)

// pcMark is a source position recorded while emitting a function body.
// bodyOff is relative to the first instruction byte (after the locals decl).
type pcMark struct {
	funcIdx  uint32
	bodyOff  uint32
	file     string
	line     int
	funcName string
}

type funcMeta struct {
	name string
	file string
	line int
}

func (g *gen) detectPCLN() bool {
	for _, name := range pclntab.StackIntrospectionFuncs {
		if g.callsHost(name) {
			return true
		}
	}
	return false
}

func (g *gen) recordFuncEntry(name string, pos ir.Pos) {
	if !g.needPCLN {
		return
	}
	idx, ok := g.funcs[name]
	if !ok {
		return
	}
	if g.funcMeta == nil {
		g.funcMeta = map[uint32]funcMeta{}
	}
	if _, exists := g.funcMeta[idx]; !exists {
		g.funcMeta[idx] = funcMeta{name: name, file: pos.File, line: pos.Line}
	}
	if pos.Line > 0 {
		g.pcMarks = append(g.pcMarks, pcMark{
			funcIdx:  idx,
			bodyOff:  0,
			file:     pos.File,
			line:     pos.Line,
			funcName: name,
		})
	}
}

func (g *gen) recordCallMark(funcIdx uint32, funcName string, pos ir.Pos, bodyOff uint32) {
	if !g.needPCLN || pos.Line <= 0 {
		return
	}
	g.pcMarks = append(g.pcMarks, pcMark{
		funcIdx:  funcIdx,
		bodyOff:  bodyOff,
		file:     pos.File,
		line:     pos.Line,
		funcName: funcName,
	})
}

func (g *gen) appendPCLN(raw []byte) ([]byte, error) {
	if !g.needPCLN {
		return raw, nil
	}
	ranges, nImport, err := wasm.CodeFuncRanges(raw)
	if err != nil {
		return nil, fmt.Errorf("codegen: pclntab code offsets: %w", err)
	}
	tab := &pclntab.Table{}
	for i, r := range ranges {
		wasmIdx := nImport + uint32(i)
		meta := g.funcMeta[wasmIdx]
		name := meta.name
		if name == "" {
			name = g.funcNameByIndex(wasmIdx)
		}
		tab.Funcs = append(tab.Funcs, pclntab.FuncRange{
			Name:     name,
			EntryOff: r.InstrStart,
			EndOff:   r.InstrEnd,
			File:     meta.file,
			Line:     meta.line,
		})
	}
	seen := map[uint32]int{} // offset → index in tab.PCs
	for _, m := range g.pcMarks {
		if m.funcIdx < nImport {
			continue
		}
		di := int(m.funcIdx - nImport)
		if di < 0 || di >= len(ranges) {
			continue
		}
		abs := ranges[di].InstrStart + m.bodyOff
		ent := pclntab.PCEntry{
			Offset:   abs,
			FuncName: m.funcName,
			File:     m.file,
			Line:     m.line,
		}
		if j, ok := seen[abs]; ok {
			// Prefer a later mark with a line (call site over a bare entry).
			if m.line > 0 {
				tab.PCs[j] = ent
			}
			continue
		}
		seen[abs] = len(tab.PCs)
		tab.PCs = append(tab.PCs, ent)
	}
	payload := pclntab.Encode(tab)
	return wasm.AppendCustomSection(raw, pclntab.SectionName, payload), nil
}

func (g *gen) funcNameByIndex(idx uint32) string {
	for _, f := range g.m.Funcs {
		if g.funcs[f.Name] == idx {
			return f.Name
		}
	}
	for name, i := range g.funcs {
		if i == idx {
			return name
		}
	}
	return ""
}
