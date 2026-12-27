package ir

import (
	"encoding/binary"
	"strings"
)

const (
	fieldTypeAtFn  = "$go.fieldType.at"
	fieldTypeTab   = "$go.fieldType.tab"
	reflectFieldTy = "runtime.ReflectStructFieldType"
)

func fieldInspectHelperLive(m *Module, liveFn map[string]bool) bool {
	if liveFn != nil {
		return liveFn[fieldTypeAtFn] || liveFn[reflectFieldTy]
	}
	if m == nil {
		return false
	}
	return m.LookupFunc(fieldTypeAtFn) != nil || m.LookupFunc(reflectFieldTy) != nil
}

// typeGlobalNumericID reads the i32 type id stored as the first field of a
// $go.type.* struct.new initializer.
func typeGlobalNumericID(g *Global) (int32, bool) {
	if g == nil {
		return 0, false
	}
	in, ok := g.Init.(*Instr)
	if !ok || in.Op != OpStructNew || len(in.Args) < 1 {
		return 0, false
	}
	c, ok := in.Args[0].(*Const)
	if !ok || c.Op != OpI32Const {
		return 0, false
	}
	return int32(c.I64), true
}

func unpackFieldTypeTabIDs(b []byte) map[int32][]int32 {
	if len(b) < 4 {
		return nil
	}
	n := int(binary.LittleEndian.Uint32(b[:4]))
	off := 4
	out := make(map[int32][]int32, n)
	for i := 0; i < n; i++ {
		if off+8 > len(b) {
			return nil
		}
		id := int32(binary.LittleEndian.Uint32(b[off : off+4]))
		nf := int(binary.LittleEndian.Uint32(b[off+4 : off+8]))
		off += 8
		if nf < 0 || off+4*nf > len(b) {
			return nil
		}
		ids := make([]int32, nf)
		for j := 0; j < nf; j++ {
			ids[j] = int32(binary.LittleEndian.Uint32(b[off : off+4]))
			off += 4
		}
		out[id] = ids
	}
	return out
}

func typeIDToGlobalName(m *Module) map[int32]string {
	if m == nil {
		return nil
	}
	out := map[int32]string{}
	for _, g := range m.Globals {
		if g == nil || !strings.HasPrefix(g.Name, "$go.type.") {
			continue
		}
		if id, ok := typeGlobalNumericID(g); ok {
			out[id] = g.Name
		}
	}
	return out
}

// structFieldTypeGlobals returns $go.type.* names of fields of the struct
// whose descriptor is g. Prefers $go.fieldType.tab (type-id rows); falls
// back to StructFieldGoKeys.
func structFieldTypeGlobals(m *Module, g *Global) []string {
	if m == nil || g == nil || !strings.HasPrefix(g.Name, "$go.type.") {
		return nil
	}
	if d := m.LookupData(fieldTypeTab); d != nil {
		if tab := unpackFieldTypeTabIDs(d.Bytes); tab != nil {
			if sid, ok := typeGlobalNumericID(g); ok {
				fids, hit := tab[sid]
				if hit {
					idName := typeIDToGlobalName(m)
					out := make([]string, 0, len(fids))
					for _, fid := range fids {
						if name := idName[fid]; name != "" {
							out = append(out, name)
						}
					}
					return out
				}
			}
		}
	}
	key := strings.TrimPrefix(g.Name, "$go.type.")
	keys := fieldTypeGoKeys(m, key)
	if len(keys) == 0 {
		return nil
	}
	out := make([]string, 0, len(keys))
	for _, fk := range keys {
		out = append(out, "$go.type."+fk)
	}
	return out
}

func markStructFieldTypeGlobals(m *Module, g *Global, markGl func(string)) {
	for _, name := range structFieldTypeGlobals(m, g) {
		markGl(name)
	}
}

func markLiveStructFieldTypes(m *Module, liveGl map[string]bool, byGlobal map[string]*Global, markGl func(string)) {
	if m == nil || len(liveGl) == 0 {
		return
	}
	names := make([]string, 0, len(liveGl))
	for n := range liveGl {
		names = append(names, n)
	}
	for _, n := range names {
		if !strings.HasPrefix(n, "$go.type.") {
			continue
		}
		markStructFieldTypeGlobals(m, byGlobal[n], markGl)
	}
}

// addFieldTypeGlobalRefs keeps field-type descriptors of referenced structs
// when field inspection is still in the module. dropUnreferencedTypeGlobals
// only sees global.get edges; field types otherwise live only in the table.
func addFieldTypeGlobalRefs(m *Module, refs map[string]bool) {
	if m == nil || refs == nil || !fieldInspectHelperLive(m, nil) {
		return
	}
	byName := make(map[string]*Global, len(m.Globals))
	for _, g := range m.Globals {
		if g != nil {
			byName[g.Name] = g
		}
	}
	for round := 0; round < 8; round++ {
		added := false
		names := make([]string, 0, len(refs))
		for n := range refs {
			names = append(names, n)
		}
		for _, n := range names {
			g := byName[n]
			if g == nil || !strings.HasPrefix(n, "$go.type.") {
				continue
			}
			for _, ft := range structFieldTypeGlobals(m, g) {
				if ft != "" && !refs[ft] {
					refs[ft] = true
					added = true
				}
			}
		}
		if !added {
			return
		}
	}
}
