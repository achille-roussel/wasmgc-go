# wasmgc-go

A standalone Go → WebAssembly GC compiler. Go values are Wasm struct and array
references; the **host** garbage-collects them. The compiler does not embed the
Go GC, allocator, or linear-memory goroutine stacks—that is where the binary-size
win comes from.

Goroutines run on [JSPI](https://github.com/WebAssembly/js-promise-integration/blob/main/proposals/js-promise-integration/Overview.md)
(`WebAssembly.Suspending` / `promising`). **JSPI is always required**; there is no
opt-out for programs that never park.

The front end is `go/parser`, `go/types`, and a module-aware file list from the
`go` command. The compiler has its own structured IR and one Wasm GC backend. It
is a new toolchain in the spirit of TinyGo, not a `GOARCH` inside `cmd/compile`.

Design notes live in [`docs/design/`](docs/design/). The earlier `GOARCH=wasm3`
measurements and dead ends are unchanged in [`docs/wasm3-study/`](docs/wasm3-study/).

| Doc | What it decides |
|---|---|
| [00 Overview](docs/design/00-overview.md) | Goals, size and language targets, CLI |
| [01 Architecture](docs/design/01-architecture.md) | Pipeline, repository layout |
| [02 IR](docs/design/02-ir.md) | Structured IR, lowering, text format |
| [03 Type mapping](docs/design/03-type-mapping.md) | Go types as Wasm GC types |
| [04 Runtime and ABI](docs/design/04-runtime-and-abi.md) | Calls, panic, goroutines, channels, maps |
| [05 unsafe and reflect](docs/design/05-unsafe-and-reflect.md) | Supported subset and reflection |
| [06 Standard library](docs/design/06-stdlib-strategy.md) | Rewrites, vendoring, overlays |
| [07 Host and JS](docs/design/07-host-and-js.md) | Imports, JS glue, JSPI, Node/browser versions |
| [08 Testing](docs/design/08-testing.md) | IR goldens, Node execution, size tracking |
| [09 Bootstrap plan](docs/design/09-bootstrap-plan.md) | Milestones and workstreams |
| [10 Resolved decisions](docs/design/10-open-questions.md) | Closed design calls |

## Requirements

- **Go toolchain**: Go 1.27.4+ (stdlib pin `go1.27.4`).
- **Node.js**: Wasm GC + JSPI. CI uses **Node.js 26.13.1**. Node 25+ works with
  JSPI on by default. Node 22 is **not** supported (no `WebAssembly.Suspending`).
- **Browsers**: Wasm GC + JSPI (Chrome/Edge 137+, Firefox 153+, Safari 27+).

Install the driver:

```bash
go install ./cmd/wasmgc-go
# or from a checkout:
go build -o wasmgc-go ./cmd/wasmgc-go
```

`wasmgc-go version` prints the driver, host Go version/OS/ARCH, stdlib pin, and
module path.

## Quick start

Examples and `cmd/wasmgc-go/testdata/*` are **nested modules** (each has its own
`go.mod`). Run `wasmgc-go` from inside that directory with `.`, after installing
the driver from the repo root:

```bash
go install ./cmd/wasmgc-go

# Compile and run under Node (JSPI required)
cd cmd/wasmgc-go/testdata/println
wasmgc-go run .
wasmgc-go build -o hello.wasm .
wasmgc-go build -opt=z -o hello.opt.wasm .   # optional Binaryen post-pass
./hello.wasm.js
cd -

# Build for the browser (writes app.wasm, app.wasm.js, and minified wasmgc.js)
cd examples/browser-app
wasmgc-go build -target=browser -o app.wasm .
cd -

# Run stdlib package tests under Node (from the wasmgc-go module root)
wasmgc-go test -short encoding/json

# List rewrite APIs missing versus upstream
wasmgc-go std gaps

# Print compiler IR
cd cmd/wasmgc-go/testdata/empty_main
wasmgc-go dump-ir .
cd -
```

Use `wasmgc-go help` and `wasmgc-go help <command>` for flags and examples.

### Examples

**[`examples/node-cli`](examples/node-cli)** — Node CLI (flags, files, `net/http`, JSON):

```bash
cd examples/node-cli
# sample input
printf '[{"name":"b","score":2},{"name":"a","score":1}]\n' > records.json
wasmgc-go build -o node-cli.wasm .
./node-cli.wasm.js -in records.json
# or:
wasmgc-go run . -- -in records.json
```

**[`examples/browser-app`](examples/browser-app)** — DOM + `syscall/js` + JSPI from a click:

```bash
cd examples/browser-app
wasmgc-go build -target=browser -o app.wasm .
# Serve this directory (must be HTTP(S); file:// will not load modules), then open index.html.
python3 -m http.server 8080
# → http://127.0.0.1:8080/
```

`index.html` imports `./wasmgc.js` and `./app.wasm` next to itself (produced by
`-target=browser`).

## Binary sizes

Recorded names-off Wasm sizes from [`testdata/size/sizes.txt`](testdata/size/sizes.txt)
(bytes), without `wasm-opt` (`-opt=none`, the default):

| Program | Size |
|---|---:|
| empty `main` | 369 |
| builtin `println` | 1,544 |
| `fmt` hello | 58,104 |
| `fmt` + map | 89,040 |
| `fmt` + float | 166,789 |
| `fmt` + quote | 81,078 |
| `json_roundtrip` | 906,617 |

Hard CI ceilings are in [`testdata/size/budgets.txt`](testdata/size/budgets.txt).

### Optional `wasm-opt` post-pass

`wasmgc-go build` accepts `-opt=none|auto|s|z` (default **`none`** so CI and
size corpus stay independent of whether Binaryen is installed):

| Flag | Behavior |
|---|---|
| `-opt=none` | Skip (default). Fast, deterministic, no external deps. |
| `-opt=auto` | Run `wasm-opt --gufa-optimizing -Oz` if `wasm-opt` is on `PATH`, else skip. |
| `-opt=s` | `wasm-opt -Os` (error with install hint if missing; keeps the fast path). |
| `-opt=z` | `wasm-opt --gufa-optimizing -Oz` (error with install hint if missing). |

Override the binary with `-wasm-opt=/path/to/wasm-opt` or `$WASM_OPT`.
`run` / `test` also accept `-opt` but default to `none` so dev loops stay fast.

On large programs (`json_roundtrip`, examples), `-opt=z` typically cuts **~35%**
off the names-off Wasm. Install Binaryen from
https://github.com/WebAssembly/binaryen/releases (v134+ for Wasm GC + EH).

## Test coverage

- **`$GOROOT/test`**: language suite under Node + JSPI; **40** cases remain in
  [`testdata/gotest/skip.txt`](testdata/gotest/skip.txt) (down from 646 at M10).
  See [`docs/gotest-skip-categories.md`](docs/gotest-skip-categories.md).
- **Stdlib package tests**: packages in
  [`testdata/gotest/packages.txt`](testdata/gotest/packages.txt) via
  `wasmgc-go test`; **6** per-test skips under `testdata/gotest/stdlib/`.
- **E2E**: Node runners in `cmd/wasmgc-go` (`e2e_test.go`) and browser e2e
  (`browser_e2e_test.go`) covering `syscall/js`, host `os`, HTTP, and JSPI.

```bash
go test ./cmd/wasmgc-go -run 'TestCLI|TestSizeCorpus' -count=1
go test ./testdata/gotest/ -count=1 -short
```

## Known limitations

- `int` / `uint` / `uintptr` are 32-bit (same model as `GOARCH=386`).
- No preemption; a tight loop that never parks holds the thread.
- No WASI host in v1; JSPI is a JS API.
- Stdlib rewrites and overlays still have gaps (stubs, missing APIs, silent
  differences). Inventory: [`docs/stdlib-gaps.md`](docs/stdlib-gaps.md).
- Skip burn-down notes: [`docs/gotest-skip-categories.md`](docs/gotest-skip-categories.md).

## Repository layout

```
cmd/wasmgc-go/     driver (build, run, test, dump-ir, std, version)
internal/          load, check, IR, lower, codegen, wasm, pipeline, …
std/               rewritten packages, overlays, manifest
lib/wasmgc-browser.js  browser host glue (minified on -target=browser)
lib/wasmgc.js          Node/CLI host glue (imports wasmgc-browser.js)
examples/          node-cli and browser-app
docs/design/       design docs
docs/wasm3-study/  historical wasm3 study (unchanged)
prototypes/        engine spikes (EH, fat pointer, JSPI, …)
```
