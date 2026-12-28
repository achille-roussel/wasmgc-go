package ir

import (
	"fmt"
	"os"
	"sync/atomic"
	"unsafe"
)

// LookupCheck enables a test-only cross-check: every LookupFunc / LookupType
// also runs the linear scan and panics if the results differ.
// Set via TestMain or WASMGC_LOOKUP_CHECK=1.
var LookupCheck bool

// LookupStatsEnabled turns on outcome counters. Set via WASMGC_LOOKUP_STATS=1.
// Off by default so the hot path pays no atomic cost.
var LookupStatsEnabled bool

func init() {
	if os.Getenv("WASMGC_LOOKUP_CHECK") == "1" {
		LookupCheck = true
	}
	if os.Getenv("WASMGC_LOOKUP_STATS") == "1" {
		LookupStatsEnabled = true
	}
}

// Lookup outcome counters (process-wide). Updated only when LookupStatsEnabled.
var (
	LookupHit       atomic.Uint64 // index current; verified hit
	LookupRebuild   atomic.Uint64 // stale index rebuilt; then verified hit
	LookupMissFound atomic.Uint64 // index miss / verify fail; linear scan found
	LookupTrueMiss  atomic.Uint64 // linear scan returned nil
)

func noteLookup(hit, rebuild, missFound, trueMiss bool) {
	if !LookupStatsEnabled {
		return
	}
	switch {
	case hit:
		LookupHit.Add(1)
	case rebuild:
		LookupRebuild.Add(1)
	case missFound:
		LookupMissFound.Add(1)
	case trueMiss:
		LookupTrueMiss.Add(1)
	}
}

// LookupStats is a snapshot of lookup outcome counters.
type LookupStats struct {
	Hit, Rebuild, MissFound, TrueMiss uint64
}

// ReadLookupStats returns the current counters.
func ReadLookupStats() LookupStats {
	return LookupStats{
		Hit:       LookupHit.Load(),
		Rebuild:   LookupRebuild.Load(),
		MissFound: LookupMissFound.Load(),
		TrueMiss:  LookupTrueMiss.Load(),
	}
}

// ResetLookupStats zeroes the outcome counters.
func ResetLookupStats() {
	LookupHit.Store(0)
	LookupRebuild.Store(0)
	LookupMissFound.Store(0)
	LookupTrueMiss.Store(0)
}

// FormatLookupStats returns a one-line summary of the counters.
func FormatLookupStats() string {
	s := ReadLookupStats()
	return fmt.Sprintf("lookup stats: hit=%d rebuild=%d miss_found=%d true_miss=%d",
		s.Hit, s.Rebuild, s.MissFound, s.TrueMiss)
}

// nameIndex is a lazy name→first-index map keyed off a slice's length and
// backing-array pointer. Call sites freely reassign Module.Funcs / Types, so
// the index is never updated on write. On use: same &s[0] with a larger len
// indexes only the new suffix (append-heavy Populate); shrink or reallocation
// does a full rebuild. First occurrence wins, matching the linear scan.
type nameIndex struct {
	m   map[string]int
	len int
	ptr unsafe.Pointer // &s[0], or nil when len==0
}

func sliceDataPtr[T any](s []T) unsafe.Pointer {
	if len(s) == 0 {
		return nil
	}
	return unsafe.Pointer(&s[0])
}

// syncFuncs brings the index up to date with funcs.
// Same backing pointer with a larger len only indexes the new suffix
// (append-heavy Populate); shrink or reallocation does a full rebuild.
// Returns whether a full rebuild ran (for stats).
func (idx *nameIndex) syncFuncs(funcs []*Func) (fullRebuild bool) {
	n := len(funcs)
	ptr := sliceDataPtr(funcs)
	if idx.m == nil || idx.ptr != ptr || n < idx.len {
		*idx = rebuildFuncIndex(funcs)
		return true
	}
	if n > idx.len {
		for i := idx.len; i < n; i++ {
			f := funcs[i]
			if f == nil {
				continue
			}
			if _, ok := idx.m[f.Name]; !ok {
				idx.m[f.Name] = i
			}
		}
		idx.len = n
	}
	return false
}

// syncTypes is the Types counterpart of syncFuncs.
func (idx *nameIndex) syncTypes(types []*TypeDef) (fullRebuild bool) {
	n := len(types)
	ptr := sliceDataPtr(types)
	if idx.m == nil || idx.ptr != ptr || n < idx.len {
		*idx = rebuildTypeIndex(types)
		return true
	}
	if n > idx.len {
		for i := idx.len; i < n; i++ {
			t := types[i]
			if t == nil {
				continue
			}
			if _, ok := idx.m[t.Name]; !ok {
				idx.m[t.Name] = i
			}
		}
		idx.len = n
	}
	return false
}

func rebuildFuncIndex(funcs []*Func) nameIndex {
	m := make(map[string]int, len(funcs))
	for i, f := range funcs {
		if f == nil {
			continue
		}
		if _, ok := m[f.Name]; !ok {
			m[f.Name] = i
		}
	}
	return nameIndex{m: m, len: len(funcs), ptr: sliceDataPtr(funcs)}
}

func rebuildTypeIndex(types []*TypeDef) nameIndex {
	m := make(map[string]int, len(types))
	for i, t := range types {
		if t == nil {
			continue
		}
		if _, ok := m[t.Name]; !ok {
			m[t.Name] = i
		}
	}
	return nameIndex{m: m, len: len(types), ptr: sliceDataPtr(types)}
}

// lookupFuncLinear is the historical scan (nil elements panic on .Name).
func lookupFuncLinear(funcs []*Func, name string) *Func {
	for _, f := range funcs {
		if f.Name == name {
			return f
		}
	}
	return nil
}

// lookupTypeLinear is the historical scan (nil elements panic on .Name).
func lookupTypeLinear(types []*TypeDef, name string) *TypeDef {
	for _, t := range types {
		if t.Name == name {
			return t
		}
	}
	return nil
}

func (m *Module) lookupFuncIndexed(name string) *Func {
	s := m.Funcs
	rebuilt := m.funcIndex.syncFuncs(s)
	if i, ok := m.funcIndex.m[name]; ok {
		if i < len(s) && s[i] != nil && s[i].Name == name {
			noteLookup(!rebuilt, rebuilt, false, false)
			return s[i]
		}
		// Hit failed verification (in-place rename/clobber): linear is truth.
		// Always rebuild — the index entry is known wrong.
		got := lookupFuncLinear(s, name)
		m.funcIndex = rebuildFuncIndex(s)
		if got != nil {
			noteLookup(false, false, true, false)
			return got
		}
		noteLookup(false, false, false, true)
		return nil
	}
	// Map miss on a synced index: name is absent. In-place renames that
	// introduce a new name are repaired when the old name is looked up
	// (verify fail → rebuild).
	noteLookup(false, false, false, true)
	return nil
}

func (m *Module) lookupTypeIndexed(name string) *TypeDef {
	s := m.Types
	rebuilt := m.typeIndex.syncTypes(s)
	if i, ok := m.typeIndex.m[name]; ok {
		if i < len(s) && s[i] != nil && s[i].Name == name {
			noteLookup(!rebuilt, rebuilt, false, false)
			return s[i]
		}
		got := lookupTypeLinear(s, name)
		m.typeIndex = rebuildTypeIndex(s)
		if got != nil {
			noteLookup(false, false, true, false)
			return got
		}
		noteLookup(false, false, false, true)
		return nil
	}
	noteLookup(false, false, false, true)
	return nil
}
