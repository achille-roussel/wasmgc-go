package ir

import "testing"

func TestNormalizeTypeForKey(t *testing.T) {
	cases := []struct {
		in, want string
	}{
		{"int", "int"},
		{"slice.uint8", "[]uint8"},
		{"slice.string", "[]string"},
		{"slice.any", "[]any"},
		{"main.Pair$slice.uint8", "main.Pair$[]uint8"},
		{"main.Pair$string", "main.Pair$string"},
		{"slice.main.Pair$string", "[]main.Pair$string"},
		{"*main.Pair$string", "*main.Pair$string"},
		{"map.string.int", "map[string]int"},
		{"map.string.slice.uint8", "map[string][]uint8"},
		{"array.2.int", "[2]int"},
		{"chan.int", "chan_int"},
		{"[]uint8", "[]uint8"},
		{"map[string]int", "map[string]int"},
	}
	for _, c := range cases {
		if got := NormalizeTypeForKey(c.in); got != c.want {
			t.Errorf("NormalizeTypeForKey(%q)=%q want %q", c.in, got, c.want)
		}
	}
}

func TestFieldHelperMatchesNormalizedGeneric(t *testing.T) {
	s := &InstantiatedSet{
		ReflectReachable:     map[string]bool{},
		TypeForInspectedKeys: map[string]bool{"main.Pair$[]uint8": true, "main.Pair$string": true},
	}
	if !fieldHelperTypeReachable(s, "main_Pair_arr_uint8") {
		t.Fatal("Pair[[]byte] fieldType must stay live")
	}
	if !fieldHelperTypeReachable(s, "main_Pair_string") {
		t.Fatal("Pair[string] fieldType must stay live")
	}
	// Mono TypeFor spelling before normalize still matches via aliases.
	s2 := &InstantiatedSet{
		TypeForInspectedKeys: map[string]bool{"main.Pair$slice.uint8": true},
	}
	if !fieldHelperTypeReachable(s2, "main_Pair_arr_uint8") {
		t.Fatal("mono TypeFor spelling must match fieldType enc")
	}
}
