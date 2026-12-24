package ir

import (
	"strings"
	"testing"
)

func TestInternDuplicateData_mergesIdenticalPayloads(t *testing.T) {
	src := `low
type $go.bytes array mut i8

func export "run" main.run() {
  var a refnull $go.bytes
  var b refnull $go.bytes
  a = array.new_data $go.bytes $lit0
  b = array.new_data $go.bytes $lit1
  return
}

data $lit0 "hello"
data $lit1 "hello"
data $lit2 "other"
`
	m, err := Parse("test.ir", src)
	if err != nil {
		t.Fatal(err)
	}
	InternDuplicateData(m)
	if len(m.Data) != 2 {
		t.Fatalf("want 2 data segments after intern, got %d:\n%s", len(m.Data), Format(m))
	}
	text := Format(m)
	if strings.Contains(text, "$lit1") {
		t.Fatalf("duplicate $lit1 should be rewritten away:\n%s", text)
	}
	if strings.Count(text, "array.new_data $go.bytes $lit0") != 2 {
		t.Fatalf("both loads should reference $lit0:\n%s", text)
	}
	if !strings.Contains(text, `data $lit2 "other"`) {
		t.Fatalf("distinct payload should remain:\n%s", text)
	}
}
