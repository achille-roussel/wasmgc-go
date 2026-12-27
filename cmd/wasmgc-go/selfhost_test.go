package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// TestSelfhostStage2 is the Stage 1 → Stage 2 Node fixed-point check.
// It is slow (native compile of ./cmd/wasmgc-go, then the wasm compiler
// rebuilds println or the whole driver), so CI leaves it gated.
//
//	WASMGC_SELFHOST=1     scripts/selfhost.sh --quick  (stage1 compiles println)
//	WASMGC_SELFHOST=full  scripts/selfhost.sh          (SHA-256 stage1 == stage2 Node == stage2 Browser)
//	WASMGC_SELFHOST_SMOKE=1  stage1 compiles go/types and println in Node and Chrome
func TestSelfhostStage2(t *testing.T) {
	mode := os.Getenv("WASMGC_SELFHOST")
	if mode == "" {
		t.Skip("set WASMGC_SELFHOST=1 (quick) or WASMGC_SELFHOST=full")
	}
	root, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	script := filepath.Join(root, "scripts", "selfhost.sh")
	args := []string{script}
	if mode != "full" {
		args = append(args, "--quick")
	}
	cmd := exec.Command("bash", args...)
	cmd.Dir = root
	cmd.Env = append(os.Environ(), "PATH="+jspiNodePATH())
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("selfhost: %v\n%s", err, out)
	}
	t.Logf("%s", out)
}
