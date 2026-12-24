package wasm

import (
	"bytes"
	"testing"
)

func TestLocalSetGetFusesToTee(t *testing.T) {
	e := NewEncoder()
	e.SetTeeFuseOK([]bool{true, true, true, true}) // numeric locals
	e.I32Const(42)
	e.LocalSet(3)
	e.LocalGet(3) // should become tee
	e.Drop()
	got := e.Bytes()
	want := NewEncoder()
	want.I32Const(42)
	want.LocalTee(3)
	want.Drop()
	if !bytes.Equal(got, want.Bytes()) {
		t.Fatalf("set+get→tee\ngot  %x\nwant %x", got, want.Bytes())
	}
}

func TestLocalSetGetDifferentNoFuse(t *testing.T) {
	e := NewEncoder()
	e.SetTeeFuseOK([]bool{true, true, true, true, true})
	e.I32Const(1)
	e.LocalSet(3)
	e.LocalGet(4)
	got := e.Bytes()
	if bytes.Contains(got, []byte{OpLocalTee}) {
		t.Fatalf("different indices must not fuse: %x", got)
	}
}

func TestLocalSetGetRefNoFuse(t *testing.T) {
	// Ref locals must not fuse: set+get retypes via the local's declared type.
	e := NewEncoder()
	ok := make([]bool, 4)
	ok[3] = false // ref local
	e.SetTeeFuseOK(ok)
	e.LocalGet(0)
	e.LocalSet(3)
	e.LocalGet(3)
	got := e.Bytes()
	if bytes.Contains(got, []byte{OpLocalTee}) {
		t.Fatalf("ref local must not fuse set+get→tee: %x", got)
	}
}

func TestI32Const0EqFusesToEqz(t *testing.T) {
	e := NewEncoder()
	e.LocalGet(0)
	e.I32Const(0)
	e.I32Eq()
	got := e.Bytes()
	want := NewEncoder()
	want.LocalGet(0)
	want.I32Eqz()
	if !bytes.Equal(got, want.Bytes()) {
		t.Fatalf("const0+eq→eqz\ngot  %x\nwant %x", got, want.Bytes())
	}
}

func TestI64Const0EqFusesToEqz(t *testing.T) {
	e := NewEncoder()
	e.LocalGet(0)
	e.I64Const(0)
	e.I64Eq()
	got := e.Bytes()
	want := NewEncoder()
	want.LocalGet(0)
	want.I64Eqz()
	if !bytes.Equal(got, want.Bytes()) {
		t.Fatalf("i64 const0+eq→eqz\ngot  %x\nwant %x", got, want.Bytes())
	}
}

func TestElideI32Const0NeBeforeIf(t *testing.T) {
	e := NewEncoder()
	e.LocalGet(0)
	e.I32Const(0)
	e.I32Ne()
	e.If(BlockEmpty())
	e.End()
	got := e.Bytes()
	want := NewEncoder()
	want.LocalGet(0)
	want.If(BlockEmpty())
	want.End()
	if !bytes.Equal(got, want.Bytes()) {
		t.Fatalf("elide i32 const0+ne before if\ngot  %x\nwant %x", got, want.Bytes())
	}
}

func TestKeepI64Const0NeBeforeIf(t *testing.T) {
	// i64 condition must stay as i64.ne→i32; stripping would leave i64 for if.
	e := NewEncoder()
	e.LocalGet(0)
	e.I64Const(0)
	e.I64Ne()
	e.If(BlockEmpty())
	e.End()
	got := e.Bytes()
	if !bytes.Contains(got, []byte{OpI64Ne}) {
		t.Fatalf("i64.const0+ne must not be elided: %x", got)
	}
}

func TestI32Const0EqAcrossArrayGetNoFuse(t *testing.T) {
	// Regression: i32.const 0 (array index) then array.get then i32.eq must
	// NOT fuse to i32.eqz — that truncated array.get and left a ref for eqz.
	e := NewEncoder()
	e.I32Const(0)       // left of ==
	e.LocalGet(0)       // array ref
	e.I32Const(0)       // index — would previously stay pending across GC
	e.ArrayGet(8)       // must clear / invalidate fuse
	e.I32Eq()
	got := e.Bytes()
	if bytes.Contains(got, []byte{OpI32Eqz}) {
		t.Fatalf("const0+eq must not fuse across array.get: %x", got)
	}
	if !bytes.Contains(got, []byte{OpI32Eq}) {
		t.Fatalf("expected plain i32.eq, got %x", got)
	}
}

func TestI32Const0EqAcrossStructGetNoFuse(t *testing.T) {
	e := NewEncoder()
	e.I32Const(0)
	e.LocalGet(0)
	e.StructGet(3, 0)
	e.I32Eq()
	got := e.Bytes()
	if bytes.Contains(got, []byte{OpI32Eqz}) {
		t.Fatalf("const0+eq must not fuse across struct.get: %x", got)
	}
}

func TestLocalSetGetAcrossArrayGetNoTee(t *testing.T) {
	e := NewEncoder()
	e.SetTeeFuseOK([]bool{true, true, true, true})
	e.I32Const(1)
	e.LocalSet(3)
	e.ArrayGet(8) // intervening GC op
	e.LocalGet(3)
	got := e.Bytes()
	if bytes.Contains(got, []byte{OpLocalTee}) {
		t.Fatalf("set+get must not fuse to tee across array.get: %x", got)
	}
}

func TestLocalSetGetAcrossStructGetNoTee(t *testing.T) {
	e := NewEncoder()
	e.SetTeeFuseOK([]bool{true, true, true, true})
	e.I32Const(1)
	e.LocalSet(3)
	e.StructGet(3, 0)
	e.LocalGet(3)
	got := e.Bytes()
	if bytes.Contains(got, []byte{OpLocalTee}) {
		t.Fatalf("set+get must not fuse to tee across struct.get: %x", got)
	}
}
