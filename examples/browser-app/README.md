# browser-app example

Browser page compiled with `wasmgc-go build -target=browser`.

Exercises `syscall/js` DOM wiring, `js.FuncOf` listeners, and JSPI suspension
from a click (`http.Get`, `time.Sleep`, channels).

## Build and serve

Build the driver from the **wasmgc-go repo root** first (this directory is its
own module, so `go run ../../cmd/wasmgc-go` will not work):

```bash
# from the wasmgc-go repo root:
go install ./cmd/wasmgc-go
# or: go build -o /tmp/wasmgc-go ./cmd/wasmgc-go
```

Then from this directory:

```bash
wasmgc-go build -target=browser -o app.wasm .
python3 -m http.server 8080
# open http://127.0.0.1:8080/
```

`-target=browser` writes `app.wasm`, `app.wasm.js`, and a minified browser
`wasmgc.js` (no Node fs/CLI) next to them. [`index.html`](index.html) loads
`./wasmgc.js` and `./app.wasm`.

Serve over HTTP(S); `file://` will not load ES modules correctly.

Requires a browser with Wasm GC and JSPI (Chrome/Edge 137+, Firefox 153+,
Safari 27+).
