# Standard library gaps

Audit of the packages this tree rewrites (`std/src`) and the overlays it applies on top of go1.27.4 (`std/overlay`). Compared against go1.27.4. Ranked by how likely a real program is to hit the gap, with silently wrong results first.

This document is the inventory after real `runtime.Goexit`, IANA time zones, and a browser host. Those are no longer gaps: `Goexit` unwinds the goroutine and runs defers, and `time.Local` / `time.LoadLocation` resolve a real zone on Node and in the browser.

## How to read the ranking

1. **Silent wrong** — the call succeeds and returns a plausible but incorrect value.
2. **Visible failure** — the call returns an error, panics, or does nothing the caller can observe as failure only if they check.
3. **Missing API** — the program does not compile. Listed per package after the behavioral gaps.

## Top gaps

1. **`net/http` client drops the request and misreports the response.** `Post` and `Do` reject a non-nil body with `ErrUnsupported`. `Do` forwards only `Content-Type`. Other request headers are ignored. The response `Status` string is left empty, response headers are left empty, and the body is buffered with `text()` rather than streamed. `Get` does not fill `Header` or `Status` either. A program that posts JSON, sends `Authorization`, or inspects response headers gets a result that looks like a completed request and is not the request it sent.

2. **`net/http.Header` is not the standard header map.** It is a small slice with case-sensitive `Get`/`Set` only. `Add`, `Del`, `Values`, `Clone`, and canonical MIME keys are missing. `ResponseWriter.Header` returns `Header` by value, so a handler that calls `w.Header().Set` can lose the write. `httptest` servers ignore the request method, headers, and body, and always invoke the handler as `GET`.

3. **`os` cannot open files, even though `ReadFile` can.** `ReadFile` returns the host file's bytes. `Open`, `OpenFile` (except `/dev/null`), `Stat`, `Lstat`, `ReadDir`, `Create`, `WriteFile`, `Mkdir`, and `Remove` still fail (`ENOENT` or `ENOSYS`). `os.Open` reports "no such file" for every path, including files that exist. `Stdin.Read` and `syscall.Read` return `ENOSYS`. A program that stats or opens a config file concludes the file is absent; one that only calls `ReadFile` gets the real contents.

4. **`os.Setenv` / `runtime.Setenv` keep a single override.** A second `Setenv` replaces the previous key. `Getenv` of the first key then falls through to the host and can return the old value. `Unsetenv` and `Clearenv` are missing. `syscall.Getenv` always reports the key as absent, and `syscall.Environ` returns nil. `os.Environ` therefore does not see the process environment.

5. **`reflect.StructOf`, `ChanOf`, `FuncOf`, and most of `MapOf` return placeholder types.** `StructOf` returns a struct type with no fields. `ChanOf` returns its element type. `ArrayOf` returns a nameless array type when that array is not already in the program. `MapOf` only builds `map[K]struct{}`. Code that builds a type at runtime and then reads fields or sends on the channel is silently operating on the wrong type. Missing relative to go1.27.4: `MakeChan`, `Select`, `NewAt`, `SliceAt`, `AppendSlice`, `Swapper`, `VisibleFields`.

6. **`unique.Make` does not intern.** Each call allocates a new handle, so `Make(a) == Make(b)` is false even when `a == b`.

7. **`context` cancellation causes are discarded.** `WithCancelCause`, `WithDeadlineCause`, and `WithTimeoutCause` ignore the cause. `Cause` returns `ctx.Err()` (`Canceled` or `DeadlineExceeded`), not the error the caller supplied.

8. **`sync.RWMutex` is a plain mutex.** Readers exclude each other. That is safe and slower, and it deadlocks a caller that takes `RLock` twice on one goroutine only if the mutex is not reentrant — the same as a writer lock. `sync.Cond` can wake spuriously (documented as allowed) and has no copy check.

9. **`runtime` observation APIs return zeros or constants.** `ReadMemStats` zeros the struct. `MemProfile` reports no samples. `AllocsPerRun` always returns 0. `GOROOT()` returns the environment variable, or "" when it is unset, and does not report a compiled-in root. `NumCPU` and `GOMAXPROCS` report 1. `Version` returns `wasmgc-go`. `SetFinalizer` as a direct call is a no-op (the compiler rewrites ordinary calls). These make profilers and environment checks silently conclude there is no heap and one CPU.

10. **`log` ignores date and file flags.** `Ldate`, `Ltime`, `Lshortfile`, and `Llongfile` never appear. `Output` ignores `calldepth`. Logs are the message only, including when the default `LstdFlags` are set.

## Behavioral inventory

### net/http and net/http/httptest

Present client surface: `Get`, `Head`, `Post`, `Do`, `Request`, `Response`, `Header.Get`/`Set`, `MaxBytesReader`, `ListenAndServe` (always `ErrUnsupported`), and an in-process `httptest.NewServer` that `Get` can reach.

Silent or incomplete:

- Request bodies on `Post` and `Do` are rejected.
- Request headers other than `Content-Type` are not sent.
- Response status text and headers are not populated.
- Response bodies are fully buffered as a string. There is no streaming read from `fetch`.
- `Header` does not implement the `http.Header` map API.
- `httptest.NewServer` matches the exact URL string and serves every request as `GET` with an empty body.
- No `Client`, `Transport`, cookie jar, proxy, redirect policy, or server (`ServeMux`, `ListenAndServeTLS`).

Missing exported API: see the `net/http` and `net/http/httptest` lists below. `NewRequest` is among the missing names; callers cannot build a request with the standard constructor.

### os and os/exec

Present: stdio files, `Args`, `Getenv`/`LookupEnv`/`Setenv`, `Getwd`, `Exit`, `ReadFile` (host contents), and failing stubs for `Open`, `OpenFile`, `Stat`, `Lstat`, `ReadDir`, `Readlink`, `Write`, `WriteFile`, `Remove`, `RemoveAll`.

Silent or incomplete:

- `Open`, `Stat`, and directory APIs still report every real path as missing or unsupported. `ReadFile` is the exception and returns host bytes.
- `File.Close` is a no-op.
- `File.Readdir` / `Readdirnames` return `ENOSYS`.
- `OpenFile("/dev/null")` succeeds and discards writes; other paths fail.
- `Setenv` retains one key only.
- `Getwd` goes to `syscall.Getwd`, which returns `ENOSYS`.

`os/exec` typechecks `Command` and then every `Run`/`Start`/`Output`/`CombinedOutput`/`LookPath` fails. `CommandContext` and `ExitError` are missing.

### runtime

Real for this PR: `Goexit`.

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

`StructOf` returns `struct` with no fields. `FuncOf` returns `func`. `ChanOf` returns the element type. `ArrayOf` falls back to a nameless array. `MapOf` returns a nameless map unless the element is an empty struct. `MakeFunc` of an unsupported signature returns without installing a wrapper. Several `Type` methods used by `fmt` stay stubs in source and are rewritten by the compiler when reachable.

### sync and context

`sync` exports the go1.27.4 type names (`Mutex`, `RWMutex`, `WaitGroup`, `Once`, `Cond`, `Pool`, `Map`). `RWMutex` serializes readers on one mutex. `Cond.Wait` uses the runtime semaphore and may wake spuriously. Overlay `sync.Pool` keeps a single local slot plus a victim list rather than per-P caches. Overlay `sync.Cond` drops the copy check.

`context` exports the go1.27.4 names, including `AfterFunc` and `WithoutCancel`. Cause-taking constructors ignore the cause, and `Cause` reports `Err()` instead.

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
- **unique:** `Make` does not intern.
- **syscall/js:** `Func.Release` is a no-op. `FuncOf` callbacks are invoked with empty `this` and `args`.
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

### net/http missing 173 / upstream 188 / ours 20

173 missing:

- `const DefaultMaxHeaderBytes`
- `const DefaultMaxHeaderValueCount`
- `const DefaultMaxIdleConnsPerHost`
- `const MethodConnect`
- `const MethodDelete`
- `const MethodOptions`
- `const MethodPatch`
- `const MethodPut`
- `const MethodTrace`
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
- `const StatusBadGateway`
- `const StatusBadRequest`
- `const StatusConflict`
- `const StatusContinue`
- `const StatusCreated`
- `const StatusEarlyHints`
- `const StatusExpectationFailed`
- `const StatusFailedDependency`
- `const StatusForbidden`
- `const StatusFound`
- `const StatusGatewayTimeout`
- `const StatusGone`
- `const StatusHTTPVersionNotSupported`
- `const StatusIMUsed`
- `const StatusInsufficientStorage`
- `const StatusInternalServerError`
- `const StatusLengthRequired`
- `const StatusLocked`
- `const StatusLoopDetected`
- `const StatusMethodNotAllowed`
- `const StatusMisdirectedRequest`
- `const StatusMovedPermanently`
- `const StatusMultiStatus`
- `const StatusMultipleChoices`
- `const StatusNetworkAuthenticationRequired`
- `const StatusNoContent`
- `const StatusNonAuthoritativeInfo`
- `const StatusNotAcceptable`
- `const StatusNotExtended`
- `const StatusNotFound`
- `const StatusNotImplemented`
- `const StatusNotModified`
- `const StatusOK`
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
- `const StatusServiceUnavailable`
- `const StatusSwitchingProtocols`
- `const StatusTeapot`
- `const StatusTemporaryRedirect`
- `const StatusTooEarly`
- `const StatusTooManyRequests`
- `const StatusUnauthorized`
- `const StatusUnavailableForLegalReasons`
- `const StatusUnprocessableEntity`
- `const StatusUnsupportedMediaType`
- `const StatusUpgradeRequired`
- `const StatusUseProxy`
- `const StatusVariantAlsoNegotiates`
- `const TimeFormat`
- `const TrailerPrefix`
- `func AllowQuerySemicolons`
- `func CanonicalHeaderKey`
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
- `func NewRequest`
- `func NewRequestWithContext`
- `func NewResponseController`
- `func NewServeMux`
- `func NotFound`
- `func NotFoundHandler`
- `func ParseCookie`
- `func ParseHTTPVersion`
- `func ParseSetCookie`
- `func ParseTime`
- `func PostForm`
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
- `func StatusText`
- `func StripPrefix`
- `func TimeoutHandler`
- `type Client`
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
- `var DefaultClient`
- `var DefaultServeMux`
- `var DefaultTransport`
- `var ErrAbortHandler`
- `var ErrBodyNotAllowed`
- `var ErrBodyReadAfterClose`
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

### net/http/httptest missing 5 / upstream 10 / ours 5

5 missing:

- `const DefaultRemoteAddr`
- `func NewRequestWithContext`
- `func NewTLSServer`
- `func NewTestServer`
- `func NewUnstartedServer`

### os missing 74 / upstream 119 / ours 46

74 missing:

- `const ModeAppend`
- `const ModeCharDevice`
- `const ModeDevice`
- `const ModeDir`
- `const ModeExclusive`
- `const ModeIrregular`
- `const ModeNamedPipe`
- `const ModePerm`
- `const ModeSetgid`
- `const ModeSetuid`
- `const ModeSocket`
- `const ModeSticky`
- `const ModeSymlink`
- `const ModeTemporary`
- `const ModeType`
- `const O_SYNC`
- `const SEEK_CUR`
- `const SEEK_END`
- `const SEEK_SET`
- `func Chdir`
- `func Chmod`
- `func Chown`
- `func Chtimes`
- `func Clearenv`
- `func CopyFS`
- `func Create`
- `func CreateTemp`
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
- `func Mkdir`
- `func MkdirAll`
- `func MkdirTemp`
- `func NewSyscallError`
- `func OpenInRoot`
- `func OpenRoot`
- `func Pipe`
- `func Rename`
- `func SameFile`
- `func StartProcess`
- `func Symlink`
- `func TempDir`
- `func Truncate`
- `func Unsetenv`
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

### reflect missing 12 / upstream 76 / ours 64

12 missing:

- `const SelectDefault`
- `const SelectRecv`
- `const SelectSend`
- `func AppendSlice`
- `func MakeChan`
- `func NewAt`
- `func Select`
- `func SliceAt`
- `func Swapper`
- `func VisibleFields`
- `type SelectCase`
- `type SelectDir`

### runtime missing 21 / upstream 51 / ours 127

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

### syscall missing 288 / upstream 318 / ours 44

288 missing:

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
- `func Clearenv`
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
- `func Setenv`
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
- `func Unsetenv`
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
