package runtime

// Host filesystem and env-list bridges. Bodies are filled by codegen
// (linear memory + go.runtime.fs* / envList / stdinRead). Linked on demand
// so fmt programs that only write stdout do not pull the FS imports.

func fsHas() int32
func fsOpen(pathPtr, pathLen, flag, perm int32) int32
func fsClose(fd int32) int32
func fsRead(fd, ptr, n, off int32) int32
func fsWrite(fd, ptr, n, off int32) int32
func fsStat(pathPtr, pathLen, follow, outPtr, max int32) int32
func fsFstat(fd, outPtr, max int32) int32
func fsReadDir(pathPtr, pathLen, outPtr, max int32) int32
func fsMkdir(pathPtr, pathLen, perm int32) int32
func fsMkdirAll(pathPtr, pathLen, perm int32) int32
func fsRemove(pathPtr, pathLen int32) int32
func fsRemoveAll(pathPtr, pathLen int32) int32
func fsRename(oldPtr, oldLen, newPtr, newLen int32) int32
func fsGetwd(outPtr, max int32) int32
func fsChdir(pathPtr, pathLen int32) int32
func fsTempDir(outPtr, max int32) int32
func fsMkdtemp(dirPtr, dirLen, patPtr, patLen, outPtr, max int32) int32
func fsMktemp(dirPtr, dirLen, patPtr, patLen, outPtr, max int32) int32
func fsReadlink(pathPtr, pathLen, outPtr, max int32) int32
func envList(outPtr, max int32) int32
func stdinReadHost(ptr, n int32) int32

// HostHasFS reports whether the host exposes a filesystem (Node).
func HostHasFS() bool

// HostOpen opens path. errno 0 means success.
func HostOpen(path string, flag, perm int32) (fd int32, errno int32)

func HostClose(fd int32) (errno int32)

func HostRead(fd int32, p []byte, off int64) (n int32, errno int32)

func HostWrite(fd int32, p []byte, off int64) (n int32, errno int32)

// HostStat returns a packed "size mode mtimeMs isDir isSymlink" line.
func HostStat(path string, follow int32) (info string, errno int32)

func HostFstat(fd int32) (info string, errno int32)

// HostReadDir returns newline-separated "name size mode mtimeMs isDir isSymlink".
func HostReadDir(path string) (listing string, errno int32)

func HostMkdir(path string, perm int32) (errno int32)

func HostMkdirAll(path string, perm int32) (errno int32)

func HostRemove(path string) (errno int32)

func HostRemoveAll(path string) (errno int32)

func HostRename(oldpath, newpath string) (errno int32)

func HostGetwd() (dir string, errno int32)

func HostChdir(path string) (errno int32)

func HostTempDir() (dir string, errno int32)

func HostMkdtemp(dir, pattern string) (path string, errno int32)

func HostMktemp(dir, pattern string) (path string, fd int32, errno int32)

func HostReadlink(path string) (target string, errno int32)

// HostEnvList returns host environment entries, one KEY=VALUE per line.
func HostEnvList() (list string, errno int32)

func HostStdinRead(p []byte) (n int32, errno int32)
