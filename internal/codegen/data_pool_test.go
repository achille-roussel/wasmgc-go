package codegen

import (
	"bytes"
	"testing"

	"github.com/achille-roussel/wasmgc-go/internal/ir"
)

func TestBuildDataPool_exactDedupAndSubstring(t *testing.T) {
	datas := []*ir.Data{
		{Name: "$lit0", Bytes: []byte("hello world")},
		{Name: "$lit1", Bytes: []byte("hello")},
		{Name: "$lit2", Bytes: []byte("hello")},
		{Name: "$lit3", Bytes: []byte("xyz")},
		{Name: "$lit4", Bytes: []byte{}},
	}
	pool := buildDataPool(datas)
	if got := string(pool.bytes); got != "hello worldxyz" {
		t.Fatalf("pool bytes = %q, want %q", got, "hello worldxyz")
	}
	if pool.off["$lit0"] != 0 {
		t.Fatalf("lit0 offset = %d, want 0", pool.off["$lit0"])
	}
	if pool.off["$lit1"] != 0 {
		t.Fatalf("lit1 (substring) offset = %d, want 0", pool.off["$lit1"])
	}
	if pool.off["$lit2"] != 0 {
		t.Fatalf("lit2 (exact dedup) offset = %d, want 0", pool.off["$lit2"])
	}
	if pool.off["$lit3"] != len("hello world") {
		t.Fatalf("lit3 offset = %d, want %d", pool.off["$lit3"], len("hello world"))
	}
	if pool.off["$lit4"] != 0 {
		t.Fatalf("empty lit offset = %d, want 0", pool.off["$lit4"])
	}
}

func TestBuildDataPool_deterministic(t *testing.T) {
	datas := []*ir.Data{
		{Name: "$a", Bytes: []byte("ab")},
		{Name: "$b", Bytes: []byte("cd")},
		{Name: "$c", Bytes: []byte("abcd")},
	}
	p1 := buildDataPool(datas)
	p2 := buildDataPool(datas)
	if !bytes.Equal(p1.bytes, p2.bytes) {
		t.Fatalf("non-deterministic pool: %q vs %q", p1.bytes, p2.bytes)
	}
	for _, d := range datas {
		if p1.off[d.Name] != p2.off[d.Name] {
			t.Fatalf("non-deterministic offset for %s", d.Name)
		}
	}
	// Longer payload first (equal freq) → "abcd" alone; "ab"/"cd" are substrings.
	if string(p1.bytes) != "abcd" {
		t.Fatalf("want single abcd placement, got %q", p1.bytes)
	}
}

func TestBuildDataPool_freqTiebreakSameLength(t *testing.T) {
	datas := []*ir.Data{
		{Name: "$rare", Bytes: []byte("abcd")},
		{Name: "$hot", Bytes: []byte("efgh")},
	}
	freq := map[string]int{"$hot": 100, "$rare": 1}
	pool := buildDataPoolWithFreq(datas, freq)
	if pool.off["$hot"] != 0 {
		t.Fatalf("same-length hot payload should be at offset 0, got %d (pool=%q)", pool.off["$hot"], pool.bytes)
	}
	if pool.off["$rare"] != 4 {
		t.Fatalf("rare offset = %d, want 4", pool.off["$rare"])
	}
}

func TestBuildDataPool_empty(t *testing.T) {
	pool := buildDataPool(nil)
	if len(pool.bytes) != 0 || len(pool.off) != 0 {
		t.Fatalf("empty input should yield empty pool: %+v", pool)
	}
}
