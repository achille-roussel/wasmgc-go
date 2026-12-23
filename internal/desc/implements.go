package desc

import (
	"encoding/binary"

	"github.com/achille-roussel/wasmgc-go/internal/ir"
)

const implementsTable = "$descimpl.tab"

type implPair struct {
	tid, uid int32
}

func packImplementsTable(empty []int32, pairs []implPair) []byte {
	n := 8 + 4*len(empty) + 8*len(pairs)
	buf := make([]byte, 0, n)
	var hdr [4]byte
	binary.LittleEndian.PutUint32(hdr[:], uint32(len(pairs)))
	buf = append(buf, hdr[:]...)
	binary.LittleEndian.PutUint32(hdr[:], uint32(len(empty)))
	buf = append(buf, hdr[:]...)
	for _, uid := range empty {
		binary.LittleEndian.PutUint32(hdr[:], uint32(uid))
		buf = append(buf, hdr[:]...)
	}
	for _, p := range pairs {
		binary.LittleEndian.PutUint32(hdr[:], uint32(p.tid))
		buf = append(buf, hdr[:]...)
		binary.LittleEndian.PutUint32(hdr[:], uint32(p.uid))
		buf = append(buf, hdr[:]...)
	}
	return buf
}

func unpackImplementsTable(b []byte) (empty []int32, pairs []implPair, ok bool) {
	if len(b) < 8 {
		return nil, nil, len(b) == 0
	}
	nPairs := int(binary.LittleEndian.Uint32(b[:4]))
	nEmpty := int(binary.LittleEndian.Uint32(b[4:8]))
	off := 8
	if nEmpty < 0 || nPairs < 0 || off+4*nEmpty+8*nPairs > len(b) {
		return nil, nil, false
	}
	empty = make([]int32, nEmpty)
	for i := 0; i < nEmpty; i++ {
		empty[i] = int32(binary.LittleEndian.Uint32(b[off : off+4]))
		off += 4
	}
	pairs = make([]implPair, nPairs)
	for i := 0; i < nPairs; i++ {
		pairs[i] = implPair{
			tid: int32(binary.LittleEndian.Uint32(b[off : off+4])),
			uid: int32(binary.LittleEndian.Uint32(b[off+4 : off+8])),
		}
		off += 8
	}
	return empty, pairs, true
}

func (g *gen) installImplementsTable(empty []int32, pairs []implPair) {
	blob := packImplementsTable(empty, pairs)
	if d := g.mod.LookupData(implementsTable); d != nil {
		d.Bytes = blob
		return
	}
	g.mod.Data = append(g.mod.Data, &ir.Data{Name: implementsTable, Bytes: blob})
}

// PruneDeadImplementsTable drops Implements pairs whose concrete or
// interface descriptor was removed by DCE.
func PruneDeadImplementsTable(m *ir.Module) {
	if m == nil {
		return
	}
	d := m.LookupData(implementsTable)
	if d == nil {
		return
	}
	empty, pairs, ok := unpackImplementsTable(d.Bytes)
	if !ok {
		return
	}
	live := map[int32]bool{}
	for _, g := range m.Globals {
		if g == nil || len(g.Name) < 9 || g.Name[:9] != "$go.type." {
			continue
		}
		if id, ok := typeGlobalID(g); ok {
			live[id] = true
		}
	}
	keptEmpty := empty[:0]
	for _, uid := range empty {
		if live[uid] {
			keptEmpty = append(keptEmpty, uid)
		}
	}
	keptPairs := pairs[:0]
	for _, p := range pairs {
		if live[p.tid] && live[p.uid] {
			keptPairs = append(keptPairs, p)
		}
	}
	d.Bytes = packImplementsTable(keptEmpty, keptPairs)
}
