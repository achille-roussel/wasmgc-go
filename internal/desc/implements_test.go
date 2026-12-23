package desc

import "testing"

func TestPackUnpackImplementsTable(t *testing.T) {
	empty := []int32{7, 9}
	pairs := []implPair{{tid: 1, uid: 4}, {tid: 2, uid: 4}}
	blob := packImplementsTable(empty, pairs)
	gotEmpty, gotPairs, ok := unpackImplementsTable(blob)
	if !ok {
		t.Fatal("unpack failed")
	}
	if len(gotEmpty) != 2 || gotEmpty[0] != 7 || gotEmpty[1] != 9 {
		t.Fatalf("empty=%v", gotEmpty)
	}
	if len(gotPairs) != 2 || gotPairs[0] != pairs[0] || gotPairs[1] != pairs[1] {
		t.Fatalf("pairs=%v", gotPairs)
	}
}
