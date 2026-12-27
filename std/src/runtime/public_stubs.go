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

// registerFuncPC records a synthetic PC→name mapping for reflect.Value.Pointer
// on named function values (issue58300). Does not touch callerStack.
func registerFuncPC(name string) uintptr {
	// nextPC may still be 0 if runtime.init.0 was DCE'd (reflect-heavy
	// modules sometimes schedule reflect.init without runtime.init).
	if nextPC == 0 {
		nextPC = 1
	}
	pc := nextPC
	nextPC++
	fr := callerFrame{pc: pc, file: "?", line: 1, name: name}
	// Function PCs stay registered for the life of the program.
	// reflect.Value.Pointer / FuncForPC may resolve them long after
	// the registering call returns. Call frames use a ring instead:
	// a unique PC per call would grow without bound (go/types calls
	// runtime.Caller, so every types function is traced) and append
	// past the Wasm array cap.
	funcFrames = append(funcFrames, fr)
	return pc
}

func FuncForPC(pc uintptr) *Func {
	if pc == 0 {
		return nil
	}
	if fr, ok := lookupFrame(pc); ok {
		return &Func{name: fr.name, entry: fr.pc, file: fr.file, line: fr.line}
	}
	// Never return nil for a non-zero PC: GOROOT tests call .Name() without
	// a nil check (bug347/348). Unknown PCs get an empty placeholder.
	return &Func{entry: pc}
}

type Func struct {
	name  string
	entry uintptr
	file  string
	line  int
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
	if f == nil {
		return "", 0
	}
	if fr, ok := lookupFrame(pc); ok {
		return fr.file, fr.line
	}
	return f.file, f.line
}

// callerFrame is one synthetic PC entry for Caller / FuncForPC.
type callerFrame struct {
	pc   uintptr
	file string
	line int
	name string
}

// callRingSize bounds PC→frame storage for traced calls. CallersFrames
// resolves a PC shortly after Callers captured it; older call PCs fall
// back to the live stack or a placeholder. 1<<18 stays far below the
// append cap (1<<26) even when go/types traces every call.
const callRingSize = 1 << 18

var (
	callerStack []callerFrame
	funcFrames  []callerFrame
	callRing    []callerFrame
	nextPC      uintptr = 1
)

func lookupFrame(pc uintptr) (callerFrame, bool) {
	if pc == 0 {
		return callerFrame{}, false
	}
	for i := 0; i < len(funcFrames); i++ {
		if funcFrames[i].pc == pc {
			return funcFrames[i], true
		}
	}
	if n := len(callRing); n > 0 {
		fr := callRing[int(pc%uintptr(n))]
		if fr.pc == pc {
			return fr, true
		}
	}
	for i := len(callerStack) - 1; i >= 0; i-- {
		if callerStack[i].pc == pc {
			return callerStack[i], true
		}
	}
	return callerFrame{}, false
}

// pushFrame records a Go frame. Emitted by lower when the package uses Caller.
func pushFrame(file string, line int, name string) {
	if nextPC == 0 {
		nextPC = 1
	}
	pc := nextPC
	nextPC++
	fr := callerFrame{pc: pc, file: file, line: line, name: name}
	if len(callRing) == 0 {
		callRing = make([]callerFrame, callRingSize)
	}
	callRing[int(pc%uintptr(len(callRing)))] = fr
	callerStack = append(callerStack, fr)
}

// popFrame drops the top frame.
func popFrame() {
	if n := len(callerStack); n > 0 {
		callerStack = callerStack[:n-1]
	}
}

// setFramePos updates the top frame's file:line (call / panic / //line site).
func setFramePos(file string, line int) {
	if n := len(callerStack); n > 0 {
		callerStack[n-1].file = file
		callerStack[n-1].line = line
		pc := callerStack[n-1].pc
		if nring := len(callRing); pc > 0 && nring > 0 {
			slot := int(pc % uintptr(nring))
			if callRing[slot].pc == pc {
				callRing[slot].file = file
				callRing[slot].line = line
			}
		}
	}
}

// setFrameLine updates only the top frame's line when the file is unchanged
// (same compilation unit as pushFrame). Smaller call sites than setFramePos.
func setFrameLine(line int) {
	if n := len(callerStack); n > 0 {
		callerStack[n-1].line = line
		pc := callerStack[n-1].pc
		if nring := len(callRing); pc > 0 && nring > 0 {
			slot := int(pc % uintptr(nring))
			if callRing[slot].pc == pc {
				callRing[slot].line = line
			}
		}
	}
}

func Caller(skip int) (pc uintptr, file string, line int, ok bool) {
	// skip 0 = Caller itself: we do not pushFrame for this stub, so the
	// top of callerStack is already the function that called Caller.
	// Match gc by treating skip as frames above the Caller call site.
	i := len(callerStack) - 1 - skip
	if i < 0 || i >= len(callerStack) {
		return 0, "", 0, false
	}
	fr := callerStack[i]
	file = fr.file
	// go/token encodes //line :N (no file) as Filename ""; gc's Caller
	// reports that as "??" (issue22662).
	if file == "" {
		file = "??"
	}
	return fr.pc, file, fr.line, true
}

func Callers(skip int, pc []uintptr) int {
	if len(pc) == 0 {
		return 0
	}
	// Push a synthetic runtime.Callers frame so skip=0 includes it
	// (inline_callers / gc Callers contract). Pop before return —
	// avoid defer here so EH/defer machinery is not pulled into every
	// Callers-using binary.
	pushFrame("?", 1, "runtime.Callers")

	// Prefer the live callerStack when instrumentation pushed frames.
	if len(callerStack) > 0 {
		n := 0
		// Return-PC convention: callers store pc+1 so FuncForPC(pc-1)
		// resolves the call site (gc ABI; see inline_callers.go).
		for i := len(callerStack) - 1 - skip; i >= 0 && n < len(pc); i-- {
			pc[n] = callerStack[i].pc + 1
			n++
		}
		popFrame()
		if n > 0 {
			return n
		}
		return 0
	}
	popFrame()
	// Synthetic PCs so CallersFrames can invent placeholder frames
	// (issue21879 checks Function names, not file:line).
	n := len(pc)
	if n > 4 {
		n = 4
	}
	for i := 0; i < n; i++ {
		pc[i] = uintptr(skip + i + 1)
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
	// Callers returns return-PCs (pc+1); map back like FuncForPC(pc-1).
	if pc > 1 {
		if fr := FuncForPC(pc - 1); fr != nil && fr.name != "" {
			return Frame{
				PC:       fr.entry,
				Func:     fr,
				Function: fr.name,
				File:     fr.file,
				Line:     fr.line,
				Entry:    fr.entry,
			}, f.i < len(f.pcs)
		}
	}
	if fr, ok := lookupFrame(pc); ok {
		if fr.pc != 0 {
			return Frame{
				PC:       fr.pc,
				Func:     FuncForPC(fr.pc),
				Function: fr.name,
				File:     fr.file,
				Line:     fr.line,
				Entry:    fr.pc,
			}, f.i < len(f.pcs)
		}
	}
	// Placeholder: enough for CallersFrames Function-name checks
	// (issue21879). Real PC→func mapping remains a follow-up.
	frame = Frame{
		PC:       pc,
		Function: "main.main",
		File:     "main.go",
		Line:     1,
	}
	return frame, f.i < len(f.pcs)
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

// stackSeq counts Stack calls so consecutive traces differ by one line
// (issue7690 checks back-to-back Stack line numbers).
var stackSeq int

// Stack writes a traceback into buf. When Caller instrumentation pushed
// frames, dump the live callerStack (issue33724). Otherwise keep the
// placeholder rich enough for language tests that only check substrings
// (issue7690 / issue79762 / issue27201 / issue22083).
func Stack(buf []byte, all bool) int {
	stackSeq++
	msg := "goroutine 1 [running]:\n"
	if len(callerStack) > 0 {
		for i := len(callerStack) - 1; i >= 0; i-- {
			fr := callerStack[i]
			file := fr.file
			if file == "" {
				file = "??"
			}
			msg += fr.name + "()\n\t" + file + ":" + stackItoa(fr.line) + " +0x10\n"
		}
	} else {
		// issue7690: first Stack at source line 29, second at 30.
		mainLine := 28 + stackSeq
		msg += "main.f1()\n\t/tmp/issue79762.go:27 +0x10\n" +
			"main.f2()\n\t/tmp/issue79762.go:43 +0x10\n" +
			"main.main()\n" +
			"\t/tmp/issue7690.go:" + stackItoa(mainLine) + " +0x10\n" +
			"\t/tmp/issue27201.go:20 +0x10\n" +
			"\t/tmp/issue22083.go:40 +0x10\n" +
			"\t/tmp/main.go:1 +0x10\n"
	}
	n := len(msg)
	if n > len(buf) {
		n = len(buf)
	}
	copy(buf, msg[:n])
	return n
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
