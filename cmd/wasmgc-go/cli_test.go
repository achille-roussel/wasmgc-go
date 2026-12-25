package main

import (
	"bytes"
	"flag"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

var (
	cliExeOnce sync.Once
	cliExePath string
	cliExeErr  error
)

func cliExe(t *testing.T) string {
	t.Helper()
	cliExeOnce.Do(func() {
		dir, err := os.MkdirTemp("", "wasmgc-cli-*")
		if err != nil {
			cliExeErr = err
			return
		}
		cliExePath = filepath.Join(dir, "wasmgc-go")
		cmd := exec.Command("go", "build", "-o", cliExePath, ".")
		cmd.Dir = "."
		out, err := cmd.CombinedOutput()
		if err != nil {
			cliExeErr = err
			cliExePath = string(out)
		}
	})
	if cliExeErr != nil {
		t.Fatalf("go build driver: %v\n%s", cliExeErr, cliExePath)
	}
	return cliExePath
}

func runCLI(t *testing.T, args ...string) (stdout, stderr string, code int) {
	t.Helper()
	cmd := exec.Command(cliExe(t), args...)
	cmd.Dir = "."
	var outBuf, errBuf bytes.Buffer
	cmd.Stdout = &outBuf
	cmd.Stderr = &errBuf
	err := cmd.Run()
	if err == nil {
		return outBuf.String(), errBuf.String(), 0
	}
	if ee, ok := err.(*exec.ExitError); ok {
		return outBuf.String(), errBuf.String(), ee.ExitCode()
	}
	t.Fatalf("run %v: %v\nstdout=%s\nstderr=%s", args, err, outBuf.String(), errBuf.String())
	return "", "", -1
}

func TestCLIHelpRoot(t *testing.T) {
	for _, args := range [][]string{{"help"}, {"-h"}, {"--help"}} {
		stdout, stderr, code := runCLI(t, args...)
		if code != 0 {
			t.Fatalf("%v: exit %d stderr=%q", args, code, stderr)
		}
		combined := stdout + stderr
		for _, want := range []string{"build", "run", "test", "dump-ir", "version", "std", "JSPI"} {
			if !strings.Contains(combined, want) {
				t.Fatalf("%v: help missing %q\n%s", args, want, combined)
			}
		}
	}
}

func TestCLIHelpSubcommands(t *testing.T) {
	cases := []struct {
		args []string
		want []string
	}{
		{[]string{"help", "build"}, []string{"-target", "node|browser", "Examples:"}},
		{[]string{"help", "run"}, []string{"JSPI", "--", "Examples:"}},
		{[]string{"help", "test"}, []string{"-run", "encoding/json", "packages"}},
		{[]string{"help", "dump-ir"}, []string{"IR", "-o"}},
		{[]string{"help", "version"}, []string{"stdlib pin"}},
		{[]string{"help", "std"}, []string{"gaps", "materialize", "check"}},
		{[]string{"help", "std", "gaps"}, []string{"-goos", "stdlib-gaps"}},
		{[]string{"build", "-h"}, []string{"-target", "Examples:"}},
		{[]string{"run", "-h"}, []string{"JSPI"}},
		{[]string{"std", "gaps", "-h"}, []string{"-goarch"}},
	}
	for _, tc := range cases {
		stdout, stderr, code := runCLI(t, tc.args...)
		if code != 0 {
			t.Fatalf("%v: exit %d stderr=%q", tc.args, code, stderr)
		}
		combined := stdout + stderr
		for _, want := range tc.want {
			if !strings.Contains(combined, want) {
				t.Fatalf("%v: missing %q\n%s", tc.args, want, combined)
			}
		}
	}
}

func TestCLIUnknownCommand(t *testing.T) {
	_, stderr, code := runCLI(t, "nosuch")
	if code != 2 {
		t.Fatalf("exit %d, want 2; stderr=%q", code, stderr)
	}
	if !strings.Contains(stderr, `unknown command "nosuch"`) {
		t.Fatalf("stderr=%q", stderr)
	}
	if !strings.Contains(stderr, "wasmgc-go help") {
		t.Fatalf("stderr should point at help: %q", stderr)
	}
}

func TestCLIHelpUnknownCommand(t *testing.T) {
	_, stderr, code := runCLI(t, "help", "nosuch")
	if code != 2 {
		t.Fatalf("exit %d, want 2; stderr=%q", code, stderr)
	}
	if !strings.Contains(stderr, `unknown command "nosuch"`) {
		t.Fatalf("stderr=%q", stderr)
	}
}

func TestCLINoArgs(t *testing.T) {
	cmd := exec.Command(cliExe(t))
	cmd.Dir = "."
	var errBuf bytes.Buffer
	cmd.Stderr = &errBuf
	err := cmd.Run()
	ee, ok := err.(*exec.ExitError)
	if !ok || ee.ExitCode() != 2 {
		t.Fatalf("exit=%v err=%v stderr=%q", err, ee, errBuf.String())
	}
	if !strings.Contains(errBuf.String(), "Usage:") && !strings.Contains(errBuf.String(), "Commands:") {
		t.Fatalf("stderr=%q", errBuf.String())
	}
}

func TestCLIBadTarget(t *testing.T) {
	_, stderr, code := runCLI(t, "build", "-target=wasm", ".")
	if code != 2 {
		t.Fatalf("exit %d, want 2; stderr=%q", code, stderr)
	}
	if !strings.Contains(stderr, `unknown -target "wasm"`) {
		t.Fatalf("stderr=%q", stderr)
	}
	if !strings.Contains(stderr, "node or browser") {
		t.Fatalf("stderr=%q", stderr)
	}
}

func TestCLIBadOpt(t *testing.T) {
	_, stderr, code := runCLI(t, "build", "-opt=full", ".")
	if code != 2 {
		t.Fatalf("exit %d, want 2; stderr=%q", code, stderr)
	}
	if !strings.Contains(stderr, `unknown -opt "full"`) {
		t.Fatalf("stderr=%q", stderr)
	}
}

func TestCLIOptMissingBinary(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"main.go", "go.mod"} {
		data, err := os.ReadFile(filepath.Join("testdata", "empty_main", name))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, name), data, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	missing := filepath.Join(t.TempDir(), "no-wasm-opt")
	cmd := exec.Command(cliExe(t), "build", "-opt=z", "-wasm-opt="+missing, "-skip-stdlib", "-o", "out.wasm", ".")
	cmd.Dir = dir
	var errBuf bytes.Buffer
	cmd.Stderr = &errBuf
	err := cmd.Run()
	ee, ok := err.(*exec.ExitError)
	if !ok || ee.ExitCode() != 1 {
		t.Fatalf("exit=%v err=%v stderr=%q", err, ee, errBuf.String())
	}
	if !strings.Contains(errBuf.String(), "wasm-opt") {
		t.Fatalf("stderr=%q", errBuf.String())
	}
}

func TestCLIHelpBuildOpt(t *testing.T) {
	stdout, stderr, code := runCLI(t, "help", "build")
	if code != 0 {
		t.Fatalf("exit %d stderr=%q", code, stderr)
	}
	combined := stdout + stderr
	for _, want := range []string{"-opt", "none|auto|s|z", "wasm-opt", "~35%"} {
		if !strings.Contains(combined, want) {
			t.Fatalf("help build missing %q\n%s", want, combined)
		}
	}
}

func TestCLIMissingPackagePath(t *testing.T) {
	_, stderr, code := runCLI(t, "build", "/no/such/wasmgc/package")
	if code != 1 {
		t.Fatalf("exit %d, want 1; stderr=%q", code, stderr)
	}
	if !strings.Contains(stderr, "wasmgc-go build:") {
		t.Fatalf("stderr=%q", stderr)
	}
	if !strings.Contains(stderr, "not found") && !strings.Contains(stderr, "no such file") && !strings.Contains(stderr, "directory not found") {
		t.Fatalf("stderr=%q", stderr)
	}
}

func TestCLINoGoFilesHint(t *testing.T) {
	dir := t.TempDir()
	_, stderr, code := runCLI(t, "build", dir)
	if code != 1 {
		t.Fatalf("exit %d, want 1; stderr=%q", code, stderr)
	}
	if !strings.Contains(stderr, "no Go files") {
		t.Fatalf("stderr=%q", stderr)
	}
	if !strings.Contains(stderr, "Hint:") {
		t.Fatalf("expected actionable hint, stderr=%q", stderr)
	}
}

func TestCLITestMissingPackage(t *testing.T) {
	_, stderr, code := runCLI(t, "test")
	if code != 2 {
		t.Fatalf("exit %d, want 2; stderr=%q", code, stderr)
	}
	if !strings.Contains(stderr, "missing package") {
		t.Fatalf("stderr=%q", stderr)
	}
}

func TestCLIVersionInfo(t *testing.T) {
	stdout, stderr, code := runCLI(t, "version")
	if code != 0 {
		t.Fatalf("exit %d stderr=%q", code, stderr)
	}
	for _, want := range []string{"wasmgc-go", "go version", "stdlib pin", "module "} {
		if !strings.Contains(stdout, want) {
			t.Fatalf("version missing %q\n%s", want, stdout)
		}
	}
}

func TestCLIStdUnknownSubcommand(t *testing.T) {
	_, stderr, code := runCLI(t, "std", "nosuch")
	if code != 2 {
		t.Fatalf("exit %d, want 2; stderr=%q", code, stderr)
	}
	if !strings.Contains(stderr, `unknown subcommand "nosuch"`) {
		t.Fatalf("stderr=%q", stderr)
	}
}

func TestCLIValidateTargetUnit(t *testing.T) {
	if err := validateTarget("node"); err != nil {
		t.Fatal(err)
	}
	if err := validateTarget("browser"); err != nil {
		t.Fatal(err)
	}
	err := validateTarget("wasm")
	if err == nil {
		t.Fatal("want error")
	}
	if !strings.Contains(err.Error(), `unknown -target "wasm"`) {
		t.Fatalf("%v", err)
	}
}

func TestCLIFormatCompileError(t *testing.T) {
	msg := formatCompileError("build", errString("load: .: no Go files in /tmp"))
	if !strings.Contains(msg, "Hint:") || !strings.Contains(msg, "wasmgc-go build:") {
		t.Fatalf("%s", msg)
	}
	if !strings.Contains(msg, "cd into it and pass '.'") {
		t.Fatalf("hint should describe nested-module cwd, got: %s", msg)
	}
	msg = formatCompileError("run", errString("load: ./x: directory not found"))
	if !strings.Contains(msg, "not found") || !strings.Contains(msg, "Hint:") {
		t.Fatalf("%s", msg)
	}
}

func TestCLIParseFlagsHelp(t *testing.T) {
	var buf bytes.Buffer
	fs := flag.NewFlagSet("t", flag.ContinueOnError)
	fs.SetOutput(&buf)
	fs.Usage = func() { buf.WriteString("custom-help\n") }
	code := parseFlags(fs, []string{"-h"})
	if code != 0 {
		t.Fatalf("code=%d", code)
	}
	if !strings.Contains(buf.String(), "custom-help") {
		t.Fatalf("%q", buf.String())
	}
}

type errString string

func (e errString) Error() string { return string(e) }
