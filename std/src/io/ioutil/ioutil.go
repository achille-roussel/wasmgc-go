// Package ioutil is a wasmgc rewrite wrapping io/os helpers.
// Upstream tempfile pulls os.CreateTemp/MkdirTemp which the thin os rewrite
// lacks; language-suite imports still need ReadAll/NopCloser/Discard/ReadFile.
package ioutil

import (
	"io"
	"io/fs"
	"os"
)

// ReadAll reads from r until error or EOF.
func ReadAll(r io.Reader) ([]byte, error) {
	return io.ReadAll(r)
}

// ReadFile reads the named file via os.Open (host FS may return PathError).
func ReadFile(filename string) ([]byte, error) {
	f, err := os.Open(filename)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return io.ReadAll(f)
}

// WriteFile writes data to the named file via os.Write.
func WriteFile(filename string, data []byte, perm fs.FileMode) error {
	return os.Write(filename, data, os.FileMode(perm))
}

// ReadDir reads the directory named by dirname and returns FileInfo values.
func ReadDir(dirname string) ([]fs.FileInfo, error) {
	ents, err := os.ReadDir(dirname)
	if err != nil {
		return nil, err
	}
	out := make([]fs.FileInfo, 0, len(ents))
	for i := 0; i < len(ents); i++ {
		info, ierr := ents[i].Info()
		if ierr != nil {
			return out, ierr
		}
		out = append(out, info)
	}
	return out, nil
}

// NopCloser returns a ReadCloser with a no-op Close wrapping r.
func NopCloser(r io.Reader) io.ReadCloser {
	return io.NopCloser(r)
}

// Discard is an io.Writer on which all Write calls succeed without doing anything.
var Discard io.Writer = io.Discard

// TempFile creates a temporary file via os.CreateTemp.
func TempFile(dir, pattern string) (*os.File, error) {
	return os.CreateTemp(dir, pattern)
}

// TempDir creates a temporary directory via os.MkdirTemp.
func TempDir(dir, pattern string) (string, error) {
	return os.MkdirTemp(dir, pattern)
}
