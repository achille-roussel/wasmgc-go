// Package exec is a wasmgc rewrite stub.
// Enough surface for packages/tests that import os/exec to typecheck;
// real process spawning is unsupported (GOOS=js language tests early-out).
package exec

import (
	"errors"
	"os"
)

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

// ExitError reports an unsuccessful exit by a command.
type ExitError struct {
	ProcessState *os.ProcessState
	Stderr       []byte
}

func (e *ExitError) Error() string {
	if e == nil || e.ProcessState == nil {
		return "exit status unknown"
	}
	return e.ProcessState.String()
}

// ExitCode returns the exit code of the exited process, or -1 if unknown.
func (e *ExitError) ExitCode() int {
	if e == nil || e.ProcessState == nil {
		return -1
	}
	return e.ProcessState.ExitCode()
}

// Cmd represents an external command being prepared or run.
type Cmd struct {
	Path    string
	Args    []string
	Env     []string
	Dir     string
	Stdin   any
	Stdout  any
	Stderr  any
	Process *os.Process
}

// Command returns the Cmd struct to execute the named program with args.
func Command(name string, arg ...string) *Cmd {
	return &Cmd{Path: name, Args: append([]string{name}, arg...)}
}

// Environ returns a copy of the environment in which the command would be run.
// When Env is nil, this is os.Environ(); otherwise Env is returned as-is.
func (c *Cmd) Environ() []string {
	if c != nil && c.Env != nil {
		out := make([]string, len(c.Env))
		copy(out, c.Env)
		return out
	}
	return os.Environ()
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
