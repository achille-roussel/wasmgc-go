package jsglue_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/achille-roussel/wasmgc-go/internal/jsglue"
)

func TestStackCaptureHelpers(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not installed")
	}
	dir := t.TempDir()
	src := jsglue.BrowserSource + `
export {
  parseWasmStack,
  captureWasmFrames,
  applyPanicPCs,
  decodePclntab,
  lookupPclntab,
};
`
	browserPath := filepath.Join(dir, "wasmgc-browser.js")
	if err := os.WriteFile(browserPath, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	script := filepath.Join(dir, "stack_test.mjs")
	if err := os.WriteFile(script, []byte(stackHelperTestJS), 0o644); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(node, script)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("stack helper test: %v\n%s", err, out)
	}
}

const stackHelperTestJS = `
import {
  parseWasmStack,
  captureWasmFrames,
  applyPanicPCs,
  decodePclntab,
  lookupPclntab,
} from "./wasmgc-browser.js";

function assert(cond, msg) {
  if (!cond) throw new Error(msg);
}

function uleb(n) {
  const out = [];
  n = n >>> 0;
  while (n >= 0x80) {
    out.push((n & 0x7f) | 0x80);
    n >>>= 7;
  }
  out.push(n);
  return out;
}

function encodePclntab({ strings, funcs, pcs }) {
  const bytes = [0x57, 0x50, 0x43, 0x4c, 1];
  bytes.push(...uleb(strings.length));
  const enc = new TextEncoder();
  for (const s of strings) {
    const b = enc.encode(s);
    bytes.push(...uleb(b.length), ...b);
  }
  bytes.push(...uleb(funcs.length));
  for (const f of funcs) {
    bytes.push(...uleb(f.nameIdx), ...uleb(f.entryOff), ...uleb(f.endOff), ...uleb(f.fileIdx), ...uleb(f.line));
  }
  bytes.push(...uleb(pcs.length));
  let prev = 0;
  for (let i = 0; i < pcs.length; i++) {
    const off = pcs[i].off >>> 0;
    const delta = i === 0 ? off : (off - prev) >>> 0;
    bytes.push(...uleb(delta), ...uleb(pcs[i].fileIdx), ...uleb(pcs[i].line), ...uleb(pcs[i].funcIdx));
    prev = off;
  }
  return new Uint8Array(bytes);
}

const v8 = ` + "`" + `Error
    at host (file:///tmp/x.js:9:11)
    at wasm://wasm/dd57dd5a:wasm-function[1]:0x36
    at inner (wasm://wasm/dd57dd5a:wasm-function[2]:0x3b)
    at file:///tmp/x.js:12:14` + "`" + `;
const frames = parseWasmStack(v8);
assert(frames.length === 2, "v8 wasm frame count");
assert(frames[0].funcIndex === 1 && frames[0].pc === 0x36, "v8 first frame");
assert(frames[1].funcIndex === 2 && frames[1].pc === 0x3b, "v8 second frame");

const ff = ` + "`" + `captureWasmFrames@http://example/file.wasm:wasm-function[4]:0xabc
foo@http://example/app.js:1:1
wasm-function[7]:0x10` + "`" + `;
const ffFrames = parseWasmStack(ff);
assert(ffFrames.length === 2, "firefox wasm frame count");
assert(ffFrames[0].funcIndex === 4 && ffFrames[0].pc === 0xabc, "firefox named frame");
assert(ffFrames[1].funcIndex === 7 && ffFrames[1].pc === 0x10, "firefox bare frame");

const captured = [
  { pc: 0x200, funcIndex: 3 },
  { pc: 0x300, funcIndex: 4 },
];
const panic = [
  { pc: 0x1f0, funcIndex: 3 },
  { pc: 0x999, funcIndex: 9 },
];
applyPanicPCs(captured, panic);
assert(captured[0].pc === 0x1f0, "panic pc replaces matching func");
assert(captured[1].pc === 0x300, "panic pc ignored on func mismatch");

const tab = decodePclntab(encodePclntab({
  strings: ["", "main.go", "runtime.Callers", "main.main"],
  funcs: [
    { nameIdx: 2, entryOff: 0x100, endOff: 0x180, fileIdx: 1, line: 10 },
    { nameIdx: 3, entryOff: 0x180, endOff: 0x220, fileIdx: 1, line: 20 },
  ],
  pcs: [
    { off: 0x100, fileIdx: 1, line: 10, funcIdx: 0 },
    { off: 0x120, fileIdx: 1, line: 12, funcIdx: 0 },
    { off: 0x180, fileIdx: 0, line: 21, funcIdx: 1 },
    { off: 0x1c0, fileIdx: 1, line: 24, funcIdx: 1 },
  ],
}));
assert(tab && tab.pcs.length === 4, "decode pclntab");

const miss = lookupPclntab(tab, 0x50);
assert(miss == null, "pc before first entry");

const a = lookupPclntab(tab, 0x120);
assert(a && a.line === 12 && a.entry === 0x100 && a.name === "runtime.Callers" && a.file === "main.go", "exact pc");

const b = lookupPclntab(tab, 0x12f);
assert(b && b.line === 12 && b.entry === 0x100, "greatest pc <=");

const c = lookupPclntab(tab, 0x180);
assert(c && c.line === 21 && c.entry === 0x180 && c.name === "main.main" && c.file === "", "empty //line file");

const d = lookupPclntab(tab, 0x1c0);
assert(d && d.line === 24 && d.file === "main.go", "later line");

function wasmProbeModule() {
  // Minimal module: import go.host, export inner/run that nest a host call.
  return new Uint8Array([
    0x00,0x61,0x73,0x6d,0x01,0x00,0x00,0x00,
    0x01,0x04,0x01,0x60,0x00,0x00,
    0x02,0x0b,0x01,0x02,0x67,0x6f,0x04,0x68,0x6f,0x73,0x74,0x00,0x00,
    0x03,0x02,0x02,0x00,0x00,
    0x07,0x0f,0x02,0x03,0x72,0x75,0x6e,0x00,0x02,0x05,0x69,0x6e,0x6e,0x65,0x72,0x00,0x01,
    0x0a,0x0b,0x02,0x04,0x00,0x10,0x00,0x0b,0x04,0x00,0x10,0x01,0x0b,
  ]);
}

let live = null;
const probe = await WebAssembly.compile(wasmProbeModule());
const inst = await WebAssembly.instantiate(probe, {
  go: { host() { live = captureWasmFrames(); } },
});
inst.exports.run();
assert(live && live.length >= 2, "live wasm stack has frames");
assert(live[0].funcIndex === 1 && live[0].pc === 0x36, "live inner pc");
assert(live[1].funcIndex === 2 && live[1].pc === 0x3b, "live run pc");

console.log("ok");
`
