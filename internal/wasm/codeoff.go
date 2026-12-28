package wasm

import "fmt"

// CodeFuncRange is the module-relative byte range of one defined function's
// instruction bytes (after the locals declaration, including the trailing end).
type CodeFuncRange struct {
	InstrStart uint32 // first instruction opcode
	InstrEnd   uint32 // exclusive; byte after the function-closing end
}

// CodeFuncRanges returns the instruction range of each defined function and
// the number of imported functions.
func CodeFuncRanges(module []byte) (ranges []CodeFuncRange, importedFuncs uint32, err error) {
	secs, err := walkSections(module)
	if err != nil {
		return nil, 0, err
	}
	for _, s := range secs {
		body := module[s.body:s.end]
		switch s.id {
		case SectionImport:
			if importedFuncs, err = countImportedFuncs(body); err != nil {
				return nil, 0, err
			}
		case SectionCode:
			if ranges, err = parseCodeFuncRanges(body, uint32(s.body)); err != nil {
				return nil, 0, err
			}
		}
	}
	return ranges, importedFuncs, nil
}

func countImportedFuncs(body []byte) (uint32, error) {
	count, i, err := ReadU32(body)
	if err != nil {
		return 0, fmt.Errorf("wasm: import count: %w", err)
	}
	var nfunc uint32
	for k := uint32(0); k < count; k++ {
		for j := 0; j < 2; j++ {
			_, n, err := readName(body[i:])
			if err != nil {
				return 0, err
			}
			i += n
		}
		if i >= len(body) {
			return 0, fmt.Errorf("wasm: truncated import")
		}
		kind := body[i]
		i++
		var n int
		switch kind {
		case ExtFunc:
			nfunc++
			_, n, err = ReadU32(body[i:])
			i += n
		case ExtTag:
			_, n, err = ReadU32(body[i+1:])
			i += 1 + n
		case ExtTable:
			if n, err = skipValType(body[i:]); err == nil {
				i += n
				n, err = skipLimits(body[i:])
				i += n
			}
		case ExtMem:
			n, err = skipLimits(body[i:])
			i += n
		case ExtGlobal:
			n, err = skipValType(body[i:])
			i += n + 1
		default:
			return 0, fmt.Errorf("wasm: unknown import kind %#x", kind)
		}
		if err != nil {
			return 0, fmt.Errorf("wasm: import: %w", err)
		}
	}
	return nfunc, nil
}

func parseCodeFuncRanges(payload []byte, payloadStart uint32) ([]CodeFuncRange, error) {
	count, i, err := ReadU32(payload)
	if err != nil {
		return nil, fmt.Errorf("wasm: code count: %w", err)
	}
	out := make([]CodeFuncRange, 0, count)
	for k := uint32(0); k < count; k++ {
		bodySize, n, err := ReadU32(payload[i:])
		if err != nil {
			return nil, fmt.Errorf("wasm: func body size: %w", err)
		}
		i += n
		if i+int(bodySize) > len(payload) {
			return nil, fmt.Errorf("wasm: truncated function body")
		}
		body := payload[i : i+int(bodySize)]
		localsEnd, err := skipLocals(body)
		if err != nil {
			return nil, err
		}
		out = append(out, CodeFuncRange{
			InstrStart: payloadStart + uint32(i+localsEnd),
			InstrEnd:   payloadStart + uint32(i) + bodySize,
		})
		i += int(bodySize)
	}
	return out, nil
}

func skipLocals(body []byte) (int, error) {
	count, i, err := ReadU32(body)
	if err != nil {
		return 0, fmt.Errorf("wasm: locals count: %w", err)
	}
	for k := uint32(0); k < count; k++ {
		_, n, err := ReadU32(body[i:])
		if err != nil {
			return 0, fmt.Errorf("wasm: local run count: %w", err)
		}
		i += n
		if n, err = skipValType(body[i:]); err != nil {
			return 0, err
		}
		i += n
	}
	return i, nil
}

func skipValType(b []byte) (int, error) {
	if len(b) == 0 {
		return 0, fmt.Errorf("wasm: truncated valtype")
	}
	switch b[0] {
	case TypeRef, TypeRefNull:
		_, n, err := ReadS33(b[1:])
		if err != nil {
			return 0, fmt.Errorf("wasm: ref heap type: %w", err)
		}
		return 1 + n, nil
	}
	return 1, nil
}

func skipLimits(b []byte) (int, error) {
	if len(b) == 0 {
		return 0, fmt.Errorf("wasm: truncated limits")
	}
	flag := b[0]
	i := 1
	_, n, err := ReadU32(b[i:])
	if err != nil {
		return 0, fmt.Errorf("wasm: limits min: %w", err)
	}
	i += n
	if flag&0x01 != 0 {
		_, n, err = ReadU32(b[i:])
		if err != nil {
			return 0, fmt.Errorf("wasm: limits max: %w", err)
		}
		i += n
	}
	return i, nil
}
