package wasm

import "fmt"

type section struct {
	id         byte
	start, end int // whole section bytes
	body       int // payload start
}

func walkSections(module []byte) ([]section, error) {
	if len(module) < 8 || string(module[:4]) != "\x00asm" {
		return nil, fmt.Errorf("wasm: not a Wasm binary")
	}
	var out []section
	for i := 8; i < len(module); {
		size, n, err := ReadU32(module[i+1:])
		if err != nil {
			return nil, fmt.Errorf("wasm: section size: %w", err)
		}
		body := i + 1 + n
		end := body + int(size)
		if end > len(module) {
			return nil, fmt.Errorf("wasm: truncated section at %d", i)
		}
		out = append(out, section{id: module[i], start: i, end: end, body: body})
		i = end
	}
	return out, nil
}

func customName(module []byte, s section) (string, int, error) {
	return readName(module[s.body:s.end])
}

// AppendCustomSection returns module with a custom section appended.
// Appending at the end does not shift code offsets.
func AppendCustomSection(module []byte, name string, body []byte) []byte {
	out := make([]byte, len(module), len(module)+len(name)+len(body)+16)
	copy(out, module)
	return appendCustomSection(out, name, body)
}

// CustomSectionPayload returns the payload of the first custom section named
// name, or nil if absent.
func CustomSectionPayload(module []byte, name string) ([]byte, error) {
	secs, err := walkSections(module)
	if err != nil {
		return nil, err
	}
	for _, s := range secs {
		if s.id != SectionCustom {
			continue
		}
		cname, n, err := customName(module, s)
		if err != nil {
			return nil, err
		}
		if cname == name {
			return module[s.body+n : s.end], nil
		}
	}
	return nil, nil
}

// StripCustomSection returns module without custom sections named name.
func StripCustomSection(module []byte, name string) ([]byte, error) {
	secs, err := walkSections(module)
	if err != nil {
		return nil, err
	}
	out := make([]byte, 0, len(module))
	out = append(out, module[:8]...)
	for _, s := range secs {
		if s.id == SectionCustom {
			cname, _, err := customName(module, s)
			if err != nil {
				return nil, err
			}
			if cname == name {
				continue
			}
		}
		out = append(out, module[s.start:s.end]...)
	}
	return out, nil
}

type nameSub struct {
	id   byte
	raw  []byte
	body []byte
}

func nameSubs(body []byte) ([]nameSub, error) {
	var out []nameSub
	for i := 0; i < len(body); {
		size, n, err := ReadU32(body[i+1:])
		if err != nil {
			return nil, err
		}
		start := i + 1 + n
		end := start + int(size)
		if end > len(body) {
			return nil, fmt.Errorf("wasm: truncated name subsection")
		}
		out = append(out, nameSub{id: body[i], raw: body[i:end], body: body[start:end]})
		i = end
	}
	return out, nil
}

// FuncNames returns the function names of a module's name section.
func FuncNames(module []byte) (map[uint32]string, error) {
	body, err := CustomSectionPayload(module, "name")
	if err != nil || body == nil {
		return nil, err
	}
	subs, err := nameSubs(body)
	if err != nil {
		return nil, err
	}
	out := map[uint32]string{}
	for _, s := range subs {
		if s.id != 0x01 {
			continue
		}
		sub := s.body
		count, k, err := ReadU32(sub)
		if err != nil {
			return nil, err
		}
		for c := uint32(0); c < count; c++ {
			idx, m, err := ReadU32(sub[k:])
			if err != nil {
				return nil, err
			}
			k += m
			name, m, err := readName(sub[k:])
			if err != nil {
				return nil, err
			}
			k += m
			out[idx] = name
		}
	}
	return out, nil
}

// WithFuncNames returns module with the function names of its name section
// replaced, keeping the other name subsections. names must be sorted by Index.
func WithFuncNames(module []byte, names []FuncName) ([]byte, error) {
	body, err := CustomSectionPayload(module, "name")
	if err != nil {
		return nil, err
	}
	subs, err := nameSubs(body)
	if err != nil {
		return nil, err
	}
	funcs := encodeNameSection(&NameSection{Functions: names})
	var out []byte
	for _, s := range subs {
		if s.id == 0x01 {
			continue
		}
		if s.id > 0x01 && funcs != nil {
			out = append(out, funcs...)
			funcs = nil
		}
		out = append(out, s.raw...)
	}
	out = append(out, funcs...)
	mod, err := StripCustomSection(module, "name")
	if err != nil {
		return nil, err
	}
	return appendCustomSection(mod, "name", out), nil
}
