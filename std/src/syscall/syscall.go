// Package syscall is a wasmgc rewrite: JS-shaped, ENOSYS for filesystem,
// Write on fd 1 and 2 via runtime.write (placeholder for std check).
package syscall

import (
	"errors"
	"internal/oserror"
	"runtime"
	"unsafe"
)

const (
	AF_INET     = 2
	SOCK_STREAM = 1
)

type Errno uintptr

func (e Errno) Error() string {
	if e == 0 {
		return "errno 0"
	}
	return "errno " + itoa(int(e))
}

func (e Errno) Is(target error) bool {
	switch target {
	case oserror.ErrPermission:
		return e == EACCES || e == EPERM
	case oserror.ErrExist:
		return e == EEXIST || e == ENOTEMPTY
	case oserror.ErrNotExist:
		return e == ENOENT
	case errors.ErrUnsupported:
		return e == ENOSYS || e == ENOTSUP || e == EOPNOTSUPP
	}
	return false
}

func itoa(i int) string {
	if i == 0 {
		return "0"
	}
	var b [20]byte
	n := len(b)
	neg := i < 0
	if neg {
		i = -i
	}
	for i > 0 {
		n--
		b[n] = byte('0' + i%10)
		i /= 10
	}
	if neg {
		n--
		b[n] = '-'
	}
	return string(b[n:])
}

var (
	EINVAL     = Errno(0x16)
	ENOSYS     = Errno(0x26)
	EAGAIN     = Errno(0xb)
	EACCES     = Errno(0xd)
	EEXIST     = Errno(0x11)
	ENOENT     = Errno(0x2)
	EPERM      = Errno(0x1)
	EPIPE      = Errno(0x20)
	EINTR      = Errno(0x4)
	EISDIR     = Errno(0x15)
	ENOTDIR    = Errno(0x14)
	EBADF      = Errno(0x9)
	ESPIPE     = Errno(0x1d)
	ENOTEMPTY  = Errno(0x27)
	ENOTSUP    = Errno(0x5f)
	EOPNOTSUPP = Errno(0x5f)
)

// writeHost copies p through the linear bridge and calls go.runtime.write.
// Body-less: filled by codegen (same pattern as runtime.printstring).
func writeHost(fd int32, p []byte) int32

func Write(fd int, p []byte) (n int, err error) {
	if fd != 1 && fd != 2 {
		return 0, ENOSYS
	}
	return int(writeHost(int32(fd), p)), nil
}

func Read(fd int, p []byte) (n int, err error) {
	return 0, ENOSYS
}

func Open(path string, mode int, perm uint32) (fd int, err error) {
	return -1, ENOSYS
}

func Close(fd int) error { return ENOSYS }

func Getenv(key string) (value string, found bool) {
	return runtime.Getenv(key)
}

func Setenv(key, value string) error {
	runtime.Setenv(key, value)
	return nil
}

func Unsetenv(key string) error {
	runtime.Unsetenv(key)
	return nil
}

func Clearenv() { runtime.Clearenv() }

func Environ() []string {
	var raw []string
	list, errno := runtime.HostEnvList()
	if errno == 0 && list != "" {
		start := 0
		for i := 0; i <= len(list); i++ {
			if i < len(list) && list[i] != '\n' {
				continue
			}
			if i > start {
				raw = append(raw, list[start:i])
			}
			start = i + 1
		}
	}
	cleared := runtime.EnvCleared()
	var out []string
	if !cleared {
		for i := 0; i < len(raw); i++ {
			e := raw[i]
			key := envKey(e)
			if overlayHides(key) {
				continue
			}
			if v, ok := overlayValue(key); ok {
				out = append(out, key+"="+v)
				continue
			}
			out = append(out, e)
		}
	}
	n := runtime.EnvOverlayLen()
	for i := 0; i < n; i++ {
		key, val, set := runtime.EnvOverlay(i)
		if !set {
			continue
		}
		if envHas(out, key) {
			continue
		}
		out = append(out, key+"="+val)
	}
	sortStrings(out)
	return out
}

func envKey(e string) string {
	for i := 0; i < len(e); i++ {
		if e[i] == '=' {
			return e[:i]
		}
	}
	return e
}

func overlayHides(key string) bool {
	n := runtime.EnvOverlayLen()
	for i := 0; i < n; i++ {
		k, _, set := runtime.EnvOverlay(i)
		if k == key && !set {
			return true
		}
	}
	return false
}

func overlayValue(key string) (string, bool) {
	n := runtime.EnvOverlayLen()
	for i := 0; i < n; i++ {
		k, v, set := runtime.EnvOverlay(i)
		if k == key {
			return v, set
		}
	}
	return "", false
}

func envHas(env []string, key string) bool {
	for i := 0; i < len(env); i++ {
		if envKey(env[i]) == key {
			return true
		}
	}
	return false
}

func sortStrings(a []string) {
	for i := 1; i < len(a); i++ {
		j := i
		for j > 0 && a[j] < a[j-1] {
			a[j], a[j-1] = a[j-1], a[j]
			j--
		}
	}
}

func Getwd() (string, error) {
	dir, errno := runtime.HostGetwd()
	if errno != 0 {
		return "", Errno(errno)
	}
	return dir, nil
}

// Exit terminates the process. v1 panics with a marker the host may map to
// process.exit; prefer returning from main when possible.
func Exit(code int) {
	// Prefer the host exit import (lib/wasmgc.js go.runtime.exit) so os.Exit(0)
	// terminates cleanly. The old panic stub failed every //run test that
	// calls os.Exit on success (switch.go, string_lit.go, …).
	runtimeExit(int32(code))
}

//go:wasmimport go runtime.exit
func runtimeExit(code int32)

func Getpid() int  { return 1 }
func Getppid() int { return 0 }
func Getuid() int  { return 0 }
func Getgid() int  { return 0 }
func Geteuid() int { return 0 }
func Getegid() int { return 0 }

// Signal is a placeholder for unix signals (js has no real signals).
type Signal int

func (s Signal) String() string { return "signal" }
func (s Signal) Signal()        {}

// SIGCHLD is enough for GOROOT sigchld.go (Kill is a no-op on wasmgc).
const SIGCHLD Signal = 17

// Kill is a no-op stub: wasmgc has no process signals.
func Kill(pid int, sig Signal) error {
	_, _ = pid, sig
	return nil
}

func BytePtrFromString(s string) (*byte, error) {
	a := make([]byte, len(s)+1)
	copy(a, s)
	return &a[0], nil
}

func ByteSliceFromString(s string) ([]byte, error) {
	a := make([]byte, len(s)+1)
	copy(a, s)
	return a[0 : len(s)+1 : len(s)+1], nil
}

func StringByteSlice(s string) []byte {
	a, _ := ByteSliceFromString(s)
	return a
}

func SlicePtrFromStrings(ss []string) ([]*byte, error) {
	return nil, nil
}

type Stat_t struct {
	Dev  uint64
	Ino  uint64
	Mode uint32
	Size int64
}

func Stat(path string, st *Stat_t) error  { return ENOSYS }
func Lstat(path string, st *Stat_t) error { return ENOSYS }
func Fstat(fd int, st *Stat_t) error      { return ENOSYS }

func Fcntl(fd, cmd int, arg int) (int, error) { return 0, ENOSYS }

func Syscall(trap, a1, a2, a3 uintptr) (r1, r2 uintptr, err Errno) {
	return 0, 0, ENOSYS
}

func Syscall6(trap, a1, a2, a3, a4, a5, a6 uintptr) (r1, r2 uintptr, err Errno) {
	return 0, 0, ENOSYS
}

func RawSyscall(trap, a1, a2, a3 uintptr) (r1, r2 uintptr, err Errno) {
	return 0, 0, ENOSYS
}

func Pointer(p unsafe.Pointer) uintptr { return 0 }
