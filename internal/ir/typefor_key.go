package ir

import (
	"strings"
	"unicode"
)

// NormalizeTypeForKey maps a reflect.TypeFor$ suffix (mono.TypeArgKey spelling)
// to the desc.TypeKey spelling used by $go.type.* / $go.fieldType.*.
//
// Examples:
//
//	slice.uint8              → []uint8
//	main.Pair$slice.uint8    → main.Pair$[]uint8
//	slice.main.Pair$string   → []main.Pair$string
//	map.string.int           → map[string]int
//	map.string.slice.uint8   → map[string][]uint8
//	array.2.int              → [2]int
//	chan.int                 → chan_int
func NormalizeTypeForKey(key string) string {
	key = strings.TrimSpace(key)
	if key == "" {
		return ""
	}
	out, ok := convertMonoTypeKey(key)
	if !ok || out == "" {
		return key
	}
	return out
}

func normalizeTypeForKey(key string) string { return NormalizeTypeForKey(key) }

func convertMonoTypeKey(s string) (string, bool) {
	s = strings.TrimSpace(s)
	if s == "" {
		return "", false
	}
	if strings.HasPrefix(s, "*") {
		inner, ok := convertMonoTypeKey(s[1:])
		if !ok {
			return "", false
		}
		return "*" + inner, true
	}
	if strings.HasPrefix(s, "slice.") {
		inner, ok := convertMonoTypeKey(s[len("slice."):])
		if !ok {
			return "", false
		}
		return "[]" + inner, true
	}
	if strings.HasPrefix(s, "array.") {
		rest := s[len("array."):]
		dot := strings.IndexByte(rest, '.')
		if dot <= 0 {
			return "", false
		}
		n := rest[:dot]
		for _, r := range n {
			if !unicode.IsDigit(r) {
				return "", false
			}
		}
		inner, ok := convertMonoTypeKey(rest[dot+1:])
		if !ok {
			return "", false
		}
		return "[" + n + "]" + inner, true
	}
	if strings.HasPrefix(s, "map.") {
		rest := s[len("map."):]
		k, v, ok := splitMonoMapArgs(rest)
		if !ok {
			return "", false
		}
		return "map[" + k + "]" + v, true
	}
	if strings.HasPrefix(s, "chan.") {
		inner, ok := convertMonoTypeKey(s[len("chan."):])
		if !ok {
			return "", false
		}
		// desc.TypeKey for chans replaces spaces with underscores.
		return "chan_" + inner, true
	}
	if i := strings.IndexByte(s, '$'); i > 0 {
		head := s[:i]
		if monoCompoundInfix(head) {
			return "", false
		}
		parts := strings.Split(s[i+1:], "$")
		var b strings.Builder
		b.WriteString(head)
		for _, p := range parts {
			nk, ok := convertMonoTypeKey(p)
			if !ok {
				nk = p
			}
			b.WriteByte('$')
			b.WriteString(nk)
		}
		return b.String(), true
	}
	// Already a TypeKey spelling ([]T, map[K]V, named types, basics, …).
	return s, true
}

// splitMonoMapArgs splits "K.V" where K and V are mono.TypeArgKey spellings.
func splitMonoMapArgs(s string) (k, v string, ok bool) {
	bestLeft := -1
	var bestK, bestV string
	for i := 0; i < len(s); i++ {
		if s[i] != '.' {
			continue
		}
		left, right := s[:i], s[i+1:]
		if left == "" || right == "" || monoCompoundInfix(left) {
			continue
		}
		lk, ok1 := convertMonoTypeKey(left)
		rv, ok2 := convertMonoTypeKey(right)
		if !ok1 || !ok2 {
			continue
		}
		if len(left) > bestLeft {
			bestLeft = len(left)
			bestK, bestV = lk, rv
		}
	}
	if bestLeft < 0 {
		return "", "", false
	}
	return bestK, bestV, true
}

func monoCompoundInfix(s string) bool {
	for _, p := range []string{".slice.", ".map.", ".array.", ".chan."} {
		if strings.Contains(s, p) {
			return true
		}
	}
	for _, p := range []string{".slice", ".map", ".array", ".chan"} {
		i := strings.Index(s, p)
		if i < 0 {
			continue
		}
		end := i + len(p)
		if end == len(s) || s[end] == '.' || s[end] == '$' {
			return true
		}
	}
	return false
}
