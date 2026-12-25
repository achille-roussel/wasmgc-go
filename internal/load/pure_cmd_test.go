package load_test

import (
  "os"
  "path/filepath"
  "testing"

  "github.com/achille-roussel/wasmgc-go/internal/load"
)

func TestLoadPureCmdWasmgcGo(t *testing.T) {
  root, err := filepath.Abs("../..")
  if err != nil { t.Fatal(err) }
  // We're in internal/load, module root is ../..
  // Actually when running go test ./internal/load, cwd is internal/load
  // Find module root
  dir := root
  for {
    if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil { break }
    parent := filepath.Dir(dir)
    if parent == dir { t.Fatal("no go.mod"); return }
    dir = parent
  }
  goroot := os.Getenv("HOME") + "/.cache/wasmgc-go/goroot-go1.27.4"
  if _, err := os.Stat(goroot); err != nil {
    t.Skip("no materialized GOROOT")
  }
  prog, err := load.Load(load.Config{
    Dir: dir,
    Pattern: "./cmd/wasmgc-go",
    GOROOT: goroot,
    Pure: true,
  })
  if err != nil {
    t.Fatal(err)
  }
  if prog.Main == nil || prog.Main.Name != "main" {
    t.Fatalf("main: %+v", prog.Main)
  }
  t.Logf("pkgs=%d main=%s files=%d", len(prog.Packages), prog.Main.PkgPath, len(prog.Main.GoFiles))
  want := map[string]bool{"go/types": false, "crypto/sha256": false, "crypto/internal/fips140": false}
  for _, p := range prog.Packages {
    if _, ok := want[p.PkgPath]; ok {
      want[p.PkgPath] = true
    }
  }
  for path, found := range want {
    if !found {
      t.Errorf("missing dep %s", path)
    }
  }
}
