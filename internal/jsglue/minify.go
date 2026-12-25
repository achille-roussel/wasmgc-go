package jsglue

import (
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"
)

// MinifyJS produces a compact, deterministic form of an ES module.
// It strips comments, collapses whitespace, and mangles top-level function
// and lexical binding names that are not listed in keep. Strings, template
// literals, and regex literals are preserved exactly.
func MinifyJS(src string, keep map[string]bool) (string, error) {
	toks, err := tokenizeJS(src)
	if err != nil {
		return "", err
	}
	names := topLevelNames(toks)
	mangled := map[string]string{}
	n := 0
	for _, name := range names {
		if keep[name] {
			continue
		}
		mangled[name] = mangleID(n)
		n++
	}
	var b strings.Builder
	b.Grow(len(src) / 2)
	prevKind := tokOther
	prevText := ""
	for i := 0; i < len(toks); i++ {
		t := toks[i]
		if t.kind == tokComment {
			continue
		}
		if t.kind == tokSpace {
			next := nextSignificant(toks, i+1)
			if needsSpace(prevKind, prevText, next) {
				b.WriteByte(' ')
				prevKind = tokSpace
				prevText = " "
			}
			continue
		}
		text := t.text
		if t.kind == tokIdent {
			if rep, ok := mangled[text]; ok {
				text = rep
			}
		}
		b.WriteString(text)
		prevKind = t.kind
		prevText = text
	}
	return strings.TrimSpace(b.String()), nil
}

type tokKind int

const (
	tokOther tokKind = iota
	tokIdent
	tokNumber
	tokString
	tokTemplate
	tokRegex
	tokComment
	tokSpace
	tokPunct
)

type token struct {
	kind tokKind
	text string
}

func nextSignificant(toks []token, i int) token {
	for ; i < len(toks); i++ {
		if toks[i].kind == tokSpace || toks[i].kind == tokComment {
			continue
		}
		return toks[i]
	}
	return token{}
}

func tokenizeJS(src string) ([]token, error) {
	var out []token
	i := 0
	prevSignificant := tokOther
	prevText := ""
	for i < len(src) {
		c := src[i]
		if c == '/' && i+1 < len(src) {
			if src[i+1] == '/' {
				j := i + 2
				for j < len(src) && src[j] != '\n' && src[j] != '\r' {
					j++
				}
				out = append(out, token{tokComment, src[i:j]})
				i = j
				continue
			}
			if src[i+1] == '*' {
				j := i + 2
				for j+1 < len(src) && !(src[j] == '*' && src[j+1] == '/') {
					j++
				}
				if j+1 >= len(src) {
					return nil, fmt.Errorf("jsglue: unterminated block comment")
				}
				j += 2
				out = append(out, token{tokComment, src[i:j]})
				i = j
				continue
			}
			if canStartRegex(prevSignificant, prevText) {
				j, err := scanRegex(src, i)
				if err != nil {
					return nil, err
				}
				out = append(out, token{tokRegex, src[i:j]})
				prevSignificant = tokRegex
				prevText = src[i:j]
				i = j
				continue
			}
		}
		if c == '"' || c == '\'' {
			j, err := scanString(src, i)
			if err != nil {
				return nil, err
			}
			out = append(out, token{tokString, src[i:j]})
			prevSignificant = tokString
			prevText = src[i:j]
			i = j
			continue
		}
		if c == '`' {
			j, err := scanTemplate(src, i)
			if err != nil {
				return nil, err
			}
			out = append(out, token{tokTemplate, src[i:j]})
			prevSignificant = tokTemplate
			prevText = src[i:j]
			i = j
			continue
		}
		if isIdentStart(src, i) {
			j := scanIdent(src, i)
			text := src[i:j]
			out = append(out, token{tokIdent, text})
			prevSignificant = tokIdent
			prevText = text
			i = j
			continue
		}
		if (c >= '0' && c <= '9') || (c == '.' && i+1 < len(src) && src[i+1] >= '0' && src[i+1] <= '9') {
			j := scanNumber(src, i)
			out = append(out, token{tokNumber, src[i:j]})
			prevSignificant = tokNumber
			prevText = src[i:j]
			i = j
			continue
		}
		if unicode.IsSpace(rune(c)) {
			j := i + 1
			for j < len(src) {
				r, size := utf8.DecodeRuneInString(src[j:])
				if !unicode.IsSpace(r) {
					break
				}
				j += size
			}
			out = append(out, token{tokSpace, src[i:j]})
			i = j
			continue
		}
		cand := []string{">>>", "...", "===", "!==", "=>", "++", "--", "==", "!=", "<=", ">=", "<<", ">>", "&&", "||", "??", "?."}
		matched := ""
		for _, p := range cand {
			if strings.HasPrefix(src[i:], p) && len(p) > len(matched) {
				matched = p
			}
		}
		if matched != "" {
			out = append(out, token{tokPunct, matched})
			prevSignificant = tokPunct
			prevText = matched
			i += len(matched)
			continue
		}
		out = append(out, token{tokPunct, string(c)})
		prevSignificant = tokPunct
		prevText = string(c)
		i++
	}
	return out, nil
}

func isIdentStart(src string, i int) bool {
	r, _ := utf8.DecodeRuneInString(src[i:])
	return r == '_' || r == '$' || unicode.IsLetter(r)
}

func isIdentContinue(r rune) bool {
	return r == '_' || r == '$' || unicode.IsLetter(r) || unicode.IsDigit(r)
}

func scanIdent(src string, i int) int {
	j := i
	for j < len(src) {
		r, size := utf8.DecodeRuneInString(src[j:])
		if !isIdentContinue(r) {
			break
		}
		j += size
	}
	return j
}

func scanNumber(src string, i int) int {
	j := i
	if src[j] == '0' && j+1 < len(src) && (src[j+1] == 'x' || src[j+1] == 'X' || src[j+1] == 'b' || src[j+1] == 'B' || src[j+1] == 'o' || src[j+1] == 'O') {
		j += 2
		for j < len(src) {
			c := src[j]
			if (c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F') || c == '_' {
				j++
				continue
			}
			break
		}
		if j < len(src) && (src[j] == 'n' || src[j] == 'N') {
			j++
		}
		return j
	}
	for j < len(src) {
		c := src[j]
		if c >= '0' && c <= '9' || c == '.' || c == '_' {
			j++
			continue
		}
		if c == 'e' || c == 'E' {
			j++
			if j < len(src) && (src[j] == '+' || src[j] == '-') {
				j++
			}
			continue
		}
		if c == 'n' {
			j++
		}
		break
	}
	return j
}

func scanString(src string, i int) (int, error) {
	q := src[i]
	j := i + 1
	for j < len(src) {
		c := src[j]
		if c == '\\' {
			j += 2
			continue
		}
		if c == q {
			return j + 1, nil
		}
		if c == '\n' || c == '\r' {
			return 0, fmt.Errorf("jsglue: unterminated string literal")
		}
		j++
	}
	return 0, fmt.Errorf("jsglue: unterminated string literal")
}

func scanTemplate(src string, i int) (int, error) {
	j := i + 1
	for j < len(src) {
		c := src[j]
		if c == '\\' {
			j += 2
			continue
		}
		if c == '`' {
			return j + 1, nil
		}
		if c == '$' && j+1 < len(src) && src[j+1] == '{' {
			j += 2
			depth := 1
			for j < len(src) && depth > 0 {
				switch src[j] {
				case '\\':
					j += 2
				case '`':
					var err error
					j, err = scanTemplate(src, j)
					if err != nil {
						return 0, err
					}
				case '"', '\'':
					var err error
					j, err = scanString(src, j)
					if err != nil {
						return 0, err
					}
				case '{':
					depth++
					j++
				case '}':
					depth--
					j++
				default:
					j++
				}
			}
			continue
		}
		j++
	}
	return 0, fmt.Errorf("jsglue: unterminated template literal")
}

func scanRegex(src string, i int) (int, error) {
	j := i + 1
	inClass := false
	for j < len(src) {
		c := src[j]
		if c == '\\' {
			j += 2
			continue
		}
		if c == '[' {
			inClass = true
			j++
			continue
		}
		if c == ']' && inClass {
			inClass = false
			j++
			continue
		}
		if c == '/' && !inClass {
			j++
			for j < len(src) {
				r, size := utf8.DecodeRuneInString(src[j:])
				if !unicode.IsLetter(r) {
					break
				}
				j += size
			}
			return j, nil
		}
		if c == '\n' || c == '\r' {
			return 0, fmt.Errorf("jsglue: unterminated regexp literal")
		}
		j++
	}
	return 0, fmt.Errorf("jsglue: unterminated regexp literal")
}

func canStartRegex(prev tokKind, prevText string) bool {
	switch prev {
	case tokOther:
		return true
	case tokIdent:
		switch prevText {
		case "return", "throw", "case", "else", "do", "in", "of", "typeof", "void", "delete", "await", "yield", "new":
			return true
		default:
			return false
		}
	case tokPunct:
		switch prevText {
		case ")", "]", "}", "++", "--":
			return false
		default:
			return true
		}
	case tokNumber, tokString, tokTemplate, tokRegex:
		return false
	default:
		return true
	}
}

func topLevelNames(toks []token) []string {
	var names []string
	seen := map[string]bool{}
	depth := 0
	add := func(name string) {
		if name == "" || seen[name] || isJSKeyword(name) {
			return
		}
		seen[name] = true
		names = append(names, name)
	}
	for i := 0; i < len(toks); i++ {
		t := toks[i]
		if t.kind == tokPunct {
			switch t.text {
			case "{", "(", "[":
				depth++
			case "}", ")", "]":
				if depth > 0 {
					depth--
				}
			}
		}
		if depth != 0 || t.kind != tokIdent {
			continue
		}
		// Top-level only. Nested function names are often object-shorthand
		// keys (e.g. createScheduler's park/ready); renaming every ident
		// occurrence would change those property names.
		switch t.text {
		case "function", "class", "const", "let", "var":
			add(nextIdent(toks, i+1))
		}
	}
	return names
}

func isJSKeyword(name string) bool {
	switch name {
	case "break", "case", "catch", "class", "const", "continue", "debugger",
		"default", "delete", "do", "else", "enum", "export", "extends",
		"false", "finally", "for", "function", "if", "import", "in",
		"instanceof", "new", "null", "return", "super", "switch", "this",
		"throw", "true", "try", "typeof", "var", "void", "while", "with",
		"yield", "let", "static", "await", "async":
		return true
	default:
		return false
	}
}

func nextIdent(toks []token, i int) string {
	for ; i < len(toks); i++ {
		if toks[i].kind == tokSpace || toks[i].kind == tokComment {
			continue
		}
		if toks[i].kind == tokIdent {
			return toks[i].text
		}
		return ""
	}
	return ""
}

func needsSpace(prevKind tokKind, prevText string, next token) bool {
	if next.kind == 0 && next.text == "" {
		return false
	}
	if prevKind == tokOther || prevKind == tokSpace {
		return false
	}
	if prevKind == tokIdent || prevKind == tokNumber {
		if next.kind == tokIdent || next.kind == tokNumber || next.kind == tokString || next.kind == tokTemplate || next.kind == tokRegex {
			return true
		}
		if next.kind == tokPunct && (next.text == "+" || next.text == "-") {
			return true
		}
	}
	if prevKind == tokPunct && (prevText == "+" || prevText == "-") && next.kind == tokPunct && (next.text == "+" || next.text == "-" || next.text == "++" || next.text == "--") {
		return true
	}
	return false
}

func mangleID(n int) string {
	const alphabet = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ"
	if n < len(alphabet) {
		return string(alphabet[n])
	}
	n -= len(alphabet)
	var b []byte
	for {
		b = append(b, alphabet[n%len(alphabet)])
		n = n/len(alphabet) - 1
		if n < 0 {
			break
		}
	}
	for i, j := 0, len(b)-1; i < j; i, j = i+1, j-1 {
		b[i], b[j] = b[j], b[i]
	}
	return "$" + string(b)
}
