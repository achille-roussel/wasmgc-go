package main

import (
	"crypto/sha256"
	"encoding/hex"
)

// Exercises crypto/sha256.Sum → fips140.RecordApproved → getIndicator.
// Without the wasmgc indicator overlay, getIndicator is a bodyless linkname
// stub that traps with unreachable.
func main() {
	sum := sha256.Sum256([]byte("hello"))
	got := hex.EncodeToString(sum[:])
	want := "2cf24dba5fb0a30e26e83b2ac5b9e29e1b161e5c1fa7425e73043362938b9824"
	if got != want {
		panic(got)
	}
	println("ok")
}
