package ir

import (
	"strings"
	"testing"
)

// sanitizeTypeKeyLegacy is the historical 14-step ReplaceAll chain. Tests pin
// the optimized single-pass sanitizeTypeKey to this exact output.
func sanitizeTypeKeyLegacy(s string) string {
	s = strings.ReplaceAll(s, "*", "ptr_")
	s = strings.ReplaceAll(s, "[", "arr_")
	s = strings.ReplaceAll(s, "]", "")
	s = strings.ReplaceAll(s, ".", "_")
	s = strings.ReplaceAll(s, "/", "_")
	s = strings.ReplaceAll(s, " ", "_")
	s = strings.ReplaceAll(s, "{}", "empty")
	s = strings.ReplaceAll(s, "{", "_")
	s = strings.ReplaceAll(s, "}", "_")
	s = strings.ReplaceAll(s, "(", "_")
	s = strings.ReplaceAll(s, ")", "_")
	s = strings.ReplaceAll(s, ",", "_")
	s = strings.ReplaceAll(s, "$", "_")
	return s
}

func TestSanitizeTypeKeyMatchesLegacy(t *testing.T) {
	cases := []string{
		"",
		"int",
		"string",
		"[]byte",
		"[]uint8",
		"[3]uint8",
		"[0]uint8",
		"*int",
		"**main.T",
		"map[string]int",
		"map[string][]uint8",
		"chan int",
		"chan_int",
		"func(int) string",
		"func(a int, b string) (int, error)",
		"interface{}",
		"any",
		"struct{}",
		"struct{A:int}",
		"struct{TextMarshaler:encoding.TextMarshaler}",
		"struct{ F []byte; G map[string]int }",
		"main.Pair$[]uint8",
		"main.Pair$slice.uint8",
		"main.Pair$string",
		"*main.Pair$[]uint8",
		"encoding/json.RawMessage",
		"encoding.json.v2.arshaler",
		"[]*main.T",
		"[2]*main.T",
		"map[*string]*int",
		"interface{Unwrap() error}",
		"interface{ Error() string; Unwrap() error }",
		// ]-deletion creates adjacent "{}" before the empty rewrite.
		"{]}",
		"{]]}",
		"interface{]}",
		"{{}}",
		"{}}",
		"{[}",
		"{*}",
		"{ }",
		"a$b$c",
		"pkg.Type",
		"*/.[ ]{}(),$",
	}
	for _, in := range cases {
		got := sanitizeTypeKey(in)
		want := sanitizeTypeKeyLegacy(in)
		if got != want {
			t.Errorf("sanitizeTypeKey(%q)=%q want legacy %q", in, got, want)
		}
	}
}

func TestSanitizeTypeKeyExhaustiveASCII(t *testing.T) {
	// Short strings over the special alphabet + a few letters catch ordering
	// / overlap differences vs chained ReplaceAll.
	alphabet := []byte("a*[]{}/. $,()$_x")
	var buf [3]byte
	var check func(depth int)
	check = func(depth int) {
		if depth == len(buf) {
			in := string(buf[:])
			got := sanitizeTypeKey(in)
			want := sanitizeTypeKeyLegacy(in)
			if got != want {
				t.Fatalf("sanitizeTypeKey(%q)=%q want %q", in, got, want)
			}
			return
		}
		for _, c := range alphabet {
			buf[depth] = c
			check(depth + 1)
		}
	}
	check(0)
}

func TestFieldHelperTypeReachableCache(t *testing.T) {
	s := &InstantiatedSet{
		ReflectReachable: map[string]bool{
			"struct{A:int}": true,
			"*main.T":       true,
		},
		TypeForInspectedKeys: map[string]bool{
			"main.Pair$[]uint8":     true,
			"main.Pair$slice.uint8": true,
			"main.Pair$string":      true,
			"interface{}":           true,
		},
	}
	// Encoded suffixes that the old linear scan would accept.
	live := []string{
		"struct_A:int_",
		"main_T",
		"ptr_main_T",
		"main_Pair_arr_uint8",
		"main_Pair_string",
		"interfaceempty",
	}
	for _, enc := range live {
		if !fieldHelperTypeReachable(s, enc) {
			t.Errorf("fieldHelperTypeReachable(%q)=false, want true", enc)
		}
	}
	if fieldHelperTypeReachable(s, "time_Time") {
		t.Error("time_Time must stay unreachable")
	}
	// Cache must be populated and reused.
	if s.sanitizedFieldKeys == nil {
		t.Fatal("expected sanitizedFieldKeys cache after lookup")
	}
	first := s.sanitizedFieldKeys
	_ = s.sanitizedFieldKeySet()
	if s.sanitizedFieldKeys == nil || len(s.sanitizedFieldKeys) != len(first) {
		t.Fatal("sanitizedFieldKeySet must reuse the cached map")
	}
	for _, enc := range live {
		if !s.sanitizedFieldKeys[enc] {
			t.Errorf("cache missing %q", enc)
		}
	}
}

func TestFieldHelperTypeReachableInstantiatedFallback(t *testing.T) {
	s := &InstantiatedSet{
		Instantiated: map[string]bool{"struct{A:int}": true},
	}
	if !fieldHelperTypeReachable(s, "struct_A:int_") {
		t.Fatal("Instantiated fallback must match when ReflectReachable is nil")
	}
}
