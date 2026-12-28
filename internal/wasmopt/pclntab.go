package wasmopt

import (
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"github.com/achille-roussel/wasmgc-go/internal/pclntab"
	"github.com/achille-roussel/wasmgc-go/internal/wasm"
)

// keepPrefix tags functions that wasm-opt must not inline, so their frames
// stay visible to Error.stack.
const keepPrefix = "wasmgc_keep$"

type remap struct {
	table     *pclntab.Table
	input     []byte
	args      []string
	outMap    string
	keepDebug bool
}

// prepareRemap turns an embedded pclntab into a wasm-opt input source map.
// It returns nil when the module has no pclntab.
func prepareRemap(in []byte, dir string, opts Options) (*remap, error) {
	payload, err := wasm.CustomSectionPayload(in, pclntab.SectionName)
	if err != nil || payload == nil {
		return nil, nil
	}
	tab, err := pclntab.Decode(payload)
	if err != nil {
		return nil, err
	}
	expanded, err := pclntab.ExpandCalls(tab, in)
	if err != nil {
		return nil, err
	}
	sm, err := pclntab.SourceMap(expanded)
	if err != nil {
		return nil, err
	}
	inMap := filepath.Join(dir, "in.map")
	outMap := filepath.Join(dir, "out.map")
	if err := os.WriteFile(inMap, sm, 0o644); err != nil {
		return nil, err
	}
	mod, err := wasm.StripCustomSection(in, pclntab.SectionName)
	if err != nil {
		return nil, err
	}
	args := []string{"--input-source-map", inMap, "--output-source-map", outMap,
		// Merging identical bodies would merge distinct Go functions.
		"--skip-pass=duplicate-function-elimination", "--skip-pass=merge-similar-functions"}

	ranges, nImport, err := wasm.CodeFuncRanges(mod)
	if err != nil {
		return nil, err
	}
	names, err := wasm.FuncNames(mod)
	if err != nil {
		return nil, err
	}
	if names == nil {
		names = map[uint32]string{}
	}
	kept := false
	for i, r := range ranges {
		pc, ok := tab.Lookup(r.InstrStart)
		if !ok || tab.Funcs[pc.Func].Flags&pclntab.FuncKeep == 0 {
			continue
		}
		idx := nImport + uint32(i)
		name, ok := names[idx]
		if !ok {
			name = strconv.Itoa(i)
		}
		names[idx] = keepPrefix + name
		kept = true
	}
	if kept {
		if mod, err = wasm.WithFuncNames(mod, sortedNames(names)); err != nil {
			return nil, err
		}
		args = append(args, "--no-inline", "--pass-arg=no-inline@"+keepPrefix+"*")
	}
	return &remap{table: tab, input: mod, args: args, outMap: outMap, keepDebug: opts.KeepDebug}, nil
}

func sortedNames(names map[uint32]string) []wasm.FuncName {
	out := make([]wasm.FuncName, 0, len(names))
	for idx, name := range names {
		out = append(out, wasm.FuncName{Index: idx, Name: name})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Index < out[j].Index })
	return out
}

func (r *remap) finish(out []byte) ([]byte, error) {
	sm, err := os.ReadFile(r.outMap)
	if err != nil {
		return nil, err
	}
	if r.keepDebug {
		names, err := wasm.FuncNames(out)
		if err != nil {
			return nil, err
		}
		if len(names) > 0 {
			for idx, name := range names {
				names[idx] = strings.TrimPrefix(name, keepPrefix)
			}
			if out, err = wasm.WithFuncNames(out, sortedNames(names)); err != nil {
				return nil, err
			}
		}
	}
	tab, err := pclntab.Remap(r.table, sm, out)
	if err != nil {
		return nil, err
	}
	return wasm.AppendCustomSection(out, pclntab.SectionName, pclntab.Encode(tab)), nil
}
