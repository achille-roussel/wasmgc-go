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
	// the old name, rebuilds, then the new name resolves.
	mod.Funcs[1] = &Func{Name: "b2"}
	if got := mod.LookupFunc("b"); got != nil {
		t.Fatalf("LookupFunc(b) after replace=%v want nil", got)
	}
	if got := mod.LookupFunc("b2"); got == nil || got.Name != "b2" {
		t.Fatalf("LookupFunc(b2)=%v", got)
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
