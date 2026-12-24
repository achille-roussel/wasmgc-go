# browser-app example

Browser page compiled with `wasmgc-go build -target=browser`.

Exercises `syscall/js` DOM wiring, `js.FuncOf` listeners, and JSPI suspension
from a click (`http.Get`, `time.Sleep`, channels).

## Build and serve

```bash
go run ../../cmd/wasmgc-go -- build -target=browser -o app.wasm .
python3 -m http.server 8080
# open http://127.0.0.1:8080/
```

`-target=browser` writes `app.wasm`, `app.wasm.js`, and a copy of `wasmgc.js`
next to them. [`index.html`](index.html) loads `./wasmgc.js` and `./app.wasm`.

Serve over HTTP(S); `file://` will not load ES modules correctly.

Requires a browser with Wasm GC and JSPI (Chrome/Edge 137+, Firefox 153+,
Safari 27+).
