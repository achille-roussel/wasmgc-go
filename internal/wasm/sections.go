package wasm

import "fmt"

// SectionSize is one Wasm section's contribution to a binary (payload bytes,
// excluding the section id and size LEB — still useful for ranking).
type SectionSize struct {
	Name string // "type", "code", "custom:name", …
	Size int    // payload length
}

var sectionNames = map[byte]string{
	SectionCustom:    "custom",
	SectionType:      "type",
	SectionImport:    "import",
	SectionFunction:  "function",
	SectionTable:     "table",
	SectionMemory:    "memory",
	SectionGlobal:    "global",
	SectionExport:    "export",
	SectionStart:     "start",
	SectionElement:   "element",
	SectionCode:      "code",
	SectionData:      "data",
	SectionDataCount: "datacount",
	SectionTag:       "tag",
}

// SectionSizes walks a Wasm binary and returns each section's payload size.
// Custom sections are named "custom:<name>". Does not allocate into the
// compiled program — inspection only.
func SectionSizes(bin []byte) ([]SectionSize, error) {
	if len(bin) < 8 || string(bin[:4]) != "\x00asm" {
		return nil, fmt.Errorf("wasm: not a Wasm binary")
	}
	i := 8
	var out []SectionSize
	for i < len(bin) {
		id := bin[i]
		i++
		size, n, err := ReadU32(bin[i:])
		if err != nil {
			return out, fmt.Errorf("wasm: section size: %w", err)
		}
		i += n
		if i+int(size) > len(bin) {
			return out, fmt.Errorf("wasm: section %d truncated", id)
		}
		body := bin[i : i+int(size)]
		i += int(size)
		name := sectionNames[id]
		if name == "" {
			name = fmt.Sprintf("id%d", id)
		}
		if id == SectionCustom && len(body) > 0 {
			cname, cn, err := readName(body)
			if err == nil {
				name = "custom:" + cname
				_ = cn
			}
		}
		out = append(out, SectionSize{Name: name, Size: int(size)})
	}
	return out, nil
}

func readName(b []byte) (string, int, error) {
	n, k, err := ReadU32(b)
	if err != nil {
		return "", 0, err
	}
	if k+int(n) > len(b) {
		return "", 0, fmt.Errorf("wasm: name truncated")
	}
	return string(b[k : k+int(n)]), k + int(n), nil
}
