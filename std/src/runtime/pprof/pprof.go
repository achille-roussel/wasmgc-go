// Package pprof is a wasmgc rewrite stub. Enough for GOROOT tests that only
// Lookup a named profile and WriteTo a buffer (issue9321).
package pprof

import "io"

// Profile is a named collection of stack traces.
type Profile struct {
	name string
}

// Lookup returns the profile with the given name, or a empty stub profile.
func Lookup(name string) *Profile {
	return &Profile{name: name}
}

// WriteTo writes a stub profile header to w. Real samples are not collected.
func (p *Profile) WriteTo(w io.Writer, debug int) error {
	_ = debug
	if p == nil {
		return nil
	}
	_, err := io.WriteString(w, "# wasmgc pprof stub: "+p.name+"\n")
	return err
}

// StartCPUProfile is a no-op stub.
func StartCPUProfile(w io.Writer) error {
	_ = w
	return nil
}

// StopCPUProfile is a no-op stub.
func StopCPUProfile() {}
