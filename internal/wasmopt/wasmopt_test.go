package wasmopt_test

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/achille-roussel/wasmgc-go/internal/wasm"
	"github.com/achille-roussel/wasmgc-go/internal/wasmopt"
)

func TestParseLevel(t *testing.T) {
	cases := []struct {
		in   string
		want wasmopt.Level
		err  bool
	}{
		{"none", wasmopt.None, false},
		{"", wasmopt.None, false},
		{"auto", wasmopt.Auto, false},
		{"s", wasmopt.S, false},
		{"z", wasmopt.Z, false},
		{"Z", wasmopt.Z, false},
		{"Oz", wasmopt.None, true},
		{"2", wasmopt.None, true},
		{"full", wasmopt.None, true},
	}
	for _, tc := range cases {
		got, err := wasmopt.ParseLevel(tc.in)
		if tc.err {
			if err == nil {
				t.Fatalf("ParseLevel(%q): want error", tc.in)
			}
			continue
		}
		if err != nil {
			t.Fatalf("ParseLevel(%q): %v", tc.in, err)
		}
		if got != tc.want {
			t.Fatalf("ParseLevel(%q)=%q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestOptimizeNonePassthrough(t *testing.T) {
	in := []byte{0x00, 0x61, 0x73, 0x6d, 0x01, 0x00, 0x00, 0x00}
	out, outMap, err := wasmopt.Optimize(in, wasmopt.Options{Level: wasmopt.None})
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(in, out) {
		t.Fatal("none should return input unchanged")
	}
	if outMap != nil {
		t.Fatal("none without SourceMap should return nil map")
	}
}

func TestOptimizeAutoMissingBinary(t *testing.T) {
	in := []byte{0x00, 0x61, 0x73, 0x6d, 0x01, 0x00, 0x00, 0x00}
	t.Setenv("WASM_OPT", "")
	out, _, err := wasmopt.Optimize(in, wasmopt.Options{
		Level:   wasmopt.Auto,
		BinPath: filepath.Join(t.TempDir(), "no-such-wasm-opt"),
	})
	if err != nil {
		t.Fatalf("auto should skip cleanly: %v", err)
	}
	if !bytes.Equal(in, out) {
		t.Fatal("auto missing binary should return input")
	}
}

func TestOptimizeRequiredMissingBinary(t *testing.T) {
	in := []byte{0x00, 0x61, 0x73, 0x6d}
	for _, level := range []wasmopt.Level{wasmopt.Z, wasmopt.S} {
		_, _, err := wasmopt.Optimize(in, wasmopt.Options{
			Level:   level,
			BinPath: filepath.Join(t.TempDir(), "missing"),
		})
		if err == nil {
			t.Fatalf("%s: want error when binary missing", level)
		}
		if !strings.Contains(err.Error(), "wasm-opt") {
			t.Fatalf("%s: %v", level, err)
		}
		if !strings.Contains(err.Error(), "Binaryen") && !strings.Contains(err.Error(), "-opt=none") {
			t.Fatalf("%s: want install hint, got %v", level, err)
		}
	}
}

func TestArgsForTestFeatureFlags(t *testing.T) {
	args := wasmopt.ArgsForTest("in.wasm", "out.wasm", wasmopt.Options{Level: wasmopt.Z})
	joined := strings.Join(args, " ")
	for _, want := range []string{
		"--enable-gc",
		"--enable-exception-handling",
		"--enable-reference-types",
		"--enable-multivalue",
		"--enable-bulk-memory",
		"--enable-sign-ext",
		"--enable-nontrapping-float-to-int",
		"--gufa-optimizing",
		"-Oz",
		"in.wasm",
		"-o",
		"out.wasm",
	} {
		if !strings.Contains(joined, want) {
			t.Fatalf("args missing %q: %v", want, args)
		}
	}
	if strings.Contains(joined, "--debuginfo") {
		t.Fatalf("debuginfo should be off by default: %v", args)
	}
	// z/auto: GUFA before -Oz; s must stay -Os-only (no GUFA).
	gufaIdx, ozIdx := -1, -1
	for i, a := range args {
		switch a {
		case "--gufa-optimizing":
			gufaIdx = i
		case "-Oz":
			ozIdx = i
		}
	}
	if gufaIdx < 0 || ozIdx < 0 || gufaIdx > ozIdx {
		t.Fatalf("want --gufa-optimizing before -Oz: %v", args)
	}

	args = wasmopt.ArgsForTest("in.wasm", "out.wasm", wasmopt.Options{Level: wasmopt.Auto})
	joined = strings.Join(args, " ")
	if !strings.Contains(joined, "--gufa-optimizing") || !strings.Contains(joined, "-Oz") {
		t.Fatalf("auto should match z: %v", args)
	}

	args = wasmopt.ArgsForTest("in.wasm", "out.wasm", wasmopt.Options{Level: wasmopt.S, KeepDebug: true})
	joined = strings.Join(args, " ")
	if !strings.Contains(joined, "-Os") || !strings.Contains(joined, "--debuginfo") {
		t.Fatalf("want -Os --debuginfo: %v", args)
	}
	if strings.Contains(joined, "--gufa-optimizing") {
		t.Fatalf("s must not use --gufa-optimizing: %v", args)
	}

	args = wasmopt.ArgsForTest("in.wasm", "out.wasm", wasmopt.Options{
		Level:     wasmopt.Z,
		SourceMap: []byte(`{"version":3}`),
	})
	joined = strings.Join(args, " ")
	if !strings.Contains(joined, "-ism") || !strings.Contains(joined, "-osm") {
		t.Fatalf("want -ism/-osm when SourceMap is set: %v", args)
	}
	if !strings.Contains(joined, "in.map") || !strings.Contains(joined, "out.map") {
		t.Fatalf("want in.map/out.map paths: %v", args)
	}

	args = wasmopt.ArgsForTest("in.wasm", "out.wasm", wasmopt.Options{Level: wasmopt.Z})
	joined = strings.Join(args, " ")
	if strings.Contains(joined, "-ism") || strings.Contains(joined, "-osm") {
		t.Fatalf("source map flags should be off by default: %v", args)
	}
}

func TestOptimizeMockBinary(t *testing.T) {
	dir := t.TempDir()
	mock := filepath.Join(dir, "wasm-opt")
	if runtime.GOOS == "windows" {
		t.Skip("shell mock")
	}
	// Mock copies input → output and writes argv to a log file.
	logPath := filepath.Join(dir, "argv.log")
	script := "#!/bin/sh\n" +
		"printf '%s\\n' \"$@\" > " + logPath + "\n" +
		"in=\"\"; out=\"\"; ism=\"\"; osm=\"\"\n" +
		"while [ $# -gt 0 ]; do\n" +
		"  if [ \"$1\" = \"-o\" ]; then out=$2; shift 2; continue; fi\n" +
		"  if [ \"$1\" = \"-ism\" ]; then ism=$2; shift 2; continue; fi\n" +
		"  if [ \"$1\" = \"-osm\" ]; then osm=$2; shift 2; continue; fi\n" +
		"  case \"$1\" in\n" +
		"    *.wasm) in=$1 ;;\n" +
		"  esac\n" +
		"  shift\n" +
		"done\n" +
		"cp \"$in\" \"$out\"\n" +
		"if [ -n \"$osm\" ] && [ -n \"$ism\" ]; then cp \"$ism\" \"$osm\"; fi\n"
	if err := os.WriteFile(mock, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}

	m := wasm.EmptyRunModule()
	in, err := m.Encode()
	if err != nil {
		t.Fatal(err)
	}
	out, _, err := wasmopt.Optimize(in, wasmopt.Options{
		Level:   wasmopt.Z,
		BinPath: mock,
	})
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(in, out) {
		t.Fatalf("mock should copy bytes; got %d want %d", len(out), len(in))
	}
	log, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatal(err)
	}
	argv := string(log)
	for _, want := range []string{"--enable-gc", "--enable-exception-handling", "--gufa-optimizing", "-Oz"} {
		if !strings.Contains(argv, want) {
			t.Fatalf("mock argv missing %q:\n%s", want, argv)
		}
	}
	if strings.Contains(argv, "--debuginfo") {
		t.Fatalf("unexpected --debuginfo:\n%s", argv)
	}
	lines := strings.Split(strings.TrimSpace(argv), "\n")
	gufaIdx, ozIdx := -1, -1
	for i, a := range lines {
		switch a {
		case "--gufa-optimizing":
			gufaIdx = i
		case "-Oz":
			ozIdx = i
		}
	}
	if gufaIdx < 0 || ozIdx < 0 || gufaIdx > ozIdx {
		t.Fatalf("want --gufa-optimizing before -Oz:\n%s", argv)
	}

	_, _, err = wasmopt.Optimize(in, wasmopt.Options{
		Level:     wasmopt.S,
		BinPath:   mock,
		KeepDebug: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	log, _ = os.ReadFile(logPath)
	argv = string(log)
	if !strings.Contains(argv, "-Os") || !strings.Contains(argv, "--debuginfo") {
		t.Fatalf("want -Os --debuginfo:\n%s", argv)
	}
	if strings.Contains(argv, "--gufa-optimizing") {
		t.Fatalf("s must not use --gufa-optimizing:\n%s", argv)
	}

	smap := []byte(`{"version":3,"sources":["main.run\u001emain.go"],"names":[],"mappings":""}`)
	_, outMap, err := wasmopt.Optimize(in, wasmopt.Options{
		Level:     wasmopt.Z,
		BinPath:   mock,
		SourceMap: smap,
	})
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(outMap, smap) {
		t.Fatalf("mock should copy source map; got %q", outMap)
	}
	log, _ = os.ReadFile(logPath)
	argv = string(log)
	if !strings.Contains(argv, "-ism") || !strings.Contains(argv, "-osm") {
		t.Fatalf("want -ism/-osm in mock argv:\n%s", argv)
	}
}

func TestOptimizeIntegration(t *testing.T) {
	if _, err := exec.LookPath("wasm-opt"); err != nil {
		t.Skip("wasm-opt not on PATH")
	}
	m := wasm.EmptyRunModule()
	in, err := m.Encode()
	if err != nil {
		t.Fatal(err)
	}
	out, _, err := wasmopt.Optimize(in, wasmopt.Options{Level: wasmopt.Z})
	if err != nil {
		t.Fatal(err)
	}
	if len(out) < 8 || string(out[:4]) != "\x00asm" {
		t.Fatalf("not a Wasm binary: %d bytes", len(out))
	}
	// Empty module should still validate after -Oz.
	path := filepath.Join(t.TempDir(), "opt.wasm")
	if err := os.WriteFile(path, out, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := exec.LookPath("wasm-tools"); err == nil {
		cmd := exec.Command("wasm-tools", "validate", "--features=all", path)
		if o, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("validate: %v\n%s", err, o)
		}
	}
}
