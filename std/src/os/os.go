// Package os is a wasmgc rewrite. Node uses the host filesystem and
// process environment; browsers get an empty env store and ENOSYS on file I/O.
package os

import (
	"io"
	"io/fs"
	"runtime"
	"syscall"
	"time"
)

// Path separators for GOOS=js / wasmgc (unix-shaped).
const (
	PathSeparator     = '/'
	PathListSeparator = ':'
)

// IsPathSeparator reports whether c is a directory separator character.
func IsPathSeparator(c uint8) bool { return PathSeparator == c }

// FileInfo is the os alias of fs.FileInfo.
type FileInfo = fs.FileInfo

// DirEntry is the os alias of fs.DirEntry.
type DirEntry = fs.DirEntry

// FileMode is the os alias of fs.FileMode.
type FileMode = fs.FileMode

const (
	ModeDir        = fs.ModeDir
	ModeAppend     = fs.ModeAppend
	ModeExclusive  = fs.ModeExclusive
	ModeTemporary  = fs.ModeTemporary
	ModeSymlink    = fs.ModeSymlink
	ModeDevice     = fs.ModeDevice
	ModeNamedPipe  = fs.ModeNamedPipe
	ModeSocket     = fs.ModeSocket
	ModeSetuid     = fs.ModeSetuid
	ModeSetgid     = fs.ModeSetgid
	ModeCharDevice = fs.ModeCharDevice
	ModeSticky     = fs.ModeSticky
	ModeIrregular  = fs.ModeIrregular
	ModeType       = fs.ModeType
	ModePerm       = fs.ModePerm
)

const (
	SEEK_SET = 0
	SEEK_CUR = 1
	SEEK_END = 2
)

var (
	Stdin  = NewFile(0, "/dev/stdin")
	Stdout = NewFile(1, "/dev/stdout")
	Stderr = NewFile(2, "/dev/stderr")
	Args   []string
)

func init() {
	// Build via append: make([]string, n) would array.new_default a
	// non-defaultable (ref $go.string) element type (design 03).
	n := runtime.GetArgc()
	for i := 0; i < n; i++ {
		Args = append(Args, runtime.GetArg(i))
	}
}

const (
	flagAppend  = 1
	flagClosed  = 2
	flagDiscard = 4
	flagDir     = 8
)

// File keeps the stdio shape (fd, name) so fmt programs do not pay for
// offset/flag reflection fields. Opened files record those in fileMeta.
type File struct {
	fd   int
	name string
}

type fileMeta struct {
	file   *File
	offset int64
	flags  int
	// dirPos is the next index for incremental File.ReadDir(n > 0).
	dirPos int
	// dirCache holds the full listing once ReadDir has loaded it.
	dirCache []DirEntry
	dirEOF   bool
}

var fileMetas []*fileMeta

func metaOf(f *File) *fileMeta {
	for i := 0; i < len(fileMetas); i++ {
		if fileMetas[i].file == f {
			return fileMetas[i]
		}
	}
	m := &fileMeta{file: f}
	fileMetas = append(fileMetas, m)
	return m
}

func flagAppendIf(flag int) int {
	if flag&O_APPEND != 0 {
		return flagAppend
	}
	return 0
}

func NewFile(fd uintptr, name string) *File {
	return &File{fd: int(fd), name: name}
}

func (f *File) Name() string {
	if f == nil {
		return ""
	}
	return f.name
}

func (f *File) Fd() uintptr {
	if f == nil {
		return ^uintptr(0)
	}
	return uintptr(f.fd)
}

func (f *File) Read(b []byte) (int, error) {
	if f == nil {
		return 0, ErrInvalid
	}
	if metaOf(f).flags&flagClosed != 0 {
		return 0, ErrClosed
	}
	if len(b) == 0 {
		return 0, nil
	}
	if metaOf(f).flags&flagDiscard != 0 {
		return 0, io.EOF
	}
	if f.fd == 1 || f.fd == 2 {
		return 0, &PathError{Op: "read", Path: f.name, Err: syscall.EBADF}
	}
	if f.fd == 0 {
		return stdinRead(b)
	}
	if metaOf(f).flags&flagDir != 0 {
		return 0, &PathError{Op: "read", Path: f.name, Err: syscall.EISDIR}
	}
	n, err := hostRead(f.fd, b, metaOf(f).offset)
	if n > 0 {
		metaOf(f).offset += int64(n)
	}
	if err != nil {
		return n, &PathError{Op: "read", Path: f.name, Err: err}
	}
	if n == 0 {
		return 0, io.EOF
	}
	return n, nil
}

// fileWrite is set by OpenFile/CreateTemp. Until then Write stays on the
// stdio path so fmt programs do not link HostWrite/HostFstat.
var fileWrite func(*File, []byte) (int, error)

func (f *File) Write(b []byte) (int, error) {
	if fileWrite != nil {
		return fileWrite(f, b)
	}
	if f == nil {
		return 0, ErrInvalid
	}
	return syscall.Write(f.fd, b)
}

func writeDiscard(f *File, b []byte) (int, error) {
	if f == nil {
		return 0, ErrInvalid
	}
	if metaOf(f).flags&flagClosed != 0 {
		return 0, ErrClosed
	}
	if metaOf(f).flags&flagDiscard != 0 {
		return len(b), nil
	}
	return syscall.Write(f.fd, b)
}

func writeOpened(f *File, b []byte) (int, error) {
	if f == nil {
		return 0, ErrInvalid
	}
	if metaOf(f).flags&flagClosed != 0 {
		return 0, ErrClosed
	}
	if (metaOf(f).flags&flagDiscard != 0) || f.fd == 3 && f.name == DevNull {
		return len(b), nil
	}
	if f.fd == 1 || f.fd == 2 {
		n, err := syscall.Write(f.fd, b)
		return n, err
	}
	if f.fd == 0 {
		return 0, &PathError{Op: "write", Path: f.name, Err: syscall.EBADF}
	}
	pos := metaOf(f).offset
	if metaOf(f).flags&flagAppend != 0 {
		pos = -1
	}
	n, err := hostWrite(f.fd, b, pos)
	if n > 0 {
		if metaOf(f).flags&flagAppend != 0 {
			if st, serr := hostFstat(f.fd); serr == nil {
				metaOf(f).offset = st.size
			} else {
				metaOf(f).offset += int64(n)
			}
		} else {
			metaOf(f).offset += int64(n)
		}
	}
	if err != nil {
		return n, &PathError{Op: "write", Path: f.name, Err: err}
	}
	return n, nil
}

func (f *File) Seek(offset int64, whence int) (int64, error) {
	if f == nil {
		return 0, ErrInvalid
	}
	if metaOf(f).flags&flagClosed != 0 {
		return 0, ErrClosed
	}
	if metaOf(f).flags&flagDiscard != 0 {
		return 0, nil
	}
	if f.fd < 3 {
		return 0, &PathError{Op: "seek", Path: f.name, Err: syscall.ESPIPE}
	}
	var base int64
	switch whence {
	case SEEK_SET:
		base = 0
	case SEEK_CUR:
		base = metaOf(f).offset
	case SEEK_END:
		st, err := hostFstat(f.fd)
		if err != nil {
			return 0, &PathError{Op: "seek", Path: f.name, Err: err}
		}
		base = st.size
	default:
		return 0, &PathError{Op: "seek", Path: f.name, Err: syscall.EINVAL}
	}
	next := base + offset
	if next < 0 {
		return 0, &PathError{Op: "seek", Path: f.name, Err: syscall.EINVAL}
	}
	metaOf(f).offset = next
	return next, nil
}

func (f *File) Stat() (FileInfo, error) {
	if f == nil {
		return nil, ErrInvalid
	}
	if metaOf(f).flags&flagClosed != 0 {
		return nil, ErrClosed
	}
	if metaOf(f).flags&flagDiscard != 0 {
		return &fileStat{name: baseName(f.name), mode: 0666}, nil
	}
	if f.fd < 3 {
		return &fileStat{name: baseName(f.name), mode: ModeCharDevice | 0666}, nil
	}
	st, err := hostFstat(f.fd)
	if err != nil {
		return nil, &PathError{Op: "stat", Path: f.name, Err: err}
	}
	st.name = baseName(f.name)
	return st, nil
}

func (f *File) Close() error {
	if f == nil {
		return ErrInvalid
	}
	if metaOf(f).flags&flagClosed != 0 {
		return ErrClosed
	}
	metaOf(f).flags |= flagClosed
	if (metaOf(f).flags&flagDiscard != 0) || f.fd < 3 {
		return nil
	}
	if err := hostClose(f.fd); err != nil {
		return &PathError{Op: "close", Path: f.name, Err: err}
	}
	return nil
}

// Readdirnames reads the names of directory entries.
func (f *File) Readdirnames(n int) ([]string, error) {
	ents, err := f.Readdir(n)
	if err != nil {
		return nil, err
	}
	names := make([]string, 0, len(ents))
	for i := 0; i < len(ents); i++ {
		names = append(names, ents[i].Name())
	}
	return names, nil
}

// Readdir reads directory entries as FileInfo values.
func (f *File) Readdir(n int) ([]FileInfo, error) {
	ents, err := f.ReadDir(n)
	if err != nil {
		return nil, err
	}
	out := make([]FileInfo, 0, len(ents))
	for i := 0; i < len(ents); i++ {
		info, ierr := ents[i].Info()
		if ierr != nil {
			return out, ierr
		}
		out = append(out, info)
	}
	return out, nil
}

// ReadDir reads the directory and returns up to n entries sorted by name.
// When n > 0, at most n entries are returned per call; a subsequent call
// continues where the previous left off. io.EOF is returned when exhausted.
// When n <= 0, the remaining entries are returned in one shot (no EOF).
func (f *File) ReadDir(n int) ([]DirEntry, error) {
	if f == nil {
		return nil, ErrInvalid
	}
	m := metaOf(f)
	if m.flags&flagClosed != 0 {
		return nil, ErrClosed
	}
	if m.dirCache == nil && !m.dirEOF {
		ents, err := hostReadDir(f.name)
		if err != nil {
			return nil, &PathError{Op: "readdir", Path: f.name, Err: err}
		}
		m.dirCache = ents
		m.dirPos = 0
	}
	if m.dirPos >= len(m.dirCache) {
		m.dirEOF = true
		if n > 0 {
			return nil, io.EOF
		}
		return nil, nil
	}
	if n <= 0 {
		out := m.dirCache[m.dirPos:]
		m.dirPos = len(m.dirCache)
		m.dirEOF = true
		return out, nil
	}
	end := m.dirPos + n
	if end > len(m.dirCache) {
		end = len(m.dirCache)
	}
	out := m.dirCache[m.dirPos:end]
	m.dirPos = end
	if m.dirPos >= len(m.dirCache) {
		m.dirEOF = true
	}
	return out, nil
}

var (
	ErrInvalid    = errInvalid()
	ErrClosed     = errClosed()
	ErrExist      = errExist()
	ErrNotExist   = errNotExist()
	ErrPermission = errPermission()
)

// PathError is the os alias of fs.PathError (matches upstream).
type PathError = fs.PathError

func errInvalid() error    { return fs.ErrInvalid }
func errClosed() error     { return fs.ErrClosed }
func errExist() error      { return fs.ErrExist }
func errNotExist() error   { return fs.ErrNotExist }
func errPermission() error { return fs.ErrPermission }

func Exit(code int) { syscall.Exit(code) }

// UserCacheDir returns the default root directory for user-specific
// cached data (unix-shaped: $XDG_CACHE_HOME or $HOME/.cache).
func UserCacheDir() (string, error) {
	dir := Getenv("XDG_CACHE_HOME")
	if dir == "" {
		dir = Getenv("HOME")
		if dir == "" {
			return "", errInvalid()
		}
		dir += "/.cache"
	} else if dir[0] != '/' {
		return "", errInvalid()
	}
	return dir, nil
}

// Executable returns the path of the current executable when known.
// On wasmgc this is typically unavailable; Args[0] is returned when set.
func Executable() (string, error) {
	if len(Args) > 0 && Args[0] != "" {
		return Args[0], nil
	}
	return "", errInvalid()
}

// Process stores information about a process created by StartProcess.
// wasmgc does not spawn processes; Kill is a stub.
type Process struct {
	Pid int
}

// Kill is unsupported on wasmgc.
func (p *Process) Kill() error {
	if p == nil {
		return ErrInvalid
	}
	return errInvalid()
}

// ProcessState holds information about an exited process.
type ProcessState struct {
	pid    int
	status int
}

// Pid returns the process id.
func (p *ProcessState) Pid() int {
	if p == nil {
		return 0
	}
	return p.pid
}

// Exited reports whether the process has exited.
func (p *ProcessState) Exited() bool { return true }

// Success reports whether the program exited successfully.
func (p *ProcessState) Success() bool {
	return p != nil && p.status == 0
}

// Sys returns system-dependent exit information (nil on wasmgc).
func (p *ProcessState) Sys() any { return nil }

// SysUsage returns system-dependent resource usage (nil on wasmgc).
func (p *ProcessState) SysUsage() any { return nil }

// String describes the process state.
func (p *ProcessState) String() string {
	if p == nil {
		return "<nil>"
	}
	return "exit status " + itoa(p.status)
}

// ExitCode returns the exit code, or -1 if unknown.
func (p *ProcessState) ExitCode() int {
	if p == nil {
		return -1
	}
	return p.status
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	neg := n < 0
	if neg {
		n = -n
	}
	var buf [20]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	if neg {
		i--
		buf[i] = '-'
	}
	return string(buf[i:])
}

func Getenv(key string) string {
	v, ok := runtime.Getenv(key)
	if !ok {
		return ""
	}
	return v
}

func LookupEnv(key string) (string, bool) {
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

func Environ() []string { return syscall.Environ() }

func Getwd() (string, error) {
	dir, err := syscall.Getwd()
	if err != nil {
		return "", &PathError{Op: "getwd", Path: ".", Err: err}
	}
	return dir, nil
}

func Chdir(dir string) error {
	if err := hostChdir(dir); err != nil {
		return &PathError{Op: "chdir", Path: dir, Err: err}
	}
	return nil
}

func Write(name string, data []byte, perm FileMode) error {
	return WriteFile(name, data, perm)
}

func WriteFile(name string, data []byte, perm FileMode) error {
	f, err := OpenFile(name, O_WRONLY|O_CREATE|O_TRUNC, perm)
	if err != nil {
		return err
	}
	_, werr := f.Write(data)
	cerr := f.Close()
	if werr != nil {
		return werr
	}
	return cerr
}

func Remove(name string) error {
	if err := hostRemove(name); err != nil {
		return &PathError{Op: "remove", Path: name, Err: err}
	}
	return nil
}

func RemoveAll(path string) error {
	if path == "" {
		return nil
	}
	if err := hostRemoveAll(path); err != nil {
		return &PathError{Op: "removeall", Path: path, Err: err}
	}
	return nil
}

func Rename(oldpath, newpath string) error {
	if err := hostRename(oldpath, newpath); err != nil {
		return &PathError{Op: "rename", Path: oldpath, Err: err}
	}
	return nil
}

func Mkdir(name string, perm FileMode) error {
	if err := hostMkdir(name, uint32(perm.Perm())); err != nil {
		return &PathError{Op: "mkdir", Path: name, Err: err}
	}
	return nil
}

func MkdirAll(path string, perm FileMode) error {
	if err := hostMkdirAll(path, uint32(perm.Perm())); err != nil {
		return &PathError{Op: "mkdir", Path: path, Err: err}
	}
	return nil
}

func TempDir() string {
	dir, err := hostTempDir()
	if err != nil || dir == "" {
		return "/tmp"
	}
	return dir
}

func MkdirTemp(dir, pattern string) (string, error) {
	if dir == "" {
		dir = TempDir()
	}
	name, err := hostMkdtemp(dir, pattern)
	if err != nil {
		return "", &PathError{Op: "mkdirtemp", Path: dir, Err: err}
	}
	return name, nil
}

func CreateTemp(dir, pattern string) (*File, error) {
	if dir == "" {
		dir = TempDir()
	}
	name, fd, err := hostCreateTemp(dir, pattern)
	if err != nil {
		return nil, &PathError{Op: "createtemp", Path: dir, Err: err}
	}
	fileWrite = writeOpened
	return &File{fd: fd, name: name}, nil
}

// ReadFile reads the named file and returns its contents.
func ReadFile(name string) ([]byte, error) {
	f, err := Open(name)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var out []byte
	buf := make([]byte, 4096)
	for {
		n, rerr := f.Read(buf)
		if n > 0 {
			out = append(out, buf[:n]...)
		}
		if rerr == io.EOF {
			return out, nil
		}
		if rerr != nil {
			return out, rerr
		}
	}
}

// Open opens the named file for reading.
func Open(name string) (*File, error) {
	return OpenFile(name, O_RDONLY, 0)
}

// Create creates or truncates the named file.
func Create(name string) (*File, error) {
	return OpenFile(name, O_RDWR|O_CREATE|O_TRUNC, 0666)
}

// DevNull is the null device name (/dev/null on unix-shaped wasmgc).
const DevNull = "/dev/null"

// Flags for OpenFile (subset of upstream).
const (
	O_RDONLY = 0
	O_WRONLY = 1
	O_RDWR   = 2
	O_APPEND = 1 << 10
	O_CREATE = 1 << 6
	O_EXCL   = 1 << 7
	O_TRUNC  = 1 << 9
	O_SYNC   = 1 << 12
)

// OpenFile opens the named file with the given flags. On Node this is the
// host filesystem. Browsers have no host FS: /dev/null still opens a discard
// sink, and every other path returns ENOSYS.
func OpenFile(name string, flag int, perm FileMode) (*File, error) {
	if !hostHasFS() {
		if name == DevNull {
			f := &File{fd: 3, name: DevNull}
			metaOf(f).flags = flagDiscard
			fileWrite = writeDiscard
			return f, nil
		}
		return nil, &PathError{Op: "open", Path: name, Err: syscall.ENOSYS}
	}
	fd, err := hostOpen(name, flag, uint32(perm.Perm()))
	if err != nil {
		return nil, &PathError{Op: "open", Path: name, Err: err}
	}
	fileWrite = writeOpened
	f := &File{fd: fd, name: name}
	metaOf(f).flags = flagAppendIf(flag)
	if st, serr := hostFstat(fd); serr == nil {
		if st.mode.IsDir() {
			metaOf(f).flags |= flagDir
		}
	}
	return f, nil
}

// Stat returns FileInfo for the named file.
func Stat(name string) (FileInfo, error) {
	st, err := hostStat(name, true)
	if err != nil {
		return nil, &PathError{Op: "stat", Path: name, Err: err}
	}
	return st, nil
}

// Lstat is like Stat but does not follow symlinks.
func Lstat(name string) (FileInfo, error) {
	st, err := hostStat(name, false)
	if err != nil {
		return nil, &PathError{Op: "lstat", Path: name, Err: err}
	}
	return st, nil
}

// ReadDir reads the named directory and returns entries sorted by filename.
func ReadDir(name string) ([]DirEntry, error) {
	ents, err := hostReadDir(name)
	if err != nil {
		return nil, &PathError{Op: "readdir", Path: name, Err: err}
	}
	return ents, nil
}

// Readlink returns the destination of the named symbolic link.
func Readlink(name string) (string, error) {
	s, err := hostReadlink(name)
	if err != nil {
		return "", &PathError{Op: "readlink", Path: name, Err: err}
	}
	return s, nil
}

// IsNotExist reports whether err indicates a file does not exist.
func IsNotExist(err error) bool {
	return isPathError(err, syscall.ENOENT)
}

// IsExist reports whether err indicates a file already exists.
func IsExist(err error) bool {
	return isPathError(err, syscall.EEXIST)
}

// IsPermission reports whether err indicates a permission error.
func IsPermission(err error) bool {
	return isPathError(err, syscall.EPERM) || isPathError(err, syscall.EACCES)
}

func isPathError(err error, errno syscall.Errno) bool {
	for err != nil {
		if pe, ok := err.(*PathError); ok {
			if e, ok := pe.Err.(syscall.Errno); ok && e == errno {
				return true
			}
			if e, ok := pe.Err.(syscall.Errno); ok && errno == syscall.EPERM && e == syscall.EACCES {
				return true
			}
		}
		u, ok := err.(interface{ Unwrap() error })
		if !ok {
			return false
		}
		err = u.Unwrap()
	}
	return false
}

type fileStat struct {
	name    string
	size    int64
	mode    FileMode
	modTime time.Time
}

func (s *fileStat) Name() string       { return s.name }
func (s *fileStat) Size() int64        { return s.size }
func (s *fileStat) Mode() FileMode     { return s.mode }
func (s *fileStat) ModTime() time.Time { return s.modTime }
func (s *fileStat) IsDir() bool        { return s.mode.IsDir() }
func (s *fileStat) Sys() any           { return nil }

type dirEntry struct {
	info fileStat
}

func (d dirEntry) Name() string            { return d.info.name }
func (d dirEntry) IsDir() bool             { return d.info.mode.IsDir() }
func (d dirEntry) Type() FileMode          { return d.info.mode.Type() }
func (d dirEntry) Info() (FileInfo, error) { return &d.info, nil }

func baseName(path string) string {
	if path == "" {
		return "."
	}
	end := len(path)
	for end > 1 && path[end-1] == '/' {
		end--
	}
	i := end - 1
	for i >= 0 && path[i] != '/' {
		i--
	}
	if i < 0 {
		return path[:end]
	}
	if i == end-1 {
		return path[:end]
	}
	return path[i+1 : end]
}

func errnoErr(errno int32) error {
	if errno == 0 {
		return nil
	}
	return syscall.Errno(errno)
}

func hostHasFS() bool { return runtime.HostHasFS() }

func hostOpen(name string, flag int, perm uint32) (int, error) {
	fd, errno := runtime.HostOpen(name, int32(flag), int32(perm))
	if errno != 0 {
		return -1, errnoErr(errno)
	}
	return int(fd), nil
}

func hostClose(fd int) error {
	return errnoErr(runtime.HostClose(int32(fd)))
}

func hostRead(fd int, b []byte, pos int64) (int, error) {
	n, errno := runtime.HostRead(int32(fd), b, pos)
	if errno != 0 {
		return int(n), errnoErr(errno)
	}
	return int(n), nil
}

func hostWrite(fd int, b []byte, pos int64) (int, error) {
	n, errno := runtime.HostWrite(int32(fd), b, pos)
	if errno != 0 {
		return int(n), errnoErr(errno)
	}
	return int(n), nil
}

func stdinRead(b []byte) (int, error) {
	n, errno := runtime.HostStdinRead(b)
	if errno != 0 {
		return 0, errnoErr(errno)
	}
	if n == 0 {
		return 0, io.EOF
	}
	return int(n), nil
}

func hostFstat(fd int) (*fileStat, error) {
	info, errno := runtime.HostFstat(int32(fd))
	if errno != 0 {
		return nil, errnoErr(errno)
	}
	return parseStat(info, ""), nil
}

func hostStat(name string, follow bool) (*fileStat, error) {
	followN := int32(0)
	if follow {
		followN = 1
	}
	info, errno := runtime.HostStat(name, followN)
	if errno != 0 {
		return nil, errnoErr(errno)
	}
	return parseStat(info, baseName(name)), nil
}

func parseStat(info, name string) *fileStat {
	// "size mode mtimeMs isDir isSymlink"
	var size, mode, mtime int64
	var isDir, isLink int
	field := 0
	n := int64(0)
	neg := false
	flush := func() {
		if neg {
			n = -n
		}
		switch field {
		case 0:
			size = n
		case 1:
			mode = n
		case 2:
			mtime = n
		case 3:
			isDir = int(n)
		case 4:
			isLink = int(n)
		}
		field++
		n = 0
		neg = false
	}
	for i := 0; i < len(info); i++ {
		c := info[i]
		if c == ' ' {
			flush()
			continue
		}
		if c == '-' && n == 0 {
			neg = true
			continue
		}
		if c >= '0' && c <= '9' {
			n = n*10 + int64(c-'0')
		}
	}
	if field < 5 {
		flush()
	}
	fm := FileMode(mode)
	if isDir != 0 {
		fm |= ModeDir
	}
	if isLink != 0 {
		fm |= ModeSymlink
	}
	return &fileStat{name: name, size: size, mode: fm, modTime: time.UnixMilli(mtime)}
}

func hostReadDir(name string) ([]DirEntry, error) {
	listing, errno := runtime.HostReadDir(name)
	if errno != 0 {
		return nil, errnoErr(errno)
	}
	var out []DirEntry
	start := 0
	for i := 0; i <= len(listing); i++ {
		if i < len(listing) && listing[i] != '\n' {
			continue
		}
		if i == start {
			start = i + 1
			continue
		}
		line := listing[start:i]
		start = i + 1
		tab := -1
		for j := 0; j < len(line); j++ {
			if line[j] == '\t' {
				tab = j
				break
			}
		}
		if tab < 0 {
			continue
		}
		st := parseStat(line[tab+1:], line[:tab])
		out = append(out, dirEntry{info: *st})
	}
	return out, nil
}

func hostMkdir(name string, perm uint32) error {
	return errnoErr(runtime.HostMkdir(name, int32(perm)))
}

func hostMkdirAll(name string, perm uint32) error {
	return errnoErr(runtime.HostMkdirAll(name, int32(perm)))
}

func hostRemove(name string) error {
	return errnoErr(runtime.HostRemove(name))
}

func hostRemoveAll(name string) error {
	return errnoErr(runtime.HostRemoveAll(name))
}

func hostRename(oldpath, newpath string) error {
	return errnoErr(runtime.HostRename(oldpath, newpath))
}

func hostChdir(dir string) error {
	return errnoErr(runtime.HostChdir(dir))
}

func hostTempDir() (string, error) {
	dir, errno := runtime.HostTempDir()
	return dir, errnoErr(errno)
}

func hostMkdtemp(dir, pattern string) (string, error) {
	path, errno := runtime.HostMkdtemp(dir, pattern)
	return path, errnoErr(errno)
}

func hostCreateTemp(dir, pattern string) (string, int, error) {
	path, fd, errno := runtime.HostMktemp(dir, pattern)
	if errno != 0 {
		return "", -1, errnoErr(errno)
	}
	return path, int(fd), nil
}

func hostReadlink(name string) (string, error) {
	s, errno := runtime.HostReadlink(name)
	return s, errnoErr(errno)
}

// Ensure File implements io.Reader / io.Writer / io.Seeker / fs.ReadDirFile.
var (
	_ io.Reader      = (*File)(nil)
	_ io.Writer      = (*File)(nil)
	_ io.Seeker      = (*File)(nil)
	_ fs.ReadDirFile = (*File)(nil)
)
