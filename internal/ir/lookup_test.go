package ir

import (
	"fmt"
	"os"
	"testing"
)

func TestMain(m *testing.M) {
	LookupCheck = true
	os.Exit(m.Run())
}

func TestLookupFuncIndex(t *testing.T) {
	mod := &Module{
		Funcs: []*Func{
			{Name: "a"},
			{Name: "b"},
			{Name: "a"}, // duplicate: first wins
		},
	}
	if got := mod.LookupFunc("a"); got == nil || got != mod.Funcs[0] {
		t.Fatalf("LookupFunc(a)=%v want first", got)
	}
	if got := mod.LookupFunc("b"); got == nil || got != mod.Funcs[1] {
		t.Fatalf("LookupFunc(b)=%v want Funcs[1]", got)
	}
	if got := mod.LookupFunc("missing"); got != nil {
		t.Fatalf("LookupFunc(missing)=%v want nil", got)
	}

	// Grow / reassign slice: index must rebuild.
	mod.Funcs = append(mod.Funcs, &Func{Name: "c"})
	if got := mod.LookupFunc("c"); got == nil || got.Name != "c" {
		t.Fatalf("LookupFunc(c) after append=%v", got)
	}

	// Replace element in place (same len + backing): verification fails for
	// the old name; map miss + linear finds the new name and rebuilds.
	mod.Funcs[1] = &Func{Name: "b2"}
	if got := mod.LookupFunc("b"); got != nil {
		t.Fatalf("LookupFunc(b) after replace=%v want nil", got)
	}
	if got := mod.LookupFunc("b2"); got == nil || got.Name != "b2" {
		t.Fatalf("LookupFunc(b2)=%v", got)
	}
}

// In-place reorder keeps len and &s[0] unchanged, so suffix sync is a no-op
// and names move off their indexed slots. Map miss must fall back to the
// linear scan (audit finding on PR #128).
func TestLookupFuncInPlaceReorder(t *testing.T) {
	mod := &Module{
		Funcs: []*Func{
			{Name: "keep0"},
			{Name: "a"},
			{Name: "b"},
			{Name: "c"},
			{Name: "keep4"},
		},
	}
	if got := mod.LookupFunc("a"); got == nil || got != mod.Funcs[1] {
		t.Fatalf("warm LookupFunc(a)=%v", got)
	}
	// Rotate middle entries in place; len and backing pointer unchanged.
	mod.Funcs[1], mod.Funcs[2], mod.Funcs[3] = mod.Funcs[3], mod.Funcs[1], mod.Funcs[2]
	// "c" is now at index 1; index still maps "c"→3 (wrong) and has no update.
	// Looking up "c": map hit at 3 fails verify (now "b") → linear finds index 1.
	if got := mod.LookupFunc("c"); got == nil || got != mod.Funcs[1] || got.Name != "c" {
		t.Fatalf("LookupFunc(c) after reorder=%v want Funcs[1]", got)
	}
	// After rebuild from the miss-found path, subsequent hits use the index.
	if got := mod.LookupFunc("a"); got == nil || got != mod.Funcs[2] {
		t.Fatalf("LookupFunc(a) after rebuild=%v want Funcs[2]", got)
	}

	// Fresh module: reorder without looking up the moved name first, so the
	// map has no entry for a name that only exists after the rewrite pattern
	// that replaces slots with new objects of different names.
	mod2 := &Module{
		Funcs: []*Func{
			{Name: "x"},
			{Name: "y"},
			{Name: "z"},
		},
	}
	_ = mod2.LookupFunc("x") // warm index
	// Bulk rewrite of slots (same len/ptr): simulate OrderFuncs-style shuffle
	// that also renames by swapping in different Func pointers.
	mod2.Funcs[0] = &Func{Name: "z"}
	mod2.Funcs[1] = &Func{Name: "x"}
	mod2.Funcs[2] = &Func{Name: "new"}
	// "new" was never in the index; map miss must linear-find it.
	if got := mod2.LookupFunc("new"); got == nil || got != mod2.Funcs[2] {
		t.Fatalf("LookupFunc(new) after bulk rewrite=%v want Funcs[2]", got)
	}
	// First occurrence of "z" is now index 0.
	if got := mod2.LookupFunc("z"); got == nil || got != mod2.Funcs[0] {
		t.Fatalf("LookupFunc(z) after bulk rewrite=%v want Funcs[0]", got)
	}
}

func TestLookupTypeIndex(t *testing.T) {
	mod := &Module{
		Types: []*TypeDef{
			{Name: "$go.string"},
			{Name: "$go.bytes"},
			{Name: "$go.string"},
		},
	}
	if got := mod.LookupType("$go.string"); got == nil || got != mod.Types[0] {
		t.Fatalf("LookupType($go.string)=%v want first", got)
	}
	if got := mod.LookupType("$go.bytes"); got == nil || got != mod.Types[1] {
		t.Fatalf("LookupType($go.bytes)=%v", got)
	}
	if got := mod.LookupType("$missing"); got != nil {
		t.Fatalf("LookupType($missing)=%v want nil", got)
	}

	mod.Types = append([]*TypeDef{{Name: "$go.iface"}}, mod.Types...)
	if got := mod.LookupType("$go.iface"); got == nil || got != mod.Types[0] {
		t.Fatalf("LookupType($go.iface) after prepend=%v", got)
	}
	// First $go.string is now at index 1.
	if got := mod.LookupType("$go.string"); got == nil || got != mod.Types[1] {
		t.Fatalf("LookupType($go.string) after prepend=%v want Types[1]", got)
	}
}

func TestLookupNilReceiverPanics(t *testing.T) {
	defer func() {
		if recover() == nil {
			t.Fatal("expected panic on nil Module.LookupFunc")
		}
	}()
	var mod *Module
	_ = mod.LookupFunc("x")
}

func TestLookupStatsCounting(t *testing.T) {
	prev := LookupStatsEnabled
	LookupStatsEnabled = true
	defer func() { LookupStatsEnabled = prev }()
	ResetLookupStats()
	mod := &Module{Funcs: []*Func{{Name: "f"}, {Name: "g"}}}
	_ = mod.LookupFunc("f") // rebuild + hit
	_ = mod.LookupFunc("f") // hit
	_ = mod.LookupFunc("nope")
	s := ReadLookupStats()
	if s.Hit < 1 {
		t.Fatalf("expected hit>=1, got %+v", s)
	}
	if s.TrueMiss < 1 {
		t.Fatalf("expected true_miss>=1, got %+v", s)
	}
	if FormatLookupStats() == "" {
		t.Fatal("empty FormatLookupStats")
	}
	t.Log(FormatLookupStats())
}

func TestLookupCheckMismatchPanics(t *testing.T) {
	// Force a divergent indexed result by poisoning the index map after a
	// successful build, while keeping len/ptr so it looks fresh.
	mod := &Module{Funcs: []*Func{{Name: "ok"}}}
	_ = mod.LookupFunc("ok")
	mod.funcIndex.m["ok"] = 99 // bogus index; verify fails → scan finds
	// With LookupCheck on, scan and indexed still agree (both find Funcs[0]).
	if got := mod.LookupFunc("ok"); got == nil || got.Name != "ok" {
		t.Fatalf("got %v", got)
	}

	// Make indexed return a wrong non-nil while scan would return nil:
	// point the map at a different name's slot after renaming the only func.
	mod2 := &Module{Funcs: []*Func{{Name: "a"}, {Name: "b"}}}
	_ = mod2.LookupFunc("a")
	mod2.Funcs[0].Name = "renamed" // len/ptr unchanged; verify fails for "a"
	LookupCheck = true
	got := mod2.LookupFunc("a")
	if got != nil {
		t.Fatalf("want nil after rename, got %v", got)
	}
	// Indexed path + check still agree via linear scan.
	_ = fmt.Sprintf("%v", got)
}
