// overlay of go1.27.4 math/big/arith_decl.go
// WasmGC has no assembly arith_$GOARCH.s; use the pure-Go _g implementations
// (same as math_big_pure_go / arith_decl_pure.go). Unlocks time.TestTruncateRound.

package big

import _ "unsafe" // for go:linkname

func addVV(z, x, y []Word) (c Word) {
	return addVV_g(z, x, y)
}

func subVV(z, x, y []Word) (c Word) {
	return subVV_g(z, x, y)
}

// shlVU should be an internal detail (and a stale one at that),
// but widely used packages access it using linkname.
//
//go:linkname shlVU
func shlVU(z, x []Word, s uint) (c Word) {
	if s == 0 {
		copy(z, x)
		return 0
	}
	return lshVU(z, x, s)
}

func lshVU(z, x []Word, s uint) (c Word) {
	return lshVU_g(z, x, s)
}

func rshVU(z, x []Word, s uint) (c Word) {
	return rshVU_g(z, x, s)
}

func mulAddVWW(z, x []Word, y, r Word) (c Word) {
	return mulAddVWW_g(z, x, y, r)
}

// addMulVVW should be an internal detail (and a stale one at that),
// but widely used packages access it using linkname.
//
//go:linkname addMulVVW
func addMulVVW(z, x []Word, y Word) (c Word) {
	return addMulVVWW(z, z, x, y, 0)
}

func addMulVVWW(z, x, y []Word, m, a Word) (c Word) {
	return addMulVVWW_g(z, x, y, m, a)
}
