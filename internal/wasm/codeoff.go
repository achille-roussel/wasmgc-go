package wasm

import "fmt"

// CodeFuncRange is the module-relative byte range of one defined function's
// instruction bytes (after the locals declaration, including the trailing end).
type CodeFuncRange struct {
	InstrStart uint32 // first instruction opcode
	InstrEnd   uint32 // exclusive; byte after the function-closing end
}

// CodeFuncRanges walks an encoded module and returns instruction ranges for
// each defined function, plus the number of imported functions (so a Wasm
// function index maps to ranges[idx-importedFuncs]).
func CodeFuncRanges(module []byte) (ranges []CodeFuncRange, importedFuncs uint32, err error) {
	if len(module) < 8 {
		return nil, 0, fmt.Errorf("wasm: module too short")
	}
	if string(module[:4]) != "\x00asm" {
		return nil, 0, fmt.Errorf("wasm: bad magic")
	}
	i := 8
	var codePayload []byte
	var codePayloadStart int
	for i < len(module) {
		if i >= len(module) {
			break
		}
		id := module[i]
		i++
		size, n, err := ReadU32(module[i:])
		if err != nil {
			return nil, 0, fmt.Errorf("wasm: bad section size: %w", err)
		}
		i += n
		if i+int(size) > len(module) {
			return nil, 0, fmt.Errorf("wasm: truncated section")
		}
		body := module[i : i+int(size)]
		payloadStart := i
		i += int(size)
		switch id {
		case SectionImport:
			importedFuncs, err = countImportedFuncs(body)
			if err != nil {
				return nil, 0, err
			}
		case SectionCode:
			codePayload = body
			codePayloadStart = payloadStart
		}
	}
	if codePayload == nil {
		return nil, importedFuncs, nil
	}
	ranges, err = parseCodeFuncRanges(codePayload, uint32(codePayloadStart))
	if err != nil {
		return nil, 0, err
	}
	return ranges, importedFuncs, nil
}

func countImportedFuncs(body []byte) (uint32, error) {
	count, n, err := ReadU32(body)
	if err != nil {
		return 0, fmt.Errorf("wasm: import count: %w", err)
	}
	i := n
	var nfunc uint32
	for k := uint32(0); k < count; k++ {
		_, n, err = readName(body[i:])
		if err != nil {
			return 0, err
		}
		i += n
		_, n, err = readName(body[i:])
		if err != nil {
			return 0, err
		}
		i += n
		if i >= len(body) {
			return 0, fmt.Errorf("wasm: truncated import")
		}
		kind := body[i]
		i++
		switch kind {
		case ExtFunc, ExtTag:
			_, n, err = ReadU32(body[i:])
			if err != nil {
				return 0, fmt.Errorf("wasm: import type: %w", err)
			}
			i += n
			if kind == ExtFunc {
				nfunc++
			}
		case ExtTable:
			if i >= len(body) {
				return 0, fmt.Errorf("wasm: truncated table import")
			}
			i++ // elem type / reftype start; skip conservatively via valtype
			n, err = skipValType(body[i-1:])
			if err != nil {
				return 0, err
			}
			i += n - 1
			n, err = skipLimits(body[i:])
			if err != nil {
				return 0, err
			}
			i += n
		case ExtMem:
			n, err = skipLimits(body[i:])
			if err != nil {
				return 0, err
			}
			i += n
		case ExtGlobal:
			n, err = skipValType(body[i:])
			if err != nil {
				return 0, err
			}
			i += n
			if i >= len(body) {
				return 0, fmt.Errorf("wasm: truncated global import")
			}
			i++ // mut
		default:
			return 0, fmt.Errorf("wasm: unknown import kind %#x", kind)
		}
	}
	return nfunc, nil
}

func parseCodeFuncRanges(payload []byte, payloadStart uint32) ([]CodeFuncRange, error) {
	count, n, err := ReadU32(payload)
	if err != nil {
		return nil, fmt.Errorf("wasm: code count: %w", err)
	}
	i := n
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
		instrStart := payloadStart + uint32(i) + uint32(localsEnd)
		instrEnd := payloadStart + uint32(i) + bodySize
		out = append(out, CodeFuncRange{InstrStart: instrStart, InstrEnd: instrEnd})
		i += int(bodySize)
	}
	return out, nil
}

func skipLocals(body []byte) (int, error) {
	count, n, err := ReadU32(body)
	if err != nil {
		return 0, fmt.Errorf("wasm: locals count: %w", err)
	}
	i := n
	for k := uint32(0); k < count; k++ {
		_, n, err = ReadU32(body[i:])
		if err != nil {
			return 0, fmt.Errorf("wasm: local run count: %w", err)
		}
		i += n
		n, err = skipValType(body[i:])
		if err != nil {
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
	case TypeI32, TypeI64, TypeF32, TypeF64, TypeV128,
		0x70, 0x6F, 0x6E, 0x6D, 0x6C, 0x6B, 0x6A, 0x69,
		0x71, 0x72, 0x73, 0x74:
		return 1, nil
	case TypeRef, TypeRefNull:
		_, n, err := ReadS33(b[1:])
		if err != nil {
			return 0, fmt.Errorf("wasm: ref heap type: %w", err)
		}
		return 1 + n, nil
	default:
		return 0, fmt.Errorf("wasm: unknown valtype %#x", b[0])
	}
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
