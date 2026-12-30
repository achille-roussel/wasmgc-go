package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io/fs"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"sync"
	"testing"
	"time"
)

// Smoke tests compile ./cmd/wasmgc-go to stage1.wasm once, then use that
// Wasm compiler to type-check and build small programs in Node and Chrome.
// They stay off the default e2e job (stage1 itself takes several minutes).
//
//	WASMGC_SELFHOST_SMOKE=1 go test ./cmd/wasmgc-go -run SelfhostSmoke -timeout 40m

var (
	stage1Once sync.Once
	stage1Wasm string
	stage1Err  error
)

func selfhostSmokeEnabled() bool {
	return os.Getenv("WASMGC_SELFHOST_SMOKE") == "1" || os.Getenv("WASMGC_SELFHOST") == "full"
}

func TestSelfhostSmokeNode(t *testing.T) {
	if !selfhostSmokeEnabled() {
		t.Skip("set WASMGC_SELFHOST_SMOKE=1")
	}
	if !jspiAvailable(t) {
		t.Fatal("JSPI required")
	}
	stage1, goroot, root := buildStage1(t)
	node := jspiNode(t)

	for _, tc := range []struct {
		name       string
		want       string
		checkStats bool // assert lookup hits >> rebuilds (guards unsafe.Pointer regression)
	}{
		{"m8_fmt_hello", "hello\n", true},
		{"go_types_check", "ok\n", true},
		{"println", "hello, world\n", false},
	} {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			copyTestdataPair(t, tc.name, dir)
			outWasm := filepath.Join(dir, tc.name+".wasm")
			cmd := exec.Command(node,
				"--experimental-wasm-growable-stacks", "--stack-size=65536",
				stage1+".js",
				"build", "-pure", "-goroot", goroot, "-moduleroot", root,
				"-opt=none", "-names=false", "-o", outWasm, ".",
			)
			cmd.Dir = dir
			cmd.Env = selfhostEnv()
			if tc.checkStats {
				cmd.Env = append(cmd.Env, "WASMGC_LOOKUP_STATS=1")
			}
			start := time.Now()
			out, err := cmd.CombinedOutput()
			if err != nil {
				t.Fatalf("stage1 build %s: %v\n%s", tc.name, err, out)
			}
			t.Logf("stage1 compiled %s in %s", tc.name, time.Since(start).Round(time.Millisecond))
			if tc.checkStats {
				assertLookupHitsDominate(t, string(out))
			}

			run := exec.Command(node,
				"--experimental-wasm-growable-stacks", "--stack-size=65536",
				filepath.Join(root, "lib", "wasmgc.js"),
				outWasm,
			)
			run.Env = selfhostEnv()
			got, err := run.CombinedOutput()
			if err != nil {
				t.Fatalf("run %s: %v\n%s", tc.name, err, got)
			}
			if string(got) != tc.want {
				t.Fatalf("%s stdout %q want %q", tc.name, got, tc.want)
			}
		})
	}
}

// lookupStatsRe matches ir.FormatLookupStats output printed by wasmgc-go build.
var lookupStatsRe = regexp.MustCompile(`lookup stats: hit=(\d+) rebuild=(\d+) miss_found=(\d+) true_miss=(\d+)`)

// assertLookupHitsDominate fails when the Stage-1 compiler rebuilds the name
// index on nearly every lookup. That is the self-hosted symptom of comparing
// unsafe.Pointer(&s[0]) under WasmGC (fresh fat pointers → ref.eq never hits).
func assertLookupHitsDominate(t *testing.T, combined string) {
	t.Helper()
	m := lookupStatsRe.FindStringSubmatch(combined)
	if m == nil {
		t.Fatalf("missing lookup stats in stage1 build output:\n%s", combined)
	}
	hit, _ := strconv.ParseUint(m[1], 10, 64)
	rebuild, _ := strconv.ParseUint(m[2], 10, 64)
	t.Logf("lookup stats: hit=%d rebuild=%d miss_found=%s true_miss=%s", hit, rebuild, m[3], m[4])
	if hit == 0 {
		t.Fatalf("lookup hit=0 rebuild=%d: index never reused (WasmGC unsafe.Pointer regression?)", rebuild)
	}
	// Healthy runs see hit/rebuild ≈ 10³–10⁵. Require hits to dominate rebuilds
	// by 10× so a total collapse (hit≈0, rebuild≈all) fails loudly.
	if rebuild > 0 && hit < rebuild*10 {
		t.Fatalf("lookup hit=%d rebuild=%d: hits should greatly exceed rebuilds", hit, rebuild)
	}
}

func TestSelfhostSmokeBrowser(t *testing.T) {
	if !selfhostSmokeEnabled() {
		t.Skip("set WASMGC_SELFHOST_SMOKE=1")
	}
	chrome := chromePath()
	if chrome == "" {
		if os.Getenv("WASMGC_BROWSER") == "1" {
			t.Fatal("WASMGC_BROWSER=1 but no Chrome binary found")
		}
		t.Skip("Chrome not found")
	}
	stage1, goroot, root := buildStage1(t)
	wasm, err := os.ReadFile(stage1)
	if err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		name string
		want string
	}{
		{"go_types_check", "ok\n"},
		{"println", "hello, world\n"},
	} {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			pkgDir := filepath.Join(root, "cmd", "wasmgc-go", "testdata", tc.name)
			outPath := "/tmp/wasmgc-selfhost-smoke/" + tc.name + ".wasm"
			pack, err := packTrees([]string{root, goroot, pkgDir})
			if err != nil {
				t.Fatal(err)
			}
			args := []string{
				"build", "-pure", "-goroot", goroot, "-moduleroot", root,
				"-opt=none", "-names=false", "-o", outPath, ".",
			}
			start := time.Now()
			got := runBrowserCompile(t, chrome, wasm, pack, browserCompileReq{
				Cwd:  pkgDir,
				Args: args,
				Out:  outPath,
				Env: map[string]string{
					"WASMGC_JS": filepath.Join(root, "lib", "wasmgc.js"),
				},
				RunOutput: true,
			})
			if got.Error != "" || got.Code != 0 {
				t.Fatalf("browser compile %s: code=%d err=%s\nstdout=%s\nstderr=%s",
					tc.name, got.Code, got.Error, got.Stdout, got.Stderr)
			}
			if got.RunStdout != tc.want {
				t.Fatalf("browser run %s stdout %q want %q (compile stdout=%q stderr=%q)",
					tc.name, got.RunStdout, tc.want, got.Stdout, got.Stderr)
			}
			t.Logf("browser stage1 compiled and ran %s in %s (%d bytes)",
				tc.name, time.Since(start).Round(time.Millisecond), len(got.Wasm))
		})
	}
}

// TestSelfhostBrowserStage2 compiles ./cmd/wasmgc-go with stage1-browser.wasm
// in headless Chrome and checks SHA-256 against the native stage1.wasm.
// Opt-in with the full fixed-point; invoked by scripts/selfhost.sh.
func TestSelfhostBrowserStage2(t *testing.T) {
	if os.Getenv("WASMGC_SELFHOST_BROWSER_STAGE2") != "1" {
		t.Skip("set WASMGC_SELFHOST_BROWSER_STAGE2=1")
	}
	chrome := chromePath()
	if chrome == "" {
		t.Fatal("Chrome required for browser Stage 2")
	}
	outDir := os.Getenv("OUT")
	if outDir == "" {
		outDir = "/tmp/wasmgc-selfhost"
	}
	stage1Path := filepath.Join(outDir, "stage1.wasm")
	browserPath := filepath.Join(outDir, "stage1-browser.wasm")
	stage1, err := os.ReadFile(stage1Path)
	if err != nil {
		t.Fatal(err)
	}
	browserWasm, err := os.ReadFile(browserPath)
	if err != nil {
		t.Fatal(err)
	}
	root := repoRoot(t)
	// WASMGC_GOROOT, not GOROOT: the host `go test` needs its own toolchain GOROOT.
	goroot := os.Getenv("WASMGC_GOROOT")
	if goroot == "" {
		goroot = filepath.Join(os.Getenv("HOME"), ".cache", "wasmgc-go", "goroot-go1.27.4")
	}
	pack, err := packTrees([]string{root, goroot})
	if err != nil {
		t.Fatal(err)
	}
	outPath := "/tmp/wasmgc-selfhost/stage2-browser.wasm"
	args := []string{
		"build", "-pure", "-goroot", goroot, "-moduleroot", root,
		"-opt=none", "-names=false", "-o", outPath, "./cmd/wasmgc-go",
	}
	start := time.Now()
	got := runBrowserCompile(t, chrome, browserWasm, pack, browserCompileReq{
		Cwd:  root,
		Args: args,
		Out:  outPath,
		Env: map[string]string{
			"WASMGC_JS": filepath.Join(root, "lib", "wasmgc.js"),
		},
		Timeout: 180 * time.Minute,
		HeapMB:  16384,
	})
	if got.Error != "" || got.Code != 0 {
		t.Fatalf("browser stage2: code=%d err=%s\nstdout=%s\nstderr=%s",
			got.Code, got.Error, got.Stdout, got.Stderr)
	}
	if len(got.Wasm) == 0 {
		t.Fatal("browser stage2 produced no wasm")
	}
	dst := filepath.Join(outDir, "stage2-browser.wasm")
	if err := os.WriteFile(dst, got.Wasm, 0o644); err != nil {
		t.Fatal(err)
	}
	sum1 := sha256.Sum256(stage1)
	sum2 := sha256.Sum256(got.Wasm)
	t.Logf("stage2-browser size=%d sha256=%s time=%s",
		len(got.Wasm), hex.EncodeToString(sum2[:]), time.Since(start).Round(time.Second))
	if sum1 != sum2 {
		t.Fatalf("SHA-256 mismatch\n  stage1:         %s (%d bytes)\n  stage2-browser: %s (%d bytes)",
			hex.EncodeToString(sum1[:]), len(stage1), hex.EncodeToString(sum2[:]), len(got.Wasm))
	}
}

func buildStage1(t *testing.T) (wasmPath, goroot, root string) {
	t.Helper()
	stage1Once.Do(func() {
		exe := buildDriver(t)
		goroot = materializeGOROOT(t, exe)
		root = repoRoot(t)
		dir, err := os.MkdirTemp("", "wasmgc-stage1-*")
		if err != nil {
			stage1Err = err
			return
		}
		out := filepath.Join(dir, "stage1.wasm")
		cmd := exec.Command(exe, "build",
			"-pure", "-goroot", goroot, "-moduleroot", root,
			"-opt=none", "-names=false", "-target=node",
			"-o", out, "./cmd/wasmgc-go",
		)
		cmd.Dir = root
		cmd.Env = append(os.Environ(), "PATH="+jspiNodePATH(), "WASMGC_JS="+filepath.Join(root, "lib", "wasmgc.js"))
		start := time.Now()
		b, err := cmd.CombinedOutput()
		if err != nil {
			stage1Err = fmt.Errorf("stage1 build: %v\n%s", err, b)
			return
		}
		stage1Wasm = out
		t.Logf("stage1.wasm built in %s", time.Since(start).Round(time.Second))
	})
	if stage1Err != nil {
		t.Fatal(stage1Err)
	}
	if stage1Wasm == "" {
		t.Fatal("stage1.wasm missing")
	}
	// buildDriver/materialize already ran inside Once; re-read paths for the caller.
	exe := buildDriver(t)
	return stage1Wasm, materializeGOROOT(t, exe), repoRoot(t)
}

func selfhostEnv() []string {
	root, _ := filepath.Abs(filepath.Join("..", ".."))
	env := os.Environ()
	env = append(env, "PATH="+jspiNodePATH())
	env = append(env, "WASMGC_JS="+filepath.Join(root, "lib", "wasmgc.js"))
	if os.Getenv("NODE_OPTIONS") == "" {
		env = append(env, "NODE_OPTIONS=--max-old-space-size=8192")
	}
	return env
}

func jspiNode(t *testing.T) string {
	t.Helper()
	for _, node := range jspiNodeCandidates() {
		if node == "node" {
			if p, err := exec.LookPath("node"); err == nil {
				return p
			}
			continue
		}
		if _, err := os.Stat(node); err == nil {
			return node
		}
	}
	t.Fatal("JSPI node not found")
	return ""
}

func copyTestdataPair(t *testing.T, name, dir string) {
	t.Helper()
	src := filepath.Join("testdata", name)
	for _, n := range []string{"main.go", "go.mod"} {
		data, err := os.ReadFile(filepath.Join(src, n))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, n), data, 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func packTrees(roots []string) ([]byte, error) {
	var buf bytes.Buffer
	buf.WriteString("WGFS")
	var count uint32
	var body bytes.Buffer
	seen := map[string]bool{}
	for _, root := range roots {
		root = filepath.Clean(root)
		err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() {
				if d.Name() == ".git" {
					return filepath.SkipDir
				}
				return nil
			}
			if !d.Type().IsRegular() {
				return nil
			}
			if seen[path] {
				return nil
			}
			seen[path] = true
			data, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			writePackFile(&body, path, data)
			count++
			return nil
		})
		if err != nil {
			return nil, err
		}
	}
	var hdr [4]byte
	binary.LittleEndian.PutUint32(hdr[:], count)
	buf.Write(hdr[:])
	buf.Write(body.Bytes())
	return buf.Bytes(), nil
}

func writePackFile(buf *bytes.Buffer, path string, data []byte) {
	var n [4]byte
	binary.LittleEndian.PutUint32(n[:], uint32(len(path)))
	buf.Write(n[:])
	buf.WriteString(path)
	binary.LittleEndian.PutUint32(n[:], uint32(len(data)))
	buf.Write(n[:])
	buf.Write(data)
}

type browserCompileReq struct {
	Cwd       string
	Args      []string
	Out       string
	Env       map[string]string
	RunOutput bool
	Timeout   time.Duration
	HeapMB    int
}

type browserCompileResult struct {
	Code      int    `json:"code"`
	Stdout    string `json:"stdout"`
	Stderr    string `json:"stderr"`
	Error     string `json:"error"`
	WasmB64   string `json:"wasm"`
	RunStdout string `json:"runStdout"`
	RunStderr string `json:"runStderr"`
	Wasm      []byte `json:"-"`
}

func runBrowserCompile(t *testing.T, chrome string, stage1, pack []byte, req browserCompileReq) browserCompileResult {
	t.Helper()
	if req.Timeout == 0 {
		req.Timeout = 20 * time.Minute
	}
	if req.HeapMB == 0 {
		req.HeapMB = 8192
	}
	glue, err := browserGlueBytes()
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := json.Marshal(req)
	if err != nil {
		t.Fatal(err)
	}

	resultCh := make(chan browserCompileResult, 1)
	mux := http.NewServeMux()
	mux.HandleFunc("/wasmgc.js", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/javascript")
		_, _ = w.Write(glue)
	})
	mux.HandleFunc("/stage1.wasm", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/wasm")
		_, _ = w.Write(stage1)
	})
	mux.HandleFunc("/fs.pack", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/octet-stream")
		_, _ = w.Write(pack)
	})
	mux.HandleFunc("/result", func(w http.ResponseWriter, r *http.Request) {
		var res browserCompileResult
		if err := json.NewDecoder(r.Body).Decode(&res); err != nil {
			http.Error(w, err.Error(), 400)
			return
		}
		if res.WasmB64 != "" {
			raw, err := base64.StdEncoding.DecodeString(res.WasmB64)
			if err != nil {
				res.Error = "decode wasm: " + err.Error()
			} else {
				res.Wasm = raw
			}
		}
		select {
		case resultCh <- res:
		default:
		}
		w.WriteHeader(204)
	})
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		fmt.Fprintf(w, `<!doctype html><meta charset="utf-8"><script type="module">
const cfg = %s;
const chunksOut = [];
const chunksErr = [];
const dec = new TextDecoder();
function unpack(buf) {
  const view = new DataView(buf.buffer, buf.byteOffset, buf.byteLength);
  const magic = String.fromCharCode(buf[0], buf[1], buf[2], buf[3]);
  if (magic !== "WGFS") throw new Error("bad pack magic " + magic);
  let off = 4;
  const n = view.getUint32(off, true); off += 4;
  const files = {};
  const td = new TextDecoder();
  for (let i = 0; i < n; i++) {
    const plen = view.getUint32(off, true); off += 4;
    const path = td.decode(buf.subarray(off, off + plen)); off += plen;
    const dlen = view.getUint32(off, true); off += 4;
    files[path] = buf.subarray(off, off + dlen); off += dlen;
  }
  return files;
}
function b64(bytes) {
  let s = "";
  const chunk = 0x8000;
  for (let i = 0; i < bytes.length; i += chunk) {
    s += String.fromCharCode.apply(null, bytes.subarray(i, i + chunk));
  }
  return btoa(s);
}
async function post(body) {
  await fetch("/result", {method:"POST", headers:{"content-type":"application/json"}, body: JSON.stringify(body)});
}
try {
  const { runWasm, installMemFS, memFSRead } = await import("/wasmgc.js");
  const pack = new Uint8Array(await (await fetch("/fs.pack")).arrayBuffer());
  const files = unpack(pack);
  installMemFS(files, { cwd: cfg.Cwd });
  const stage1 = new Uint8Array(await (await fetch("/stage1.wasm")).arrayBuffer());
  const code = await runWasm(stage1, {
    exitProcess: false,
    programArgs: cfg.Args,
    env: cfg.Env || {},
    stdout: (b) => chunksOut.push(dec.decode(b)),
    stderr: (b) => chunksErr.push(dec.decode(b)),
  });
  const compiled = memFSRead(cfg.Out);
  let runStdout = "";
  let runStderr = "";
  if (cfg.RunOutput && compiled && code === 0) {
    const runOut = [];
    const runErr = [];
    await runWasm(compiled, {
      exitProcess: false,
      stdout: (b) => runOut.push(dec.decode(b)),
      stderr: (b) => runErr.push(dec.decode(b)),
    });
    runStdout = runOut.join("");
    runStderr = runErr.join("");
  }
  await post({
    code,
    stdout: chunksOut.join(""),
    stderr: chunksErr.join(""),
    wasm: compiled ? b64(compiled) : "",
    runStdout,
    runStderr,
  });
} catch (e) {
  await post({code: -1, stdout: chunksOut.join(""), stderr: chunksErr.join(""), error: String(e && e.stack || e)});
}
</script>`, cfg)
	})

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: mux}
	go srv.Serve(ln)
	defer srv.Close()
	page := "http://" + ln.Addr().String() + "/"

	debugPort := freePort(t)
	userDir, err := os.MkdirTemp("", "wasmgc-chrome-selfhost-*")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(userDir)
	chromeCmd := exec.Command(chrome,
		"--headless=new",
		"--no-sandbox",
		"--disable-gpu",
		"--disable-dev-shm-usage",
		// Commas, not spaces: the Chrome wrapper splits --js-flags on spaces.
		// This Chrome accepts --wasm-growable-stacks (Node's experimental name is rejected).
		fmt.Sprintf("--js-flags=--max-old-space-size=%d,--wasm-growable-stacks,--stack-size=65536", req.HeapMB),
		"--remote-debugging-port="+debugPort,
		"--user-data-dir="+userDir,
		"about:blank",
	)
	var chromeLog bytes.Buffer
	chromeCmd.Stderr = &chromeLog
	chromeCmd.Stdout = &chromeLog
	if err := chromeCmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		_ = chromeCmd.Process.Kill()
		_, _ = chromeCmd.Process.Wait()
	}()

	wsURL := waitChromeWS(t, debugPort, &chromeLog)
	if err := chromeNavigate(wsURL, page); err != nil {
		t.Fatalf("chrome navigate: %v\n%s", err, chromeLog.String())
	}
	select {
	case got := <-resultCh:
		return got
	case <-time.After(req.Timeout):
		t.Fatalf("browser compile timeout\nchrome:\n%s", chromeLog.String())
	}
	return browserCompileResult{}
}
