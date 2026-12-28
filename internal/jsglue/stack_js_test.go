package jsglue_test

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/achille-roussel/wasmgc-go/internal/jsglue"
	"github.com/achille-roussel/wasmgc-go/internal/pclntab"
	"github.com/achille-roussel/wasmgc-go/internal/wasm"
)

func TestStackHost(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not installed")
	}
	m := wasm.NewModule()
	ft := m.AddFuncType(nil, nil)
	host := m.ImportFunc("go", "host", ft)
	leaf := wasm.NewEncoder()
	leaf.Nop().Call(host)
	leafIdx := m.DefineFunc(ft, wasm.CodeFrom(nil, leaf))
	root := wasm.NewEncoder()
	root.Nop().Call(leafIdx)
	rootIdx := m.DefineFunc(ft, wasm.CodeFrom(nil, root))
	m.ExportFunc("run", rootIdx)
	raw, err := m.Encode()
	if err != nil {
		t.Fatal(err)
	}
	ranges, _, err := wasm.CodeFuncRanges(raw)
	if err != nil {
		t.Fatal(err)
	}
	tab := &pclntab.Table{Refs: []int{0}}
	for i, r := range ranges {
		name := []string{"main.leaf", "main.main"}[i]
		tab.Funcs = append(tab.Funcs, pclntab.Func{Name: name, Entry: r.InstrStart - 1, File: "/src/main.go", Line: 10 * (i + 1)})
		tab.Ranges = append(tab.Ranges, pclntab.Range{Start: r.InstrStart - 1, End: r.InstrEnd})
		tab.PCs = append(tab.PCs,
			pclntab.PCEntry{Offset: r.InstrStart - 1, Func: i, File: "/src/main.go", Line: 10 * (i + 1)},
			pclntab.PCEntry{Offset: r.InstrStart + 1, Func: i, File: "/src/other.go", Line: 10*(i+1) + 2})
	}
	tab.AddSynthetic(pclntab.Func{Name: "runtime.Callers", File: "r", Line: 1, Flags: pclntab.FuncCallers})
	tab.AddSynthetic(pclntab.Func{Name: "runtime.main", File: "r", Line: 1, Flags: pclntab.FuncMain})
	tab.AddSynthetic(pclntab.Func{Name: "runtime.goexit", File: "r", Line: 1, Flags: pclntab.FuncGoexit})
	bin := wasm.AppendCustomSection(raw, pclntab.SectionName, pclntab.Encode(tab))

	dir := t.TempDir()
	wasmPath := filepath.Join(dir, "m.wasm")
	if err := os.WriteFile(wasmPath, bin, 0o644); err != nil {
		t.Fatal(err)
	}
	src := jsglue.BrowserSource + "\nexport { createStackHost };\n"
	if err := os.WriteFile(filepath.Join(dir, "glue.mjs"), []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	script := filepath.Join(dir, "run.mjs")
	if err := os.WriteFile(script, []byte(stackHostJS), 0o644); err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command(node, script, wasmPath).CombinedOutput()
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	var got map[string]any
	if err := json.Unmarshal(out, &got); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	want := map[string]any{
		"caller":  "main.leaf@/src/other.go:12 main.main@/src/other.go:22 runtime.main@r:1 runtime.goexit@r:1",
		"callers": "runtime.Callers@r:1 main.leaf@/src/other.go:12 main.main@/src/other.go:22 runtime.main@r:1 runtime.goexit@r:1",
		"skip":    "main.main@/src/other.go:22 runtime.main@r:1 runtime.goexit@r:1",
		"ref":     "main.leaf@/src/main.go:10",
		"limit":   float64(7),
	}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("%s = %v, want %v", k, got[k], v)
		}
	}
}

const stackHostJS = `
import { readFileSync } from "node:fs";
import { createStackHost } from "./glue.mjs";

const module = new WebAssembly.Module(readFileSync(process.argv[2]));
const memory = new WebAssembly.Memory({ initial: 1 });
const host = createStackHost(module, () => memory);
const str = (w) => {
  const n = host.str(w, 0, 0);
  host.str(w, 0, n);
  return new TextDecoder().decode(new Uint8Array(memory.buffer, 0, n));
};
const show = (pc) => {
  if (!host.lookup(pc)) return "?";
  return str(0) + "@" + str(1) + ":" + host.line();
};
const walk = (skip, callers) => {
  const n = host.walk(skip, callers);
  const out = [];
  for (let i = 0; i < n; i++) out.push(show(host.pc(i)));
  return out.join(" ");
};
Error.stackTraceLimit = 7;
const res = {};
const inst = new WebAssembly.Instance(module, { go: { host() {
  res.caller = walk(0, 0);
  res.callers = walk(0, 1);
  res.skip = walk(1, 0);
} } });
inst.exports.run();
res.ref = show(0x60000000);
res.limit = Error.stackTraceLimit;
console.log(JSON.stringify(res));
`
