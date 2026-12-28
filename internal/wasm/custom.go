package wasm

import "fmt"

// CustomSectionPayload returns the raw payload of the first custom section
// named name, or nil if absent.
func CustomSectionPayload(module []byte, name string) ([]byte, error) {
	secs, err := listCustomSections(module)
	if err != nil {
		return nil, err
	}
	for _, s := range secs {
		if s.name == name {
			return append([]byte(nil), s.payload...), nil
		}
	}
	return nil, nil
}

// StripCustomSection returns a copy of module with every custom section named
// name removed. Other sections are preserved in order.
func StripCustomSection(module []byte, name string) ([]byte, error) {
	if len(module) < 8 {
		return nil, fmt.Errorf("wasm: module too short")
	}
	if string(module[:4]) != "\x00asm" {
		return nil, fmt.Errorf("wasm: bad magic")
	}
	out := make([]byte, 0, len(module))
	out = append(out, module[:8]...)
	i := 8
	for i < len(module) {
		start := i
		if i >= len(module) {
			break
		}
		id := module[i]
		i++
		size, n := readULEB32(module[i:])
		if n <= 0 {
			return nil, fmt.Errorf("wasm: bad section size at %d", start)
		}
		i += n
		if i+int(size) > len(module) {
			return nil, fmt.Errorf("wasm: truncated section at %d", start)
		}
		body := module[i : i+int(size)]
		i += int(size)
		if id == SectionCustom {
			secName, payload, err := splitCustom(body)
			if err != nil {
				return nil, err
			}
			if secName == name {
				continue
			}
			_ = payload
		}
		out = append(out, module[start:i]...)
	}
	return out, nil
}

type customSec struct {
	name    string
	payload []byte
}

func listCustomSections(module []byte) ([]customSec, error) {
	if len(module) < 8 {
		return nil, fmt.Errorf("wasm: module too short")
	}
	if string(module[:4]) != "\x00asm" {
		return nil, fmt.Errorf("wasm: bad magic")
	}
	var out []customSec
	i := 8
	for i < len(module) {
		if i >= len(module) {
			break
		}
		id := module[i]
		i++
		size, n := readULEB32(module[i:])
		if n <= 0 {
			return nil, fmt.Errorf("wasm: bad section size")
		}
		i += n
		if i+int(size) > len(module) {
			return nil, fmt.Errorf("wasm: truncated section")
		}
		body := module[i : i+int(size)]
		i += int(size)
		if id != SectionCustom {
			continue
		}
		name, payload, err := splitCustom(body)
		if err != nil {
			return nil, err
		}
		out = append(out, customSec{name: name, payload: payload})
	}
	return out, nil
}

func splitCustom(body []byte) (name string, payload []byte, err error) {
	if len(body) == 0 {
		return "", nil, fmt.Errorf("wasm: empty custom section")
	}
	nlen, n := readULEB32(body)
	if n <= 0 || n+int(nlen) > len(body) {
		return "", nil, fmt.Errorf("wasm: bad custom section name")
	}
	name = string(body[n : n+int(nlen)])
	payload = body[n+int(nlen):]
	return name, payload, nil
}

func readULEB32(b []byte) (uint32, int) {
	var result uint32
	var shift uint
	for i := 0; i < len(b) && i < 5; i++ {
		byte_ := b[i]
		result |= uint32(byte_&0x7f) << shift
		if byte_&0x80 == 0 {
			return result, i + 1
		}
		shift += 7
	}
	return 0, 0
}
