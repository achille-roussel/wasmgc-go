// Package exec is a wasmgc rewrite stub.
// Enough surface for packages/tests that import os/exec to typecheck;
// real process spawning is unsupported (GOOS=js language tests early-out).
package exec

import "errors"

// ErrNotFound is the error resulting if a path search failed to find an
// executable file.
var ErrNotFound = errors.New("executable file not found in $PATH")

// Error records failed attempts to look up or start a process.
type Error struct {
	Name string
	Err  error
}

func (e *Error) Error() string {
	return "exec: " + e.Name + ": " + e.Err.Error()
}

func (e *Error) Unwrap() error { return e.Err }

// Cmd represents an external command being prepared or run.
type Cmd struct {
	Path   string
	Args   []string
	Env    []string
	Dir    string
	Stdin  any
	Stdout any
	Stderr any
}

// Command returns the Cmd struct to execute the named program with args.
func Command(name string, arg ...string) *Cmd {
	return &Cmd{Path: name, Args: append([]string{name}, arg...)}
}

// CombinedOutput runs stub and returns an unsupported error.
func (c *Cmd) CombinedOutput() ([]byte, error) {
	return nil, &Error{Name: c.Path, Err: errors.New("os/exec not supported on wasmgc")}
}

// Output runs stub and returns an unsupported error.
func (c *Cmd) Output() ([]byte, error) {
	return nil, &Error{Name: c.Path, Err: errors.New("os/exec not supported on wasmgc")}
}

// Run starts stub and returns an unsupported error.
func (c *Cmd) Run() error {
	return &Error{Name: c.Path, Err: errors.New("os/exec not supported on wasmgc")}
}

// Start starts stub and returns an unsupported error.
func (c *Cmd) Start() error {
	return &Error{Name: c.Path, Err: errors.New("os/exec not supported on wasmgc")}
}

// Wait waits stub and returns an unsupported error.
func (c *Cmd) Wait() error {
	return &Error{Name: c.Path, Err: errors.New("os/exec not supported on wasmgc")}
}

// LookPath searches for an executable; always fails on wasmgc.
func LookPath(file string) (string, error) {
	return "", &Error{Name: file, Err: ErrNotFound}
}
