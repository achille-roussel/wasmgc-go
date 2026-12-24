# node-cli example

Small Node.js CLI compiled with `wasmgc-go build` (default `-target=node`).

Exercises `flag` / `os.Args`, temp files, `httptest` + `net/http`, `encoding/json`,
`regexp`, `slices` / `sort`, `time`, `sync.WaitGroup`, and context timeouts.

## Build and run

Requires Node.js with Wasm GC + JSPI (e.g. 26.13.1+). Build the driver from the
**wasmgc-go repo root** first (this directory is its own module, so
`go run ../../cmd/wasmgc-go` will not work):

```bash
# from the wasmgc-go repo root:
go install ./cmd/wasmgc-go
# or: go build -o /tmp/wasmgc-go ./cmd/wasmgc-go
```

Then from this directory:

```bash
wasmgc-go build -o node-cli.wasm .
printf '[{"name":"b","score":2},{"name":"a","score":1}]\n' > records.json
./node-cli.wasm.js -in records.json

# or compile-and-run:
wasmgc-go run . -- -in records.json
```

Flags: `-in` (required JSON array of `{name,score}`), `-out` (optional),
`-workers` (concurrent fetch workers, default 3).
