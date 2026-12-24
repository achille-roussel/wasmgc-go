# node-cli example

Small Node.js CLI compiled with `wasmgc-go build` (default `-target=node`).

Exercises `flag` / `os.Args`, temp files, `httptest` + `net/http`, `encoding/json`,
`regexp`, `slices` / `sort`, `time`, `sync.WaitGroup`, and context timeouts.

## Build and run

From this directory (requires Node.js with Wasm GC + JSPI, e.g. 26.13.1+):

```bash
# from the wasmgc-go module root, with wasmgc-go on PATH or via go run:
go run ../../cmd/wasmgc-go -- build -o node-cli.wasm .
printf '[{"name":"b","score":2},{"name":"a","score":1}]\n' > records.json
./node-cli.wasm.js -in records.json

# or compile-and-run:
go run ../../cmd/wasmgc-go -- run . -- -in records.json
```

Flags: `-in` (required JSON array of `{name,score}`), `-out` (optional),
`-workers` (concurrent fetch workers, default 3).
