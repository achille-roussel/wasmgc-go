// overlay of go1.27.4 internal/buildcfg/zbootstrap.go
// wasmgc: generated bootstrap defaults for GOOS=js / GOARCH=wasm.
// The upstream source tarball omits this file (go tool dist writes it);
// materialize installs this overlay so go/build type-checks under wasmgc.

package buildcfg

const DefaultGO386 = `sse2`
const DefaultGOAMD64 = `v1`
const DefaultGOARM = `7`
const DefaultGOARM64 = `v8.0`
const DefaultGOMIPS = `hardfloat`
const DefaultGOMIPS64 = `hardfloat`
const DefaultGOPPC64 = `power8`
const DefaultGORISCV64 = `rva20u64`
const defaultGOEXPERIMENT = ``
const defaultGO_EXTLINK_ENABLED = ``
const defaultGO_LDSO = ``
const version = `go1.27.4`
const defaultGOOS = `js`
const defaultGOARCH = `wasm`
const DefaultGOFIPS140 = `off`
const DefaultCGO_ENABLED = ""
