# Standard library gaps

Audit of the packages this tree rewrites (`std/src`) and the overlays it applies on top of go1.27.4 (`std/overlay`). Compared against go1.27.4. Ranked by how likely a real program is to hit the gap, with silently wrong results first.

This document is the inventory after PRs #87–#93 (browser host, streamed `net/http` + `httptest`, `os` file I/O and environment, `unique`/`context` causes/`sync.RWMutex`, dynamic `reflect` types, compiler/GOROOT polish) plus the correctness pass that followed: select recv of struct/array channel values, `reflect.New` on nested arrays, body-read cancel remapped to `context` errors, `httptest.ResponseRecorder.Body` as `*bytes.Buffer`, `reflect.Append`/`AppendSlice` capacity reuse, 64-bit `FileInfo.Size`, and incremental `File.ReadDir(n)`. Those are no longer gaps.

## How to read the ranking

1. **Silent wrong** — the call succeeds and returns a plausible but incorrect value.
2. **Visible failure** — the call returns an error, panics, or does nothing the caller can observe as failure only if they check.
3. **Missing API** — the program does not compile. Listed per package after the behavioral gaps.

## Top gaps

1. **`runtime` observation APIs return zeros or constants.** `ReadMemStats` zeros the struct. `MemProfile` reports no samples. `AllocsPerRun` always returns 0. `GOROOT()` returns the environment variable, or "" when it is unset, and does not report a compiled-in root. `NumCPU` and `GOMAXPROCS` report 1. `Version` returns `wasmgc-go`. `SetFinalizer` as a direct call is a no-op (the compiler rewrites ordinary calls). These make profilers and environment checks silently conclude there is no heap and one CPU.

2. **`log` ignores date and file flags.** `Ldate`, `Ltime`, `Lshortfile`, and `Llongfile` never appear. `Output` ignores `calldepth`. Logs are the message only, including when the default `LstdFlags` are set.

3. **`sync.Cond` can wake spuriously** (documented as allowed) and has no copy check. Overlay `sync.Pool` keeps a single local slot plus a victim list rather than per-P caches.

## Behavioral inventory

### net/http and net/http/httptest

Present client surface: `Get`, `Head`, `Post`, `PostForm`, `Do`, `Client` (`Timeout`), `NewRequest` / `NewRequestWithContext`, `Request`, `Response` (`Status`, `StatusCode`, `Proto`, `Header`, streamed `Body`), `Header` as `map[string][]string` with canonical keys, `MaxBytesReader`, `ListenAndServe` (always `ErrUnsupported`), and in-process `httptest` (`NewServer`, `NewRequest`, `ResponseRecorder` with `Body *bytes.Buffer`). Request `Context` cancellation and `Client.Timeout` abort the `fetch` through `AbortController`. Response bodies are read from the `ReadableStream`; `Close` cancels the reader. When the request context is canceled or times out while reading `resp.Body`, the read error is `context.Canceled` / `context.DeadlineExceeded` (so `errors.Is` works), not a raw JS `AbortError` string.

Silent or incomplete:

- `Response.Proto` is always `HTTP/1.1`. The Fetch API does not expose the negotiated HTTP version.
- Request bodies are read fully before `fetch`. The response is streamed; the request is not.
- `fetch` drops forbidden request headers (`Host`, `Content-Length`, `Cookie`, and the rest of the Fetch forbidden list).
- No `Transport`, cookie jar, proxy, redirect policy, or server (`ServeMux`, `ListenAndServeTLS`). `ListenAndServe` returns `ErrUnsupported`.

Missing exported API: see the `net/http` and `net/http/httptest` lists below.

### os and os/exec

Present on Node: host file operations (`Open`, `Create`, `OpenFile`, `File.Read`/`Write`/`Seek`/`Stat`/`Close`/`ReadDir`, `Stat`, `Lstat`, `ReadDir`, `ReadFile`, `WriteFile`, `Mkdir`, `MkdirAll`, `Remove`, `RemoveAll`, `Rename`, `Getwd`, `Chdir`, `TempDir`, `MkdirTemp`, `CreateTemp`), `Stdin.Read`, and the environment (`Getenv`, `LookupEnv`, `Setenv`, `Unsetenv`, `Clearenv`, `Environ`). Errors are `*PathError` values that unwrap to `syscall.Errno`. `errors.Is` matches `ErrNotExist`, `ErrExist`, and `ErrPermission` (`EACCES` and `EPERM`). `FileInfo.Size` is a full `int64` (host glue no longer truncates with `| 0`). `File.ReadDir(n)` / `Readdir(n)` return up to `n` entries per call when `n > 0`, with `io.EOF` when exhausted.

Browsers have no host filesystem. File operations return `ENOSYS`. `OpenFile("/dev/null")` still opens a discard sink. The browser environment starts empty; `Setenv` and the other mutators work on that store.

Silent or incomplete:

- `syscall.Read` still returns `ENOSYS`. `os.Stdin.Read` is the stdin path.
- `Chmod`, `Chtimes`, `Symlink`, and `Link` are still missing.

`os/exec` typechecks `Command` and then every `Run`/`Start`/`Output`/`CombinedOutput`/`LookPath` fails. `CommandContext` and `ExitError` are missing.

### runtime

Real: `Goexit` (landed with IANA zones in #86). Compiler finalizer / map-literal / select-value polish continues in later PRs.

Still stubbed or constant:

- `GOMAXPROCS` ignores the request except returning the argument or 1. `NumCPU` is 1.
- `GOROOT` returns the `GOROOT` environment variable, or "" when it is unset. The binary does not bake in a toolchain root. `Version` is `wasmgc-go`.
- `ReadMemStats` writes a zero `MemStats`. `MemProfile` returns no records.
- `Breakpoint` is a no-op.
- `SetFinalizer` body is empty; ordinary calls are rewritten by the compiler. A call through a function value does not register.
- `runtime/debug` `SetGCPercent`, `FreeOSMemory`, `SetMaxStack`, `SetMaxThreads`, `SetPanicOnFault`, `SetMemoryLimit`, `SetTraceback`, `WriteHeapDump`, and `SetCrashOutput` are no-ops. `ReadGCStats` zeros the struct. `ReadBuildInfo` returns `ok=false`.
- `runtime/pprof` profiles write a stub header and collect no samples. CPU profiling start/stop succeed and record nothing.
- `runtime/trace` start succeeds and records nothing; `IsEnabled` is false.

`syscall.Kill` returns nil without delivering a signal. `Getpid` is 1. `Getuid` and friends return 0.

### reflect

`StructOf`, `ArrayOf`, `SliceOf`, `PointerTo`, `MapOf`, `ChanOf`, and `FuncOf` intern canonical `reflect.Type` descriptors. Equal dynamic types satisfy `t1 == t2`. When the same shape already exists in the compiled module, the constructor reuses that Wasm-GC descriptor so `v.Interface().(struct{ X int })` works. Brand-new struct, array, and slice shapes are backed by a generic `[]any` container. `MapOf` uses the uniform runtime map. `ChanOf` / `MakeChan` / `Send` / `Recv` / `Select` use the uniform runtime channel. `FuncOf` + `MakeFunc` support `Value.Call` for any signature; typed `Interface().(func(...))` works for signatures that already have trampolines. `reflect.New` on nested arrays (for example `[3][2]int`) allocates real zeroed inner arrays so `Elem().Set` / `Index` round-trip. `Append` / `AppendSlice` reuse spare slice capacity when available. `NewAt` and `SliceAt` panic: Wasm GC has no linear address space for GC objects. Several `Type` methods used by `fmt` stay stubs in source and are rewritten by the compiler when reachable.

### sync and context

`sync` exports the go1.27.4 type names (`Mutex`, `RWMutex`, `WaitGroup`, `Once`, `Cond`, `Pool`, `Map`). `RWMutex` allows concurrent readers, excludes writers, and blocks new readers while a writer waits. `TryLock`, `TryRLock`, and `RLocker` match upstream. Unlock of an unlocked `RWMutex` panics. `Cond.Wait` uses the runtime semaphore and may wake spuriously. Overlay `sync.Pool` keeps a single local slot plus a victim list rather than per-P caches. Overlay `sync.Cond` drops the copy check.

`context` exports the go1.27.4 names, including `AfterFunc` and `WithoutCancel`. `WithCancelCause`, `WithDeadlineCause`, and `WithTimeoutCause` record a cause that `Cause` returns (including through `WithValue` wrappers and parent cancellation). Canceling a deadline/timeout context — including via parent cancellation — stops the host timer so sleep goroutines exit promptly. `AfterFunc`'s stop function closes its waiter so the goroutine does not stay blocked on `Done`; on a never-canceled context the first stop returns true and later stops return false.

### time

`Local`, `LoadLocation`, and `LoadLocationFromTZData` read host zoneinfo (directory or uncompressed zip) and parse TZif, including the POSIX extension string. When no zone file is present, `LoadLocation` uses embedded `time/tzdata` if that package is imported, and otherwise asks the host. The browser host builds zones from `Intl` one UTC year at a time (lazy). Offsets and transitions are the host offsets; abbreviations are the host short names and can differ from Go (`GMT+1` rather than `CET`). `IsDST` uses long names (`Daylight`/`Summer`) plus whether the year has a returning offset toggle, so permanent shifts such as `Europe/Istanbul` after 2016 stay non-DST. `Europe/Dublin`'s summer is named "Irish Standard Time" in Intl; the toggle rule matches Go for common years, but IANA's historical negative-DST bit is not exposed — import `time/tzdata` when exact IANA DST bits are required. An unrecognized `TZ` value falls back to UTC (no panic). `Local.String` for the Intl path is the IANA name from `Intl.DateTimeFormat().resolvedOptions().timeZone`. A known zone is not replaced with UTC. `ForceUSPacificForTesting` loads `America/Los_Angeles`. go1.27.4 also exports `MapZone` and `SupplementalData`; this rewrite does not. The rewrite also exports `RegisterEmbeddedTZData`, which `time/tzdata` calls because this compiler does not wire the upstream `go:linkname`.

`Parse` of a zone-less layout still uses `Local` after this change, which is what Go does.

### Other rewritten packages

- **testing:** `FailNow`, `Skip`, `Skipf`, and `SkipNow` call `runtime.Goexit`. Each test and each `T.Run` runs on its own goroutine. `AllocsPerRun` runs the function and returns 0. Benchmarks, fuzzing, examples, and coverage are not executed. `testing.Testing()` is always true. `CoverMode` is empty.
- **testing/synctest:** `Test` runs the function on the real clock. `Wait` is a no-op. `Sleep` is missing. Fake time does not advance.
- **encoding/gob:** only `GobEncoder`/`GobDecoder` payloads round-trip. Ordinary structs are not encoded. `Register` is missing.
- **log:** writes the message and optional prefix. Date, time, and file flags are ignored. Package-level `Output` is missing.
- **math/rand/v2:** global generator is a fixed PCG seed `(1, 2)`, so every process sees the same sequence. `IntN` uses a remainder and is biased. Most distribution helpers are missing. Methods `Float32`/`Float64` exist on `*Rand` but the package-level functions of those names are missing.
- **net:** `Pipe` and a dotted-IPv4 `ParseIP` only. IPv6 and hostnames parse as failure. `IP.String` returns `"?"` for non-IPv4. No dial, listen, or DNS.
- **unique:** `Make` interns per type; equal comparable values share a `Handle`.
- **syscall/js:** `ValueOf` accepts `js.Value`, `Func`, `*Func`, primitives, `[]any`, and `map[string]any`. `Func.Release` stores the callback id on the Go `Func` value. Deadlock detection stays enabled until at least one `Func` is registered. `Delete` is a no-op. `ValueError` is missing. Call/Invoke/New accept at most 3 arguments.
- **internal/testenv:** `GOROOT` returns `runtime.GOROOT()`. `SkipFlakyNet` does not skip.
- **unicode/utf8:** this rewrite exports only a small subset; most utf8 entry points are missing from `std/src` (the compiler build may still satisfy some programs from the materialized GOROOT — a program compiled only against this rewrite does not see them).

## Overlays

Overlays replace selected go1.27.4 files. Most are ports with a wasmgc constraint (no `uintptr` of a pointer, little-endian, unix path separators). Behavioral gaps:

- `crypto/internal/fips140/check`: verification is a no-op and `Verified` is set true when FIPS is enabled, so a caller believes the module check ran.
- `sync/pool`: one local slot, not a per-P pool. Correct as a cache, different eviction.
- `sync/cond`: no copy detector.
- `time/export_test.go`: test `init` calls `ForceUSPacificForTesting`, which loads `America/Los_Angeles`, matching upstream `internal_test.go`. `GorootZoneSource` and `LoadTzinfo` are exported for the zone tests. `CheckRuntimeTimerPeriodOverflow` only waits on a short timer; it does not probe the runtime timer heap.
- `time` test overlays shorten or skip timer stress cases that hang or flake under Node timers (`sleep_test.go`, `tick_test.go`). Those are test-only.
- `regexp/onepass.go` avoids a merge path that panics under this compiler.
- `strings/replace_test.go` indexes instead of ranging because a range value can still alias when the compiler's copy is skipped. Production `strings` overlay is a port.

## Missing exported API versus go1.27.4 on js/wasm

The listing below is the snapshot of `wasmgc-go std gaps` (default `GOOS=js GOARCH=wasm`). It includes only names that upstream exports for js/wasm. The host listing, including the linux syscall table, is `wasmgc-go std gaps -goos linux -goarch amd64`.

Counts are exported funcs, types, consts, and vars in non-test files. Methods are not listed separately.
Regenerate with: wasmgc-go std gaps -goos js -goarch wasm

### context missing 0 / upstream 17 / ours 17

None.

### encoding/gob missing 3 / upstream 9 / ours 6

3 missing:

- `func Register`
- `func RegisterName`
- `type CommonType`

### internal/abi missing 150 / upstream 185 / ours 61

150 missing:

- `const ArgsSizeUnknown`
- `const Array`
- `const Bool`
- `const BoundsConvert`
- `const BoundsIndex`
- `const BoundsMaxConst`
- `const BoundsMaxReg`
- `const BoundsSlice3Acap`
- `const BoundsSlice3Alen`
- `const BoundsSlice3B`
- `const BoundsSlice3C`
- `const BoundsSliceAcap`
- `const BoundsSliceAlen`
- `const BoundsSliceB`
- `const Chan`
- `const Complex128`
- `const Complex64`
- `const CurrentPCLnTabMagic`
- `const FUNCDATA_ArgInfo`
- `const FUNCDATA_ArgLiveInfo`
- `const FUNCDATA_ArgsPointerMaps`
- `const FUNCDATA_InlTree`
- `const FUNCDATA_LocalsPointerMaps`
- `const FUNCDATA_OpenCodedDeferInfo`
- `const FUNCDATA_StackObjects`
- `const FUNCDATA_WrapInfo`
- `const Float32`
- `const Float64`
- `const Func`
- `const FuncFlagAsm`
- `const FuncFlagSPWrite`
- `const FuncFlagTopFrame`
- `const FuncIDNormal`
- `const FuncIDWrapper`
- `const FuncID_abort`
- `const FuncID_asmcgocall`
- `const FuncID_asyncPreempt`
- `const FuncID_cgocallback`
- `const FuncID_corostart`
- `const FuncID_debugCallV2`
- `const FuncID_gcBgMarkWorker`
- `const FuncID_goexit`
- `const FuncID_gogo`
- `const FuncID_gopanic`
- `const FuncID_handleAsyncEvent`
- `const FuncID_mcall`
- `const FuncID_morestack`
- `const FuncID_mstart`
- `const FuncID_panicwrap`
- `const FuncID_rt0_go`
- `const FuncID_runCleanups`
- `const FuncID_runFinalizers`
- `const FuncID_runtime_main`
- `const FuncID_sigpanic`
- `const FuncID_systemstack`
- `const FuncID_systemstack_switch`
- `const FuncTabBucketSize`
- `const Go116PCLnTabMagic`
- `const Go118PCLnTabMagic`
- `const Go120PCLnTabMagic`
- `const Go12PCLnTabMagic`
- `const Int`
- `const Int16`
- `const Int32`
- `const Int64`
- `const Int8`
- `const Interface`
- `const Invalid`
- `const KindDirectIface`
- `const MINFUNC`
- `const Map`
- `const MapCtrlEmpty`
- `const MapGroupSlots`
- `const MapGroupSlotsBits`
- `const MapHashMightPanic`
- `const MapIndirectElem`
- `const MapIndirectKey`
- `const MapMaxElemBytes`
- `const MapMaxKeyBytes`
- `const MapNeedKeyUpdate`
- `const MaxPtrmaskBytes`
- `const PCDATA_ArgLiveIndex`
- `const PCDATA_InlTreeIndex`
- `const PCDATA_PanicBounds`
- `const PCDATA_StackMapIndex`
- `const PCDATA_UnsafePoint`
- `const Pointer`
- `const RF_DONE`
- `const RF_EXHAUSTED`
- `const RF_MISSING_PANIC`
- `const RF_PANIC`
- `const RF_READY`
- `const Slice`
- `const StackBig`
- `const StackNosplitBase`
- `const StackSmall`
- `const String`
- `const Struct`
- `const TraceArgsDotdotdot`
- `const TraceArgsEndAgg`
- `const TraceArgsEndSeq`
- `const TraceArgsLimit`
- `const TraceArgsMaxDepth`
- `const TraceArgsMaxLen`
- `const TraceArgsOffsetTooLarge`
- `const TraceArgsSpecial`
- `const TraceArgsStartAgg`
- `const Uint`
- `const Uint16`
- `const Uint32`
- `const Uint64`
- `const Uint8`
- `const Uintptr`
- `const UnsafePointRestart1`
- `const UnsafePointRestart2`
- `const UnsafePointRestartAtEntry`
- `const UnsafePointSafe`
- `const UnsafePointUnsafe`
- `const UnsafePointer`
- `const ZeroValSize`
- `func BoundsDecode`
- `func BoundsEncode`
- `func CommonSize`
- `func EscapeNonString`
- `func EscapeToResultNonString`
- `func ITabTypeOff`
- `func NewName`
- `func RTypeSize`
- `func StructFieldSize`
- `func TFlagOff`
- `func UncommonSize`
- `func UseInterfaceSwitchCache`
- `type BoundsErrorCode`
- `type CommonInterface`
- `type FuncFlag`
- `type FuncID`
- `type IntArgRegBitmap`
- `type InterfaceSwitch`
- `type InterfaceSwitchCache`
- `type InterfaceSwitchCacheEntry`
- `type Method`
- `type NonEmptyInterface`
- `type PCLnTabMagic`
- `type RF_State`
- `type RegArgs`
- `type SliceType`
- `type TypeAssert`
- `type TypeAssertCache`
- `type TypeAssertCacheEntry`
- `type UncommonType`

### internal/reflectlite missing 1 / upstream 12 / ours 34

1 missing:

- `type ValueError`

### internal/runtime/atomic missing 23 / upstream 59 / ours 36

23 missing:

- `func And32`
- `func And64`
- `func Anduintptr`
- `func Casint32`
- `func Casint64`
- `func Casp1`
- `func Loadint32`
- `func Loadint64`
- `func Loaduint`
- `func Loaduintptr`
- `func Or32`
- `func Or64`
- `func Oruintptr`
- `func Storeint32`
- `func Storeint64`
- `func Storeuintptr`
- `func Xaddint32`
- `func Xaddint64`
- `func Xchgint32`
- `func Xchgint64`
- `type Bool`
- `type Int64`
- `type Pointer`

### internal/runtime/maps missing 10 / upstream 11 / ours 2

10 missing:

- `const Use64BitHash`
- `func AlgInit`
- `func MemHash`
- `func MemHash32`
- `func MemHash64`
- `func NewEmptyMap`
- `func NewMap`
- `func StrHash`
- `type Iter`
- `var UseAeshash`

### internal/stringslite missing 0 / upstream 10 / ours 10

None.

### internal/testenv missing 31 / upstream 43 / ours 12

31 missing:

- `func CPUIsSlow`
- `func CPUProfilingBroken`
- `func CanInternalLink`
- `func CleanCmdEnv`
- `func Command`
- `func CommandContext`
- `func Executable`
- `func GoTool`
- `func GoToolPath`
- `func HasCGO`
- `func HasExternalNetwork`
- `func HasLink`
- `func HasParallelism`
- `func HasSymlink`
- `func MustHaveBuildMode`
- `func MustHaveCGO`
- `func MustHaveExternalNetwork`
- `func MustHaveLink`
- `func MustHaveParallelism`
- `func MustHaveSource`
- `func MustHaveSymlink`
- `func MustInternalLink`
- `func MustInternalLinkPIE`
- `func ParallelOn64Bit`
- `func SetGODEBUG`
- `func SkipIfShortAndSlow`
- `func SyscallIsNotSupported`
- `func WriteImportcfg`
- `type SpecialBuildTypes`
- `var NoSpecialBuildTypes`
- `var Sigquit`

### io/ioutil missing 0 / upstream 8 / ours 8

None.

### log missing 1 / upstream 27 / ours 26

1 missing:

- `func Output`

### math/rand/v2 missing 22 / upstream 28 / ours 6

22 missing:

- `func ExpFloat64`
- `func Float32`
- `func Float64`
- `func Int`
- `func Int32`
- `func Int32N`
- `func Int64`
- `func Int64N`
- `func N`
- `func NewChaCha8`
- `func NewZipf`
- `func NormFloat64`
- `func Perm`
- `func Shuffle`
- `func Uint`
- `func Uint32`
- `func Uint32N`
- `func Uint64`
- `func Uint64N`
- `func UintN`
- `type ChaCha8`
- `type Zipf`

### net missing 96 / upstream 102 / ours 6

96 missing:

- `const FlagBroadcast`
- `const FlagLoopback`
- `const FlagMulticast`
- `const FlagPointToPoint`
- `const FlagRunning`
- `const FlagUp`
- `const IPv4len`
- `const IPv6len`
- `func CIDRMask`
- `func Dial`
- `func DialIP`
- `func DialTCP`
- `func DialTimeout`
- `func DialUDP`
- `func DialUnix`
- `func FileConn`
- `func FileListener`
- `func FilePacketConn`
- `func IPv4Mask`
- `func InterfaceAddrs`
- `func InterfaceByIndex`
- `func InterfaceByName`
- `func Interfaces`
- `func JoinHostPort`
- `func Listen`
- `func ListenIP`
- `func ListenMulticastUDP`
- `func ListenPacket`
- `func ListenTCP`
- `func ListenUDP`
- `func ListenUnix`
- `func ListenUnixgram`
- `func LookupAddr`
- `func LookupCNAME`
- `func LookupHost`
- `func LookupIP`
- `func LookupMX`
- `func LookupNS`
- `func LookupPort`
- `func LookupSRV`
- `func LookupTXT`
- `func ParseCIDR`
- `func ParseMAC`
- `func ResolveIPAddr`
- `func ResolveTCPAddr`
- `func ResolveUDPAddr`
- `func ResolveUnixAddr`
- `func SplitHostPort`
- `func TCPAddrFromAddrPort`
- `func UDPAddrFromAddrPort`
- `type AddrError`
- `type Buffers`
- `type DNSConfigError`
- `type DNSError`
- `type Dialer`
- `type Error`
- `type Flags`
- `type HardwareAddr`
- `type IPAddr`
- `type IPConn`
- `type IPMask`
- `type IPNet`
- `type Interface`
- `type InvalidAddrError`
- `type KeepAliveConfig`
- `type ListenConfig`
- `type Listener`
- `type MX`
- `type NS`
- `type OpError`
- `type PacketConn`
- `type ParseError`
- `type Resolver`
- `type SRV`
- `type TCPAddr`
- `type TCPConn`
- `type TCPListener`
- `type UDPAddr`
- `type UDPConn`
- `type UnixAddr`
- `type UnixConn`
- `type UnixListener`
- `type UnknownNetworkError`
- `var DefaultResolver`
- `var ErrClosed`
- `var ErrWriteToConnected`
- `var IPv4allrouter`
- `var IPv4allsys`
- `var IPv4bcast`
- `var IPv4zero`
- `var IPv6interfacelocalallnodes`
- `var IPv6linklocalallnodes`
- `var IPv6linklocalallrouters`
- `var IPv6loopback`
- `var IPv6unspecified`
- `var IPv6zero`

### net/http missing 146 / upstream 188 / ours 49

146 missing:

- `const DefaultMaxHeaderBytes`
- `const DefaultMaxHeaderValueCount`
- `const DefaultMaxIdleConnsPerHost`
- `const SameSiteDefaultMode`
- `const SameSiteLaxMode`
- `const SameSiteNoneMode`
- `const SameSiteStrictMode`
- `const StateActive`
- `const StateClosed`
- `const StateHijacked`
- `const StateIdle`
- `const StateNew`
- `const StatusAccepted`
- `const StatusAlreadyReported`
- `const StatusConflict`
- `const StatusContinue`
- `const StatusEarlyHints`
- `const StatusExpectationFailed`
- `const StatusFailedDependency`
- `const StatusGatewayTimeout`
- `const StatusGone`
- `const StatusHTTPVersionNotSupported`
- `const StatusIMUsed`
- `const StatusInsufficientStorage`
- `const StatusLengthRequired`
- `const StatusLocked`
- `const StatusLoopDetected`
- `const StatusMisdirectedRequest`
- `const StatusMultiStatus`
- `const StatusMultipleChoices`
- `const StatusNetworkAuthenticationRequired`
- `const StatusNonAuthoritativeInfo`
- `const StatusNotAcceptable`
- `const StatusNotExtended`
- `const StatusNotImplemented`
- `const StatusNotModified`
- `const StatusPartialContent`
- `const StatusPaymentRequired`
- `const StatusPermanentRedirect`
- `const StatusPreconditionFailed`
- `const StatusPreconditionRequired`
- `const StatusProcessing`
- `const StatusProxyAuthRequired`
- `const StatusRequestEntityTooLarge`
- `const StatusRequestHeaderFieldsTooLarge`
- `const StatusRequestTimeout`
- `const StatusRequestURITooLong`
- `const StatusRequestedRangeNotSatisfiable`
- `const StatusResetContent`
- `const StatusSeeOther`
- `const StatusSwitchingProtocols`
- `const StatusTeapot`
- `const StatusTemporaryRedirect`
- `const StatusTooEarly`
- `const StatusTooManyRequests`
- `const StatusUnavailableForLegalReasons`
- `const StatusUnprocessableEntity`
- `const StatusUnsupportedMediaType`
- `const StatusUpgradeRequired`
- `const StatusUseProxy`
- `const StatusVariantAlsoNegotiates`
- `const TimeFormat`
- `const TrailerPrefix`
- `func AllowQuerySemicolons`
- `func DetectContentType`
- `func Error`
- `func FS`
- `func FileServer`
- `func FileServerFS`
- `func Handle`
- `func HandleFunc`
- `func ListenAndServeTLS`
- `func MaxBytesHandler`
- `func NewCrossOriginProtection`
- `func NewFileTransport`
- `func NewFileTransportFS`
- `func NewResponseController`
- `func NewServeMux`
- `func NotFound`
- `func NotFoundHandler`
- `func ParseCookie`
- `func ParseHTTPVersion`
- `func ParseSetCookie`
- `func ParseTime`
- `func ProxyFromEnvironment`
- `func ProxyURL`
- `func ReadRequest`
- `func ReadResponse`
- `func Redirect`
- `func RedirectHandler`
- `func Serve`
- `func ServeContent`
- `func ServeFile`
- `func ServeFileFS`
- `func ServeTLS`
- `func SetCookie`
- `func StripPrefix`
- `func TimeoutHandler`
- `type ClientConn`
- `type CloseNotifier`
- `type ConnState`
- `type Cookie`
- `type CookieJar`
- `type CrossOriginProtection`
- `type Dir`
- `type File`
- `type FileSystem`
- `type Flusher`
- `type HTTP2Config`
- `type Hijacker`
- `type ProtocolError`
- `type Protocols`
- `type PushOptions`
- `type Pusher`
- `type ResponseController`
- `type RoundTripper`
- `type SameSite`
- `type ServeMux`
- `type Server`
- `type Transport`
- `var DefaultServeMux`
- `var DefaultTransport`
- `var ErrAbortHandler`
- `var ErrBodyNotAllowed`
- `var ErrContentLength`
- `var ErrHandlerTimeout`
- `var ErrHeaderTooLong`
- `var ErrHijacked`
- `var ErrLineTooLong`
- `var ErrMissingBoundary`
- `var ErrMissingContentLength`
- `var ErrMissingFile`
- `var ErrNoCookie`
- `var ErrNoLocation`
- `var ErrNotMultipart`
- `var ErrNotSupported`
- `var ErrSchemeMismatch`
- `var ErrServerClosed`
- `var ErrShortBody`
- `var ErrSkipAltProtocol`
- `var ErrUnexpectedTrailer`
- `var ErrUseLastResponse`
- `var ErrWriteAfterFlush`
- `var LocalAddrContextKey`
- `var NoBody`
- `var ServerContextKey`

### net/http/httptest missing 4 / upstream 10 / ours 6

4 missing:

- `const DefaultRemoteAddr`
- `func NewTLSServer`
- `func NewTestServer`
- `func NewUnstartedServer`

### os missing 45 / upstream 119 / ours 75

45 missing:

- `func Chmod`
- `func Chown`
- `func Chtimes`
- `func CopyFS`
- `func DirFS`
- `func Executable`
- `func Expand`
- `func ExpandEnv`
- `func FindProcess`
- `func Getegid`
- `func Geteuid`
- `func Getgid`
- `func Getgroups`
- `func Getpagesize`
- `func Getpid`
- `func Getppid`
- `func Getuid`
- `func Hostname`
- `func IsTimeout`
- `func Lchown`
- `func Link`
- `func NewSyscallError`
- `func OpenInRoot`
- `func OpenRoot`
- `func Pipe`
- `func SameFile`
- `func StartProcess`
- `func Symlink`
- `func Truncate`
- `func UserCacheDir`
- `func UserConfigDir`
- `func UserHomeDir`
- `type LinkError`
- `type ProcAttr`
- `type Process`
- `type ProcessState`
- `type Root`
- `type Signal`
- `type SyscallError`
- `var ErrDeadlineExceeded`
- `var ErrNoDeadline`
- `var ErrNoHandle`
- `var ErrProcessDone`
- `var Interrupt`
- `var Kill`

### os/exec missing 4 / upstream 9 / ours 5

4 missing:

- `func CommandContext`
- `type ExitError`
- `var ErrDot`
- `var ErrWaitDelay`

### reflect missing 2 / upstream 76 / ours 74

`NewAt` and `SliceAt` are exported and panic: Wasm GC has no linear address for a GC object.

2 missing:

- `func Swapper`
- `func VisibleFields`

### runtime missing 21 / upstream 51 / ours 153

21 missing:

- `func BlockProfile`
- `func CPUProfile`
- `func GoroutineProfile`
- `func LockOSThread`
- `func MutexProfile`
- `func NumCgoCall`
- `func ReadTrace`
- `func SetBlockProfileRate`
- `func SetCPUProfileRate`
- `func SetCgoTraceback`
- `func SetDefaultGOMAXPROCS`
- `func SetMutexProfileFraction`
- `func StartTrace`
- `func StopTrace`
- `func ThreadCreateProfile`
- `func UnlockOSThread`
- `type BlockProfileRecord`
- `type PanicNilError`
- `type Pinner`
- `type StackRecord`
- `type TypeAssertionError`

### runtime/debug missing 1 / upstream 19 / ours 18

1 missing:

- `func ParseBuildInfo`

### runtime/pprof missing 10 / upstream 14 / ours 4

10 missing:

- `func Do`
- `func ForLabels`
- `func Label`
- `func Labels`
- `func NewProfile`
- `func Profiles`
- `func SetGoroutineLabels`
- `func WithLabels`
- `func WriteHeapProfile`
- `type LabelSet`

### runtime/trace missing 3 / upstream 13 / ours 10

3 missing:

- `func NewFlightRecorder`
- `type FlightRecorder`
- `type FlightRecorderConfig`

### sync missing 0 / upstream 12 / ours 12

None.

### sync/atomic missing 0 / upstream 47 / ours 47

None.

### syscall missing 285 / upstream 318 / ours 49

285 missing:

- `const AF_INET6`
- `const AF_UNIX`
- `const AF_UNSPEC`
- `const E2BIG`
- `const EACCES`
- `const EADDRINUSE`
- `const EADDRNOTAVAIL`
- `const EADV`
- `const EAFNOSUPPORT`
- `const EAGAIN`
- `const EALREADY`
- `const EBADE`
- `const EBADF`
- `const EBADFD`
- `const EBADMSG`
- `const EBADR`
- `const EBADRQC`
- `const EBADSLT`
- `const EBFONT`
- `const EBUSY`
- `const ECANCELED`
- `const ECASECLASH`
- `const ECHILD`
- `const ECHRNG`
- `const ECOMM`
- `const ECONNABORTED`
- `const ECONNREFUSED`
- `const ECONNRESET`
- `const EDEADLK`
- `const EDEADLOCK`
- `const EDESTADDRREQ`
- `const EDOM`
- `const EDOTDOT`
- `const EDQUOT`
- `const EEXIST`
- `const EFAULT`
- `const EFBIG`
- `const EFTYPE`
- `const EHOSTDOWN`
- `const EHOSTUNREACH`
- `const EIDRM`
- `const EILSEQ`
- `const EINPROGRESS`
- `const EINTR`
- `const EINVAL`
- `const EIO`
- `const EISCONN`
- `const EISDIR`
- `const EL2HLT`
- `const EL2NSYNC`
- `const EL3HLT`
- `const EL3RST`
- `const ELBIN`
- `const ELIBACC`
- `const ELIBBAD`
- `const ELIBEXEC`
- `const ELIBMAX`
- `const ELIBSCN`
- `const ELNRNG`
- `const ELOOP`
- `const EMFILE`
- `const EMLINK`
- `const EMSGSIZE`
- `const EMULTIHOP`
- `const ENAMETOOLONG`
- `const ENETDOWN`
- `const ENETRESET`
- `const ENETUNREACH`
- `const ENFILE`
- `const ENMFILE`
- `const ENOANO`
- `const ENOBUFS`
- `const ENOCSI`
- `const ENODATA`
- `const ENODEV`
- `const ENOENT`
- `const ENOEXEC`
- `const ENOLCK`
- `const ENOLINK`
- `const ENOMEDIUM`
- `const ENOMEM`
- `const ENOMSG`
- `const ENONET`
- `const ENOPKG`
- `const ENOPROTOOPT`
- `const ENOSHARE`
- `const ENOSPC`
- `const ENOSR`
- `const ENOSTR`
- `const ENOSYS`
- `const ENOTCONN`
- `const ENOTDIR`
- `const ENOTEMPTY`
- `const ENOTSOCK`
- `const ENOTSUP`
- `const ENOTTY`
- `const ENOTUNIQ`
- `const ENXIO`
- `const EOPNOTSUPP`
- `const EOVERFLOW`
- `const EPERM`
- `const EPFNOSUPPORT`
- `const EPIPE`
- `const EPROCLIM`
- `const EPROTO`
- `const EPROTONOSUPPORT`
- `const EPROTOTYPE`
- `const ERANGE`
- `const EREMCHG`
- `const EREMOTE`
- `const EROFS`
- `const ESHUTDOWN`
- `const ESOCKTNOSUPPORT`
- `const ESPIPE`
- `const ESRCH`
- `const ESRMNT`
- `const ESTALE`
- `const ETIME`
- `const ETIMEDOUT`
- `const ETOOMANYREFS`
- `const EUNATCH`
- `const EUSERS`
- `const EWOULDBLOCK`
- `const EXDEV`
- `const EXFULL`
- `const F_CNVT`
- `const F_DUPFD`
- `const F_DUPFD_CLOEXEC`
- `const F_GETFD`
- `const F_GETFL`
- `const F_GETLK`
- `const F_GETOWN`
- `const F_RDLCK`
- `const F_RGETLK`
- `const F_RSETLK`
- `const F_RSETLKW`
- `const F_SETFD`
- `const F_SETFL`
- `const F_SETLK`
- `const F_SETLKW`
- `const F_SETOWN`
- `const F_UNLCK`
- `const F_UNLKSYS`
- `const F_WRLCK`
- `const IPPROTO_IP`
- `const IPPROTO_IPV4`
- `const IPPROTO_IPV6`
- `const IPPROTO_TCP`
- `const IPPROTO_UDP`
- `const IPV6_V6ONLY`
- `const ImplementsGetwd`
- `const O_APPEND`
- `const O_CLOEXEC`
- `const O_CREAT`
- `const O_CREATE`
- `const O_DIRECTORY`
- `const O_EXCL`
- `const O_RDONLY`
- `const O_RDWR`
- `const O_SYNC`
- `const O_TRUNC`
- `const O_WRONLY`
- `const PathMax`
- `const SIGINT`
- `const SIGKILL`
- `const SIGQUIT`
- `const SIGTERM`
- `const SIGTRAP`
- `const SOCK_DGRAM`
- `const SOCK_RAW`
- `const SOCK_SEQPACKET`
- `const SOMAXCONN`
- `const SO_ERROR`
- `const SYS_FCNTL`
- `const S_IEXEC`
- `const S_IFBLK`
- `const S_IFBOUNDSOCK`
- `const S_IFCHR`
- `const S_IFCOND`
- `const S_IFDIR`
- `const S_IFDSOCK`
- `const S_IFIFO`
- `const S_IFLNK`
- `const S_IFMT`
- `const S_IFMUTEX`
- `const S_IFREG`
- `const S_IFSEMA`
- `const S_IFSHM`
- `const S_IFSHM_SYSV`
- `const S_IFSOCK`
- `const S_IFSOCKADDR`
- `const S_IREAD`
- `const S_IRGRP`
- `const S_IROTH`
- `const S_IRUSR`
- `const S_IRWXG`
- `const S_IRWXO`
- `const S_IRWXU`
- `const S_ISGID`
- `const S_ISUID`
- `const S_ISVTX`
- `const S_IWGRP`
- `const S_IWOTH`
- `const S_IWRITE`
- `const S_IWUSR`
- `const S_IXGRP`
- `const S_IXOTH`
- `const S_IXUSR`
- `const S_UNSUP`
- `const Stderr`
- `const Stdin`
- `const Stdout`
- `func Accept`
- `func Bind`
- `func Chdir`
- `func Chmod`
- `func Chown`
- `func CloseOnExec`
- `func Connect`
- `func Dup`
- `func Dup2`
- `func Fchdir`
- `func Fchmod`
- `func Fchown`
- `func Fsync`
- `func Ftruncate`
- `func Getcwd`
- `func Getgroups`
- `func Getpagesize`
- `func GetsockoptInt`
- `func Gettimeofday`
- `func Lchown`
- `func Link`
- `func Listen`
- `func Mkdir`
- `func NsecToTimespec`
- `func NsecToTimeval`
- `func ParseDirent`
- `func Pipe`
- `func Pread`
- `func Pwrite`
- `func RawSyscall6`
- `func ReadDirent`
- `func Readlink`
- `func Recvfrom`
- `func Recvmsg`
- `func Rename`
- `func Rmdir`
- `func Seek`
- `func Sendfile`
- `func SendmsgN`
- `func Sendto`
- `func SetNonblock`
- `func SetReadDeadline`
- `func SetWriteDeadline`
- `func SetsockoptInt`
- `func Shutdown`
- `func Socket`
- `func StartProcess`
- `func StopIO`
- `func StringBytePtr`
- `func Symlink`
- `func Sysctl`
- `func TimespecToNsec`
- `func TimevalToNsec`
- `func Truncate`
- `func Umask`
- `func Unlink`
- `func UtimesNano`
- `func Wait4`
- `type Conn`
- `type Dirent`
- `type Iovec`
- `type ProcAttr`
- `type RawConn`
- `type Rusage`
- `type Sockaddr`
- `type SockaddrInet4`
- `type SockaddrInet6`
- `type SockaddrUnix`
- `type SysProcAttr`
- `type Timespec`
- `type Timeval`
- `type WaitStatus`
- `var ForkLock`

### syscall/js missing 1 / upstream 20 / ours 23

1 missing:

- `type ValueError`

### testing missing 10 / upstream 27 / ours 17

10 missing:

- `func Benchmark`
- `func Coverage`
- `func RegisterCover`
- `func RunBenchmarks`
- `func RunExamples`
- `func RunTests`
- `type BenchmarkResult`
- `type Cover`
- `type CoverBlock`
- `type PB`

### testing/synctest missing 1 / upstream 3 / ours 2

1 missing:

- `func Sleep`

### time missing 0 / upstream 73 / ours 74

None.

### time/tzdata missing 0 / upstream 0 / ours 0

None.

### unique missing 0 / upstream 2 / ours 2

None.
