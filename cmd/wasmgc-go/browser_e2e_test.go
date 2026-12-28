package main

import (
	"bufio"
	"bytes"
	"crypto/rand"
	"crypto/sha1"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/achille-roussel/wasmgc-go/internal/jsglue"
)

func browserGlueBytes() ([]byte, error) {
	s, err := jsglue.BrowserMinified()
	if err != nil {
		return nil, err
	}
	return []byte(s), nil
}

// TestBrowserE2E runs compiled programs in headless Chrome with JSPI.
// The glue is the minified browser runtime (lib/wasmgc-browser.js via
// jsglue.BrowserMinified). Set WASMGC_BROWSER=1 to require Chrome; otherwise
// the test runs when google-chrome is on PATH.
func TestBrowserE2E(t *testing.T) {
	chrome := chromePath()
	if chrome == "" {
		if os.Getenv("WASMGC_BROWSER") == "1" {
			t.Fatal("WASMGC_BROWSER=1 but no Chrome binary found")
		}
		t.Skip("Chrome not found")
	}
	exe := buildDriver(t)
	goroot := materializeGOROOT(t, exe)

	t.Run("println", func(t *testing.T) {
		got := runBrowserProgram(t, chrome, exe, goroot, "println", "", nil)
		if got.Code != 0 || got.Stdout != "hello, world\n" {
			t.Fatalf("println: %+v", got)
		}
	})
	t.Run("fmt", func(t *testing.T) {
		got := runBrowserProgram(t, chrome, exe, goroot, "m8_fmt_hello", "", nil)
		if got.Code != 0 || got.Stdout != "hello\n" {
			t.Fatalf("fmt: %+v", got)
		}
	})
	t.Run("chan", func(t *testing.T) {
		got := runBrowserProgram(t, chrome, exe, goroot, "m7_chan_unbuf", "", nil)
		if got.Code != 0 || got.Stdout != "7\n" {
			t.Fatalf("chan: %+v", got)
		}
	})
	t.Run("select_sleep", func(t *testing.T) {
		got := runBrowserProgram(t, chrome, exe, goroot, "m7_select_timeout", "", nil)
		if got.Code != 0 || got.Stdout != "timeout\n" {
			t.Fatalf("select: %+v", got)
		}
	})
	t.Run("panic", func(t *testing.T) {
		got := runBrowserProgram(t, chrome, exe, goroot, "unrecovered_panic", "", nil)
		all := got.Stdout + got.Stderr
		if got.Code != 2 || !strings.Contains(all, "panic: x") {
			t.Fatalf("panic: %+v", got)
		}
	})
	t.Run("os_exit", func(t *testing.T) {
		got := runBrowserProgram(t, chrome, exe, goroot, "os_exit", "", nil)
		if got.Code != 3 || got.Stdout != "before\n" {
			t.Fatalf("os.Exit: %+v", got)
		}
	})
	t.Run("json", func(t *testing.T) {
		got := runBrowserProgram(t, chrome, exe, goroot, "m9_json_struct", "", nil)
		want := "{\"name\":\"alice\",\"age\":30}\nalice\n30\n"
		if got.Code != 0 || got.Stdout != want {
			t.Fatalf("json: %+v", got)
		}
	})
	t.Run("http_get", func(t *testing.T) {
		got := runBrowserProgram(t, chrome, exe, goroot, "m9_http_get", "", []string{"HTTP_URL"})
		if got.Code != 0 || got.Stdout != "browser-http-ok\n" {
			t.Fatalf("http.Get: %+v", got)
		}
	})
	t.Run("http_header", func(t *testing.T) {
		got := runBrowserProgram(t, chrome, exe, goroot, "http_header", "", nil)
		if got.Code != 0 || got.Stdout != httpHeaderWant {
			t.Fatalf("http header/httptest: %+v", got)
		}
	})
	t.Run("http_client", func(t *testing.T) {
		got := runBrowserProgram(t, chrome, exe, goroot, "http_client", "", []string{"HTTP_BASE"})
		if got.Code != 0 || got.Stdout != httpClientWant {
			t.Fatalf("http client: %+v\nwant:\n%s", got, httpClientWant)
		}
	})
	t.Run("stack_trace", func(t *testing.T) {
		got := runBrowserProgram(t, chrome, exe, goroot, "stack_trace", "", nil)
		if got.Code != 0 || got.Stdout != stackTraceWant {
			t.Fatalf("stack trace: %+v\nwant:\n%s", got, stackTraceWant)
		}
	})
	t.Run("os_env", func(t *testing.T) {
		got := runBrowserProgram(t, chrome, exe, goroot, "browser_os_env", "", nil)
		if got.Code != 0 || got.Stdout != "ok\n" {
			t.Fatalf("os env: %+v", got)
		}
	})
	t.Run("os_fs", func(t *testing.T) {
		got := runBrowserProgram(t, chrome, exe, goroot, "browser_os_fs", "", nil)
		if got.Code != 0 || got.Stdout != "ok\n" {
			t.Fatalf("os fs ENOSYS: %+v", got)
		}
	})

	for _, tz := range []string{"Europe/Paris", "Asia/Taipei"} {
		tz := tz
		t.Run("zones_"+tz, func(t *testing.T) {
			got := runBrowserProgram(t, chrome, exe, goroot, "time_zones", tz, nil)
			if got.Code != 0 {
				t.Fatalf("zones exit %d stderr=%q stdout=%q", got.Code, got.Stderr, got.Stdout)
			}
			host := hostZoneOutput(t, tz)
			if err := compareZoneOffsets(host, got.Stdout); err != nil {
				t.Fatalf("%v\nbrowser:\n%s\nhost:\n%s", err, got.Stdout, host)
			}
			if !strings.Contains(got.Stdout, "LocalName "+tz) {
				t.Fatalf("Local name missing %s in %q", tz, got.Stdout)
			}
			if strings.Contains(got.Stdout, "ERR ") {
				t.Fatalf("zone load error: %s", got.Stdout)
			}
		})
	}

	t.Run("host_tz_span", func(t *testing.T) {
		got := runBrowserProgram(t, chrome, exe, goroot, "time_host_tz", "Europe/Paris", []string{"check"})
		if got.Code != 0 {
			t.Fatalf("host_tz exit %d stderr=%q stdout=%q", got.Code, got.Stderr, got.Stdout)
		}
		host := hostProgramOutput(t, "time_host_tz", []string{"check"}, "")
		if err := compareHostTZSpan(host, got.Stdout); err != nil {
			t.Fatalf("browser Intl vs host: %v\nbrowser:\n%s\nhost:\n%s", err, got.Stdout, host)
		}
	})

	t.Run("tzdata", func(t *testing.T) {
		got := runBrowserProgram(t, chrome, exe, goroot, "time_tzdata", "Europe/Paris", nil)
		if got.Code != 0 {
			t.Fatalf("tzdata exit %d stderr=%q stdout=%q", got.Code, got.Stderr, got.Stdout)
		}
		// Embedded TZif keeps Go abbreviations, unlike the Intl fallback.
		if !strings.Contains(got.Stdout, " CET ") || !strings.Contains(got.Stdout, " CEST ") {
			t.Fatalf("tzdata abbreviations: %q", got.Stdout)
		}
	})

	t.Run("browser_app", func(t *testing.T) {
		got := runBrowserAppInteractive(t, chrome, exe, goroot)
		if got.Error != "" {
			t.Fatalf("browser_app error: %s\nstdout=%q stderr=%q", got.Error, got.Stdout, got.Stderr)
		}
		if got.Code != 0 {
			t.Fatalf("browser_app exit %d stdout=%q stderr=%q", got.Code, got.Stdout, got.Stderr)
		}
		if got.DOMStatus != "bye" {
			t.Fatalf("status=%q want bye (dom=%+v)", got.DOMStatus, got)
		}
		if !strings.Contains(got.DOMOut, "Go — wasm") {
			t.Fatalf("fetch DOM out=%q", got.DOMOut)
		}
		if !strings.Contains(got.DOMTick, "tick at ") {
			t.Fatalf("tick DOM out=%q", got.DOMTick)
		}
	})
}

// browserAppResult extends browserResult with DOM snapshots from the interactive harness.
type browserAppResult struct {
	browserResult
	DOMStatus string `json:"domStatus"`
	DOMOut    string `json:"domOut"`
	DOMTick   string `json:"domTick"`
}

// runBrowserAppInteractive builds examples/browser-app, serves it with a quote
// API, clicks Fetch / Tick / Quit in-page, and asserts DOM state.
func runBrowserAppInteractive(t *testing.T, chrome, exe, goroot string) browserAppResult {
	t.Helper()
	root := repoRoot(t)
	src := filepath.Join(root, "examples", "browser-app")
	dir := t.TempDir()
	for _, n := range []string{"main.go", "go.mod"} {
		data, err := os.ReadFile(filepath.Join(src, n))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, n), data, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	wasmPath := filepath.Join(dir, "app.wasm")
	cmd := exec.Command(exe, "build", "-goroot", goroot, "-target", "browser", "-o", wasmPath, ".")
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build browser-app: %v\n%s", err, out)
	}
	wasm, err := os.ReadFile(wasmPath)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("examples/browser-app.wasm size = %d (names off)", len(wasm))
	glue, err := browserGlueBytes()
	if err != nil {
		t.Fatal(err)
	}

	resultCh := make(chan browserAppResult, 1)
	mux := http.NewServeMux()
	mux.HandleFunc("/wasmgc.js", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/javascript")
		_, _ = w.Write(glue)
	})
	mux.HandleFunc("/app.wasm", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/wasm")
		_, _ = w.Write(wasm)
	})
	mux.HandleFunc("/api/quote", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"id":1,"author":"wasm","text":"Go — wasm"}`)
	})
	mux.HandleFunc("/result", func(w http.ResponseWriter, r *http.Request) {
		var res browserAppResult
		if err := json.NewDecoder(r.Body).Decode(&res); err != nil {
			http.Error(w, err.Error(), 400)
			return
		}
		select {
		case resultCh <- res:
		default:
		}
		w.WriteHeader(204)
	})
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		fmt.Fprint(w, `<!doctype html><meta charset="utf-8"><div id="app"></div>
<script type="module">
const sleep = (ms) => new Promise((r) => setTimeout(r, ms));
const waitFor = async (fn, label) => {
  const deadline = Date.now() + 15000;
  while (Date.now() < deadline) {
    try { if (fn()) return; } catch (_) {}
    await sleep(20);
  }
  throw new Error("timeout waiting for " + label);
};
const chunksOut = [];
const chunksErr = [];
const dec = new TextDecoder();
try {
  const { runWasm } = await import("/wasmgc.js");
  const runP = runWasm("/app.wasm", {
    exitProcess: false,
    programArgs: ["/api/quote"],
    stdout: (b) => chunksOut.push(dec.decode(b)),
    stderr: (b) => chunksErr.push(dec.decode(b)),
  });
  await waitFor(() => document.getElementById("status")?.textContent === "ready", "ready");
  document.getElementById("btn-fetch").click();
  await waitFor(() => document.getElementById("status")?.textContent === "fetched", "fetched");
  const domOut = document.getElementById("out")?.textContent || "";
  document.getElementById("btn-tick").click();
  await waitFor(() => document.getElementById("status")?.textContent === "ticked", "ticked");
  const domTick = document.getElementById("out")?.textContent || "";
  document.getElementById("btn-quit").click();
  const code = await runP;
  const domStatus = document.getElementById("status")?.textContent || "";
  await fetch("/result", {
    method: "POST",
    headers: {"content-type": "application/json"},
    body: JSON.stringify({
      code,
      stdout: chunksOut.join(""),
      stderr: chunksErr.join(""),
      domStatus,
      domOut,
      domTick,
    }),
  });
} catch (e) {
  await fetch("/result", {
    method: "POST",
    headers: {"content-type": "application/json"},
    body: JSON.stringify({
      code: -1,
      stdout: chunksOut.join(""),
      stderr: chunksErr.join(""),
      error: String(e && e.stack || e),
    }),
  });
}
</script>`)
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
	userDir, err := os.MkdirTemp("", "wasmgc-chrome-app-*")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(userDir)
	chromeCmd := exec.Command(chrome,
		"--headless=new",
		"--no-sandbox",
		"--disable-gpu",
		"--disable-dev-shm-usage",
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
		time.Sleep(50 * time.Millisecond)
	}()

	wsURL := waitChromeWS(t, debugPort, &chromeLog)
	if err := chromeNavigate(wsURL, page); err != nil {
		t.Fatalf("chrome navigate: %v\n%s", err, chromeLog.String())
	}

	select {
	case got := <-resultCh:
		return got
	case <-time.After(90 * time.Second):
		t.Fatalf("browser_app timeout\nchrome:\n%s", chromeLog.String())
	}
	return browserAppResult{}
}

type browserResult struct {
	Code   int    `json:"code"`
	Stdout string `json:"stdout"`
	Stderr string `json:"stderr"`
	Error  string `json:"error"`
}

func chromePath() string {
	if p := os.Getenv("WASMGC_CHROME"); p != "" {
		return p
	}
	for _, name := range []string{"google-chrome", "google-chrome-stable", "chromium", "chromium-browser"} {
		if p, err := exec.LookPath(name); err == nil {
			return p
		}
	}
	return ""
}

func runBrowserProgram(t *testing.T, chrome, exe, goroot, name, tz string, args []string) browserResult {
	t.Helper()
	dir := t.TempDir()
	srcDir := filepath.Join("testdata", name)
	for _, n := range []string{"main.go", "go.mod"} {
		data, err := os.ReadFile(filepath.Join(srcDir, n))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, n), data, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	wasmPath := filepath.Join(dir, "prog.wasm")
	cmd := exec.Command(exe, "build", "-goroot", goroot, "-o", wasmPath, ".")
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build %s: %v\n%s", name, err, out)
	}
	wasm, err := os.ReadFile(wasmPath)
	if err != nil {
		t.Fatal(err)
	}
	glue, err := browserGlueBytes()
	if err != nil {
		t.Fatal(err)
	}

	resultCh := make(chan browserResult, 1)
	mux := http.NewServeMux()
	var httpURL string
	mux.HandleFunc("/wasmgc.js", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/javascript")
		_, _ = w.Write(glue)
	})
	mux.HandleFunc("/prog.wasm", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/wasm")
		_, _ = w.Write(wasm)
	})
	mux.HandleFunc("/hello", func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, "browser-http-ok")
	})
	mux.HandleFunc("/echo", func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		w.Header().Set("Content-Type", "text/plain")
		w.Header().Set("X-Echo", r.Header.Get("Content-Type"))
		w.Header().Set("X-Method", r.Method)
		w.Header().Set("X-Token", r.Header.Get("X-Token"))
		w.Header().Set("X-Multi", r.Header.Get("X-Multi"))
		_, _ = w.Write([]byte(r.Method + " " + string(body)))
	})
	mux.HandleFunc("/stream", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain")
		w.Header().Set("Content-Length", "12")
		_, _ = w.Write([]byte("hello-"))
		if f, ok := w.(http.Flusher); ok {
			f.Flush()
		}
		time.Sleep(20 * time.Millisecond)
		_, _ = w.Write([]byte("stream"))
	})
	mux.HandleFunc("/hang", func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
		case <-time.After(10 * time.Second):
		}
	})
	mux.HandleFunc("/result", func(w http.ResponseWriter, r *http.Request) {
		var res browserResult
		if err := json.NewDecoder(r.Body).Decode(&res); err != nil {
			http.Error(w, err.Error(), 400)
			return
		}
		select {
		case resultCh <- res:
		default:
		}
		w.WriteHeader(204)
	})
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		progArgs := append([]string{}, args...)
		for i, a := range progArgs {
			if a == "HTTP_URL" {
				progArgs[i] = httpURL + "hello"
			}
			if a == "HTTP_BASE" {
				progArgs[i] = strings.TrimRight(httpURL, "/")
			}
		}
		argJSON, _ := json.Marshal(progArgs)
		w.Header().Set("Content-Type", "text/html")
		fmt.Fprintf(w, `<!doctype html><meta charset="utf-8"><script type="module">
const args = %s;
const chunksOut = [];
const chunksErr = [];
const dec = new TextDecoder();
try {
  const { runWasm } = await import("/wasmgc.js");
  const code = await runWasm("/prog.wasm", {
    exitProcess: false,
    programArgs: args,
    stdout: (b) => chunksOut.push(dec.decode(b)),
    stderr: (b) => chunksErr.push(dec.decode(b)),
  });
  await fetch("/result", {method:"POST", headers:{"content-type":"application/json"}, body: JSON.stringify({code, stdout: chunksOut.join(""), stderr: chunksErr.join("")})});
} catch (e) {
  await fetch("/result", {method:"POST", headers:{"content-type":"application/json"}, body: JSON.stringify({code: -1, stdout: chunksOut.join(""), stderr: chunksErr.join(""), error: String(e && e.stack || e)})});
}
</script>`, argJSON)
	})

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: mux}
	go srv.Serve(ln)
	defer srv.Close()
	httpURL = "http://" + ln.Addr().String() + "/"

	page := httpURL
	debugPort := freePort(t)
	userDir, err := os.MkdirTemp("", "wasmgc-chrome-*")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(userDir)
	chromeCmd := exec.Command(chrome,
		"--headless=new",
		"--no-sandbox",
		"--disable-gpu",
		"--disable-dev-shm-usage",
		"--remote-debugging-port="+debugPort,
		"--user-data-dir="+userDir,
		"about:blank",
	)
	chromeCmd.Env = os.Environ()
	if tz != "" {
		chromeCmd.Env = append(chromeCmd.Env, "TZ="+tz)
	}
	var chromeLog bytes.Buffer
	chromeCmd.Stderr = &chromeLog
	chromeCmd.Stdout = &chromeLog
	if err := chromeCmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		_ = chromeCmd.Process.Kill()
		_, _ = chromeCmd.Process.Wait()
		// Chrome can still flush the profile after Wait returns.
		time.Sleep(50 * time.Millisecond)
	}()

	wsURL := waitChromeWS(t, debugPort, &chromeLog)
	if err := chromeNavigate(wsURL, page); err != nil {
		t.Fatalf("chrome navigate: %v\n%s", err, chromeLog.String())
	}

	select {
	case got := <-resultCh:
		if got.Error != "" {
			t.Fatalf("browser error: %s\nstdout=%q stderr=%q", got.Error, got.Stdout, got.Stderr)
		}
		return got
	case <-time.After(60 * time.Second):
		t.Fatalf("browser timeout for %s\nchrome:\n%s", name, chromeLog.String())
	}
	return browserResult{}
}

func hostZoneOutput(t *testing.T, tz string) string {
	t.Helper()
	return hostProgramOutput(t, "time_zones", nil, tz)
}

func hostProgramOutput(t *testing.T, name string, args []string, tz string) string {
	t.Helper()
	dir := t.TempDir()
	for _, n := range []string{"main.go", "go.mod"} {
		data, err := os.ReadFile(filepath.Join("testdata", name, n))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, n), data, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	bin := filepath.Join(dir, "host.bin")
	build := exec.Command("go", "build", "-o", bin, ".")
	build.Dir = dir
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("host build: %v\n%s", err, out)
	}
	run := exec.Command(bin, args...)
	run.Env = os.Environ()
	if tz != "" {
		run.Env = append(run.Env, "TZ="+tz)
	}
	out, err := run.CombinedOutput()
	if err != nil {
		t.Fatalf("host run: %v\n%s", err, out)
	}
	return string(out)
}

// compareZoneOffsets checks clock, offset, DST, and Local name.
// Abbreviations may differ: the browser path uses Intl short names.
func compareZoneOffsets(host, browser string) error {
	hostLines := strings.Split(strings.TrimSpace(host), "\n")
	browserLines := strings.Split(strings.TrimSpace(browser), "\n")
	if len(hostLines) != len(browserLines) {
		return fmt.Errorf("line count host %d browser %d", len(hostLines), len(browserLines))
	}
	for i := range hostLines {
		if strings.HasPrefix(hostLines[i], "LocalName ") {
			if hostLines[i] != browserLines[i] {
				return fmt.Errorf("line %d: host %q browser %q", i, hostLines[i], browserLines[i])
			}
			continue
		}
		hf := strings.Fields(hostLines[i])
		bf := strings.Fields(browserLines[i])
		// label date time abbr offset dst=...
		if len(hf) < 6 || len(bf) < 6 {
			return fmt.Errorf("line %d: host %q browser %q", i, hostLines[i], browserLines[i])
		}
		if hf[0] != bf[0] || hf[1] != bf[1] || hf[2] != bf[2] || hf[4] != bf[4] || hf[5] != bf[5] {
			return fmt.Errorf("line %d: host %q browser %q", i, hostLines[i], browserLines[i])
		}
	}
	return nil
}

func freePort(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	_, port, err := net.SplitHostPort(ln.Addr().String())
	ln.Close()
	if err != nil {
		t.Fatal(err)
	}
	return port
}

func waitChromeWS(t *testing.T, port string, log *bytes.Buffer) string {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	url := "http://127.0.0.1:" + port + "/json/version"
	for time.Now().Before(deadline) {
		resp, err := http.Get(url)
		if err == nil {
			var info struct {
				WebSocketDebuggerURL string `json:"webSocketDebuggerUrl"`
			}
			err = json.NewDecoder(resp.Body).Decode(&info)
			resp.Body.Close()
			if err == nil && info.WebSocketDebuggerURL != "" {
				return info.WebSocketDebuggerURL
			}
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatalf("chrome debug port %s did not come up\n%s", port, log.String())
	return ""
}

func chromeNavigate(browserWS, page string) error {
	c, err := dialWS(browserWS)
	if err != nil {
		return err
	}
	defer c.close()

	created, err := c.call("Target.createTarget", map[string]any{"url": "about:blank"})
	if err != nil {
		return err
	}
	targetID, _ := created["targetId"].(string)
	if targetID == "" {
		return fmt.Errorf("no targetId in %v", created)
	}
	attached, err := c.call("Target.attachToTarget", map[string]any{"targetId": targetID, "flatten": true})
	if err != nil {
		return err
	}
	sessionID, _ := attached["sessionId"].(string)
	if sessionID == "" {
		return fmt.Errorf("no sessionId in %v", attached)
	}
	if _, err := c.callSession(sessionID, "Page.enable", nil); err != nil {
		return err
	}
	if _, err := c.callSession(sessionID, "Page.navigate", map[string]any{"url": page}); err != nil {
		return err
	}
	// The page posts its own result. Keep the session open briefly so navigation starts.
	time.Sleep(200 * time.Millisecond)
	return nil
}

type wsConn struct {
	conn net.Conn
	r    *bufio.Reader
	mu   sync.Mutex
	next int
}

func dialWS(raw string) (*wsConn, error) {
	raw = strings.TrimPrefix(raw, "ws://")
	host, path, ok := strings.Cut(raw, "/")
	if !ok {
		path = ""
	}
	path = "/" + path
	conn, err := net.DialTimeout("tcp", host, 5*time.Second)
	if err != nil {
		return nil, err
	}
	var keyBytes [16]byte
	if _, err := rand.Read(keyBytes[:]); err != nil {
		conn.Close()
		return nil, err
	}
	key := base64.StdEncoding.EncodeToString(keyBytes[:])
	req := fmt.Sprintf("GET %s HTTP/1.1\r\nHost: %s\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Key: %s\r\nSec-WebSocket-Version: 13\r\n\r\n", path, host, key)
	if _, err := io.WriteString(conn, req); err != nil {
		conn.Close()
		return nil, err
	}
	br := bufio.NewReader(conn)
	status, err := br.ReadString('\n')
	if err != nil {
		conn.Close()
		return nil, err
	}
	if !strings.Contains(status, "101") {
		conn.Close()
		return nil, fmt.Errorf("websocket upgrade: %s", status)
	}
	for {
		line, err := br.ReadString('\n')
		if err != nil {
			conn.Close()
			return nil, err
		}
		if line == "\r\n" {
			break
		}
	}
	sum := sha1.Sum([]byte(key + "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"))
	_ = sum
	return &wsConn{conn: conn, r: br}, nil
}

func (c *wsConn) close() { _ = c.conn.Close() }

func (c *wsConn) call(method string, params map[string]any) (map[string]any, error) {
	return c.callSession("", method, params)
}

func (c *wsConn) callSession(session, method string, params map[string]any) (map[string]any, error) {
	c.mu.Lock()
	c.next++
	id := c.next
	c.mu.Unlock()
	msg := map[string]any{"id": id, "method": method}
	if params != nil {
		msg["params"] = params
	}
	if session != "" {
		msg["sessionId"] = session
	}
	payload, err := json.Marshal(msg)
	if err != nil {
		return nil, err
	}
	if err := c.writeText(payload); err != nil {
		return nil, err
	}
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		_ = c.conn.SetReadDeadline(time.Now().Add(10 * time.Second))
		text, err := c.readText()
		if err != nil {
			return nil, err
		}
		var resp struct {
			ID     int            `json:"id"`
			Result map[string]any `json:"result"`
			Error  map[string]any `json:"error"`
		}
		if err := json.Unmarshal(text, &resp); err != nil {
			continue
		}
		if resp.ID != id {
			continue
		}
		if resp.Error != nil {
			return nil, fmt.Errorf("%s: %v", method, resp.Error)
		}
		if resp.Result == nil {
			resp.Result = map[string]any{}
		}
		return resp.Result, nil
	}
	return nil, fmt.Errorf("%s: timeout", method)
}

func (c *wsConn) writeText(payload []byte) error {
	var hdr []byte
	n := len(payload)
	hdr = append(hdr, 0x81)
	switch {
	case n < 126:
		hdr = append(hdr, 0x80|byte(n))
	case n < 65536:
		hdr = append(hdr, 0x80|126, byte(n>>8), byte(n))
	default:
		hdr = append(hdr, 0x80|127)
		var ext [8]byte
		binary.BigEndian.PutUint64(ext[:], uint64(n))
		hdr = append(hdr, ext[:]...)
	}
	var mask [4]byte
	if _, err := rand.Read(mask[:]); err != nil {
		return err
	}
	hdr = append(hdr, mask[:]...)
	masked := make([]byte, n)
	for i := 0; i < n; i++ {
		masked[i] = payload[i] ^ mask[i%4]
	}
	_, err := c.conn.Write(append(hdr, masked...))
	return err
}

func (c *wsConn) readText() ([]byte, error) {
	for {
		var h [2]byte
		if _, err := io.ReadFull(c.r, h[:]); err != nil {
			return nil, err
		}
		opcode := h[0] & 0x0f
		masked := h[1]&0x80 != 0
		n := int(h[1] & 0x7f)
		if n == 126 {
			var ext [2]byte
			if _, err := io.ReadFull(c.r, ext[:]); err != nil {
				return nil, err
			}
			n = int(binary.BigEndian.Uint16(ext[:]))
		} else if n == 127 {
			var ext [8]byte
			if _, err := io.ReadFull(c.r, ext[:]); err != nil {
				return nil, err
			}
			n = int(binary.BigEndian.Uint64(ext[:]))
		}
		var mask [4]byte
		if masked {
			if _, err := io.ReadFull(c.r, mask[:]); err != nil {
				return nil, err
			}
		}
		payload := make([]byte, n)
		if _, err := io.ReadFull(c.r, payload); err != nil {
			return nil, err
		}
		if masked {
			for i := 0; i < n; i++ {
				payload[i] ^= mask[i%4]
			}
		}
		switch opcode {
		case 0x1:
			return payload, nil
		case 0x8:
			return nil, io.EOF
		case 0x9:
			// ping: ignore; Chrome does not require a pong for this short session
		default:
			// continuation or binary; keep reading
		}
	}
}
