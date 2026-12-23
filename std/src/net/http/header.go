// Header map for the wasmgc net/http rewrite.
package http

// CanonicalMIMEHeaderKey is the canonical form of an HTTP header key:
// the first letter and any letter after '-' are upper-cased, the rest
// lower-cased. Invalid bytes leave the key unchanged.
func CanonicalMIMEHeaderKey(s string) string {
	upper := true
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !validHeaderFieldByte(c) {
			return s
		}
		if upper && 'a' <= c && c <= 'z' {
			return canonicalMIMEHeaderKey(s)
		}
		if !upper && 'A' <= c && c <= 'Z' {
			return canonicalMIMEHeaderKey(s)
		}
		upper = c == '-'
	}
	return s
}

// CanonicalHeaderKey is an alias of CanonicalMIMEHeaderKey.
func CanonicalHeaderKey(s string) string { return CanonicalMIMEHeaderKey(s) }

func canonicalMIMEHeaderKey(s string) string {
	b := []byte(s)
	upper := true
	for i, c := range b {
		if upper && 'a' <= c && c <= 'z' {
			b[i] = c - ('a' - 'A')
		} else if !upper && 'A' <= c && c <= 'Z' {
			b[i] = c + ('a' - 'A')
		}
		upper = c == '-'
	}
	return string(b)
}

func validHeaderFieldByte(c byte) bool {
	if c >= 128 {
		return false
	}
	if '0' <= c && c <= '9' || 'a' <= c && c <= 'z' || 'A' <= c && c <= 'Z' {
		return true
	}
	switch c {
	case '!', '#', '$', '%', '&', '\'', '*', '+', '-', '.', '^', '_', '`', '|', '~':
		return true
	}
	return false
}

// A Header represents the key-value pairs in an HTTP header.
// Keys should be in canonical form, as returned by CanonicalHeaderKey.
type Header map[string][]string

// Add appends value to the values associated with key.
func (h Header) Add(key, value string) {
	if h == nil {
		panic("assignment to entry in nil map")
	}
	key = CanonicalMIMEHeaderKey(key)
	h[key] = append(h[key], value)
}

// Set replaces the values associated with key with a single value.
func (h Header) Set(key, value string) {
	if h == nil {
		panic("assignment to entry in nil map")
	}
	h[CanonicalMIMEHeaderKey(key)] = []string{value}
}

// Get returns the first value associated with key, or "".
func (h Header) Get(key string) string {
	if h == nil {
		return ""
	}
	v := h[CanonicalMIMEHeaderKey(key)]
	if len(v) == 0 {
		return ""
	}
	return v[0]
}

// Values returns all values associated with key. The slice is not a copy.
func (h Header) Values(key string) []string {
	if h == nil {
		return nil
	}
	return h[CanonicalMIMEHeaderKey(key)]
}

// Del deletes the values associated with key.
func (h Header) Del(key string) {
	if h == nil {
		return
	}
	delete(h, CanonicalMIMEHeaderKey(key))
}

// Clone returns a copy of h or nil if h is nil.
func (h Header) Clone() Header {
	if h == nil {
		return nil
	}
	h2 := make(Header, len(h))
	for k, vv := range h {
		if vv == nil {
			h2[k] = nil
		} else {
			cp := make([]string, len(vv))
			copy(cp, vv)
			h2[k] = cp
		}
	}
	return h2
}
