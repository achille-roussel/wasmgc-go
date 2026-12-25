package lower_test

import (
	"strings"
	"testing"

	"github.com/achille-roussel/wasmgc-go/internal/ir"
	"github.com/achille-roussel/wasmgc-go/internal/lower"
)

// Round 10: slice subslices call outlined $go.slice2.* helpers.
func TestRound10OutlinedSlice2(t *testing.T) {
	m := mustCompile(t, `package main
func main() {
	s := []int{1, 2, 3, 4}
	t := s[1:3]
	println(t[0])
}
`)
	if err := lower.RuntimeOps(m); err != nil {
		t.Fatal(err)
	}
	text := ir.Format(m)
	if !strings.Contains(text, "func $go.slice2.") {
		t.Fatalf("expected $go.slice2.* helper:\n%s", text)
	}
	if !strings.Contains(text, "call $go.slice2.") {
		t.Fatalf("expected call $go.slice2.*:\n%s", text)
	}
}

// Round 10: three-index slice uses $go.slice3.*.
func TestRound10OutlinedSlice3(t *testing.T) {
	m := mustCompile(t, `package main
func main() {
	s := []byte{1, 2, 3, 4, 5}
	t := s[1:3:4]
	println(len(t), cap(t))
}
`)
	if err := lower.RuntimeOps(m); err != nil {
		t.Fatal(err)
	}
	text := ir.Format(m)
	if !strings.Contains(text, "func $go.slice3.") {
		t.Fatalf("expected $go.slice3.* helper:\n%s", text)
	}
	if !strings.Contains(text, "call $go.slice3.") {
		t.Fatalf("expected call $go.slice3.*:\n%s", text)
	}
}

// Round 10: string subslices call $go.sliceStr.
func TestRound10OutlinedSliceStr(t *testing.T) {
	m := mustCompile(t, `package main
func main() {
	s := "hello"
	println(s[1:4])
}
`)
	if err := lower.RuntimeOps(m); err != nil {
		t.Fatal(err)
	}
	text := ir.Format(m)
	if !strings.Contains(text, "func $go.sliceStr") {
		t.Fatalf("expected $go.sliceStr helper:\n%s", text)
	}
	if !strings.Contains(text, "call $go.sliceStr") {
		t.Fatalf("expected call $go.sliceStr:\n%s", text)
	}
}
