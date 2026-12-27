// overlay of go1.27.4 crypto/internal/fips140/indicator.go
// wasmgc: package-level FIPS service indicator. Upstream wires getIndicator/
// setIndicator via go:linkname into runtime.getg().fipsIndicator; wasmgc does
// not parse go:linkname, so bodyless getIndicator would trap (unreachable)
// on the first crypto/sha256.Sum → RecordApproved call.

package fips140

// Package-level indicator is enough for wasmgc: SHA-256 and other approved
// services only need RecordApproved to not trap. Per-goroutine state is not
// required for self-host correctness.
var indicator uint8

const (
	indicatorUnset uint8 = iota
	indicatorFalse
	indicatorTrue
)

func getIndicator() uint8 {
	return indicator
}

func setIndicator(v uint8) {
	indicator = v
}

// ResetServiceIndicator clears the service indicator for the running goroutine.
func ResetServiceIndicator() {
	setIndicator(indicatorUnset)
}

// ServiceIndicator returns true if and only if all services invoked by this
// goroutine since the last ResetServiceIndicator call are approved.
//
// If ResetServiceIndicator was not called before by this goroutine, its return
// value is undefined.
func ServiceIndicator() bool {
	return getIndicator() == indicatorTrue
}

// RecordApproved is an internal function that records the use of an approved
// service. It does not override RecordNonApproved calls in the same span.
//
// It should be called by exposed functions that perform a whole cryptographic
// alrgorithm (e.g. by Sum, not by New, unless a cryptographic Instantiate
// algorithm is performed) and should be called after any checks that may cause
// the function to error out or panic.
func RecordApproved() {
	if getIndicator() == indicatorUnset {
		setIndicator(indicatorTrue)
	}
}

// RecordNonApproved is an internal function that records the use of a
// non-approved service. It overrides any RecordApproved calls in the same span.
func RecordNonApproved() {
	setIndicator(indicatorFalse)
}
