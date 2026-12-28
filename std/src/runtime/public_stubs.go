// Public no-op / placeholder APIs linked on demand via rtlink.EnsurePublic.
// Kept separate from runtime.go so we do not pull unsafe, goexit, or generics
// when PackageHigh skips lowering GOROOT runtime.
package runtime

func GOMAXPROCS(n int) int {
	if n > 0 {
		return n
	}
	return 1
}

// gcGosched is go.runtime.gosched (suspending). Declared here so EnsurePublic
// can typecheck public_stubs alone; codegen maps it like goschedImport.
func gcGosched()

// finentry is one SetFinalizer registration.
type finentry struct {
	obj any
	fn  func()
}

// finq holds finalizers in registration order (lower rewrites SetFinalizer into
// registerFinalizer(obj, func(){ fn(obj) })). GC drains newest-first so an
// object that holds another (mallocfin A→B) finalizes before its referent.
// clear-with-nil removes by object identity. Not a real GC finalizer (docs/design/04).
var finq []finentry

func registerFinalizer(obj any, f func()) {
	// Replace any prior entry for obj.
	for i := range finq {
		if finq[i].obj == obj {
			finq[i].fn = f
			return
		}
	}
	finq = append(finq, finentry{obj: obj, fn: f})
}

func clearFinalizer(obj any) {
	for i := range finq {
		if finq[i].obj == obj {
			finq = append(finq[:i], finq[i+1:]...)
			return
		}
	}
}

// kept blocks finalizers for objects still "live" across GC. Real GC uses
// stack roots; we approximate with KeepAlive plus finroots.go when linked
// (enterRootFrame / noteRoot / noteGlobal). Slice not map — avoid pulling
// map runtime into every GC user.
var kept []any

func keptHas(x any) bool {
	for _, y := range kept {
		if y == x {
			return true
		}
	}
	return false
}

// GC is a no-op for collection (host GC). Yield so a goroutine spinning on
// GC() cannot livelock the single JSPI activation (issue30977 / issue25897a).
// Also runs SetFinalizer callbacks queued since the last GC (newest first),
// skipping objects marked by KeepAlive / fin root frames / globals.
func GC() {
	gcGosched()
	finRootsBeginGC()
	q := finq
	finq = nil
	var rest []finentry
	for i := len(q) - 1; i >= 0; i-- {
		e := q[i]
		if e.fn == nil {
			continue
		}
		if keptHas(e.obj) || finRootsKeep(e.obj) {
			rest = append(rest, e)
			continue
		}
		e.fn()
	}
	// Preserve kept entries in original relative order for a later GC.
	for i := len(rest) - 1; i >= 0; i-- {
		finq = append(finq, rest[i])
	}
	kept = nil
	finRootsEndGC()
}

func KeepAlive(x any) {
	// With finroots: live-until-KeepAlive clears stack slots so a later GC
	// in this frame can collect (stackobj). Do not also pin via kept — that
	// would keep the object alive across the next GC incorrectly.
	keepAliveFin(x)
	if finRootsActive() {
		return
	}
	if keptHas(x) {
		return
	}
	kept = append(kept, x)
}

// Stubs overridden when finroots.go is typechecked together with this file.
// Without finroots these stay no-ops / false so Caller/GC-only binaries
// and fmt hello never pull unsafe.
func finRootsKeep(obj any) bool                { return false }
func finRootsActive() bool                     { return false }
func finRootsBeginGC()                         {}
func finRootsEndGC()                           {}
func keepAliveFin(x any)                       {}
func enterRootFrame() int32                    { return 0 }
func leaveRootFrame(id int32)                  {}
func noteRoot(x any) int                       { return -1 }
func setRoot(i int, x any)                     {}
func setRoot2(i int, parent, kid any)          {}
func clearRoot(i int)                          {}
func rootBundleStart(i int, parent any, n int) {}
func rootBundleAdd(i int, x any)               {}
func noteGlobal(x any)                         {}
func setGlobalRoot(id int, x any)              {}
func clearGlobalRoot(id int)                   {}
func clearGlobal(x any)                        {}
func registerFinEdge(kid, parent any)          {}
func registerFinSlotEdge(kid any, slot int)    {}

// SetFinalizer queues finalizer to run on the next GC. The lowerer rewrites
// SetFinalizer(obj, fn) into registerFinalizer(func(){ fn(obj) }) so the
// concrete call is monomorphized; this stub remains for direct/linkname use.
func SetFinalizer(obj any, finalizer any) {}

// Host imports for lazy Error.stack capture and pclntab lookup.
// stackWalk captures the visible Go frames of the current goroutine, drops
// the first skip of them, and returns how many remain. When callers != 0 the
// walk starts with runtime.Callers itself.
func stackWalk(skip, callers int32) int32
func stackPC(i int32) uint32

// stackLookup resolves pc through the pclntab and returns the entry PC of
// its function, or 0. stackLine and stackStr read the last lookup.
func stackLookup(pc uint32) uint32
func stackLine() int32
func stackStr(which int32) string // 0: function name, 1: file

// funcRefBase matches pclntab.FuncRefBase.
const funcRefBase = 0x60000000

// registerFuncPC returns the PC that reflect.Value.Pointer reports for a
// named function value. id indexes the pclntab's function references.
// When the module carries a pclntab, codegen replaces this body with a
// stackLookup of that reference, so the PC is the function's entry PC.
func registerFuncPC(id int32) uintptr {
	return uintptr(funcRefBase + id*2)
}

// funcCache keeps one *Func per entry PC so repeated lookups compare equal.
var funcCache []*Func

func FuncForPC(pc uintptr) *Func {
	if pc == 0 {
		return nil
	}
	entry := uintptr(stackLookup(uint32(pc)))
	if entry == 0 {
		// Never return nil for a non-zero PC: GOROOT tests call .Name()
		// without a nil check (bug347/348).
		return &Func{entry: pc}
	}
	return cachedFunc(entry)
}

func cachedFunc(entry uintptr) *Func {
	for i := range funcCache {
		if funcCache[i].entry == entry {
			return funcCache[i]
		}
	}
	f := &Func{name: stackStr(0), entry: entry}
	funcCache = append(funcCache, f)
	return f
}

type Func struct {
	name  string
	entry uintptr
}

func (f *Func) Name() string {
	if f == nil {
		return ""
	}
	return f.name
}

func (f *Func) Entry() uintptr {
	if f == nil {
		return 0
	}
	return f.entry
}

func (f *Func) FileLine(pc uintptr) (string, int) {
	if f == nil || pc == 0 || stackLookup(uint32(pc)) == 0 {
		return "", 0
	}
	return stackFileName(), int(stackLine())
}

func stackFileName() string {
	file := stackStr(1)
	// go/token encodes //line :N (no file) as Filename ""; gc reports that
	// as "??" (issue22662).
	if file == "" {
		return "??"
	}
	return file
}

func Caller(skip int) (pc uintptr, file string, line int, ok bool) {
	if skip < 0 || stackWalk(int32(skip), 0) <= 0 {
		return 0, "", 0, false
	}
	p := stackPC(0)
	if stackLookup(p) == 0 {
		return 0, "", 0, false
	}
	return uintptr(p), stackFileName(), int(stackLine()), true
}

func Callers(skip int, pc []uintptr) int {
	if len(pc) == 0 || skip < 0 {
		return 0
	}
	n := int(stackWalk(int32(skip), 1))
	if n > len(pc) {
		n = len(pc)
	}
	// Return-PC convention: callers store pc+1 so FuncForPC(pc-1)
	// resolves the call site (gc ABI; see inline_callers.go).
	for i := 0; i < n; i++ {
		pc[i] = uintptr(stackPC(int32(i))) + 1
	}
	return n
}

type Frames struct {
	pcs []uintptr
	i   int
}

func (f *Frames) Next() (frame Frame, more bool) {
	if f == nil || f.i >= len(f.pcs) {
		return Frame{}, false
	}
	pc := f.pcs[f.i]
	f.i++
	more = f.i < len(f.pcs)
	if pc == 0 {
		return Frame{}, more
	}
	pc--
	entry := uintptr(stackLookup(uint32(pc)))
	if entry == 0 {
		return Frame{PC: pc}, more
	}
	fn := cachedFunc(entry)
	return Frame{
		PC:       pc,
		Func:     fn,
		Function: fn.name,
		File:     stackFileName(),
		Line:     int(stackLine()),
		Entry:    entry,
	}, more
}

type Frame struct {
	PC       uintptr
	Func     *Func
	Function string
	File     string
	Line     int
	Entry    uintptr
}

func CallersFrames(callers []uintptr) *Frames {
	pcs := make([]uintptr, len(callers))
	copy(pcs, callers)
	return &Frames{pcs: pcs}
}

// Stack writes a traceback of the current goroutine into buf.
func Stack(buf []byte, all bool) int {
	msg := "goroutine 1 [running]:\n"
	nfr := stackWalk(0, 0)
	for i := int32(0); i < nfr; i++ {
		pc := stackPC(i)
		entry := stackLookup(pc)
		if entry == 0 {
			continue
		}
		name := stackStr(0)
		if name == "runtime.main" || name == "runtime.goexit" {
			break
		}
		if name == "runtime.gopanic" {
			name = "panic"
		}
		msg += name + "()\n\t" + stackFileName() + ":" + stackItoa(int(stackLine())) +
			" +0x" + stackHex(pc-entry) + "\n"
	}
	return copy(buf, msg)
}

// stackItoa is a tiny int→decimal helper so this file stays free of strconv.
func stackItoa(n int) string {
	if n == 0 {
		return "0"
	}
	var buf [16]byte
	i := len(buf)
	neg := n < 0
	if neg {
		n = -n
	}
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

func stackHex(n uint32) string {
	const digits = "0123456789abcdef"
	var buf [8]byte
	i := len(buf)
	for {
		i--
		buf[i] = digits[n&15]
		n >>= 4
		if n == 0 {
			break
		}
	}
	return string(buf[i:])
}

// Language-test surface: symbols many $GOROOT/test cases import for GC /
// profiling / debugger hooks. Stubs so typecheck and compile succeed; real
// GC/profiling remain follow-ups.

const Compiler = "gc"

func NumCPU() int { return 1 }

func Breakpoint() {}

// MemStats is a stub heap-stats snapshot (fields used by language tests).
type MemStats struct {
	Alloc         uint64
	TotalAlloc    uint64
	Sys           uint64
	Lookups       uint64
	Mallocs       uint64
	Frees         uint64
	HeapAlloc     uint64
	HeapSys       uint64
	HeapIdle      uint64
	HeapInuse     uint64
	HeapReleased  uint64
	HeapObjects   uint64
	StackInuse    uint64
	StackSys      uint64
	MSpanInuse    uint64
	MSpanSys      uint64
	MCacheInuse   uint64
	MCacheSys     uint64
	BuckHashSys   uint64
	GCSys         uint64
	OtherSys      uint64
	NextGC        uint64
	LastGC        uint64
	PauseTotalNs  uint64
	PauseNs       [256]uint64
	PauseEnd      [256]uint64
	NumGC         uint32
	NumForcedGC   uint32
	GCCPUFraction float64
	EnableGC      bool
	DebugGC       bool
}

func ReadMemStats(m *MemStats) {
	if m == nil {
		return
	}
	*m = MemStats{}
}

var MemProfileRate int = 512 * 1024

type MemProfileRecord struct {
	AllocBytes, FreeBytes     int64
	AllocObjects, FreeObjects int64
	Stack0                    [32]uintptr
}

func (r *MemProfileRecord) InUseBytes() int64 { return r.AllocBytes - r.FreeBytes }

func (r *MemProfileRecord) InUseObjects() int64 {
	return r.AllocObjects - r.FreeObjects
}

func (r *MemProfileRecord) Stack() []uintptr {
	for i, v := range r.Stack0 {
		if v == 0 {
			return r.Stack0[0:i]
		}
	}
	return r.Stack0[0:]
}

// MemProfile reports no samples under wasmgc (stub).
func MemProfile(p []MemProfileRecord, inuseZero bool) (n int, ok bool) {
	return 0, true
}

// Goexit terminates the calling goroutine. Body-less: codegen throws
// $go.goexit so defers run and recover cannot stop the unwind.
func Goexit()

// Version returns the Go tree's version string.
func Version() string { return "wasmgc-go" }
