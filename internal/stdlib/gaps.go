package stdlib

import (
	"fmt"
	"go/ast"
	"go/build"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// GapReport is the missing exported API of rewrite packages versus upstream.
type GapReport struct {
	GOOS   string
	GOARCH string
	Rows   []GapRow
}

// GapRow is one rewrite package.
type GapRow struct {
	Path     string
	Missing  []string
	Upstream int
	Ours     int
}

// Gaps compares rewrite packages with the pinned upstream tree.
// goos/goarch select the upstream file set. The default audit uses js/wasm,
// which is the API a browser or Node wasm program can expect from upstream.
// Pass linux/amd64 to reproduce the old host listing, including syscall tables.
func Gaps(p Paths, goos, goarch string) (*GapReport, error) {
	pin, err := LoadPIN(p.PIN)
	if err != nil {
		return nil, err
	}
	man, err := LoadManifest(p.Manifest)
	if err != nil {
		return nil, err
	}
	srcRoot, err := ensureUpstreamSrc(p, pin)
	if err != nil {
		return nil, err
	}
	var paths []string
	for path, entry := range man.Packages {
		if entry.Tier == TierRewrite {
			paths = append(paths, path)
		}
	}
	sort.Strings(paths)

	rep := &GapReport{GOOS: goos, GOARCH: goarch}
	for _, path := range paths {
		oursDir := filepath.Join(p.Rewrite, filepath.FromSlash(path))
		upDir := filepath.Join(srcRoot, "src", filepath.FromSlash(path))
		ours, err := exportedInDir(oursDir, "", "")
		if err != nil && !os.IsNotExist(err) {
			return nil, fmt.Errorf("stdlib: gaps %s: %w", path, err)
		}
		upstream, err := exportedInDir(upDir, goos, goarch)
		if err != nil && !os.IsNotExist(err) {
			return nil, fmt.Errorf("stdlib: gaps upstream %s: %w", path, err)
		}
		var missing []string
		for name := range upstream {
			if !ours[name] {
				missing = append(missing, name)
			}
		}
		sort.Strings(missing)
		rep.Rows = append(rep.Rows, GapRow{
			Path:     path,
			Missing:  missing,
			Upstream: len(upstream),
			Ours:     len(ours),
		})
	}
	return rep, nil
}

// FormatGaps renders a report in the stdlib-gaps missing-API style.
func FormatGaps(rep *GapReport) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Missing exported API versus go1.27.4 %s/%s\n\n", rep.GOOS, rep.GOARCH)
	fmt.Fprintf(&b, "Counts are exported funcs, types, consts, and vars in non-test files. Methods are not listed separately.\n")
	fmt.Fprintf(&b, "Regenerate with: wasmgc-go std gaps -goos %s -goarch %s\n", rep.GOOS, rep.GOARCH)
	for _, row := range rep.Rows {
		fmt.Fprintf(&b, "\n### %s missing %d / upstream %d / ours %d\n\n", row.Path, len(row.Missing), row.Upstream, row.Ours)
		if len(row.Missing) == 0 {
			fmt.Fprintf(&b, "None.\n")
			continue
		}
		fmt.Fprintf(&b, "%d missing:\n\n", len(row.Missing))
		for _, name := range row.Missing {
			fmt.Fprintf(&b, "- `%s`\n", name)
		}
	}
	return b.String()
}

func exportedInDir(dir, goos, goarch string) (map[string]bool, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	ctxt := build.Default
	if goos != "" {
		ctxt.GOOS = goos
		ctxt.GOARCH = goarch
		ctxt.CgoEnabled = false
	}
	out := map[string]bool{}
	fset := token.NewFileSet()
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		if goos != "" {
			ok, err := ctxt.MatchFile(dir, name)
			if err != nil || !ok {
				continue
			}
		}
		f, err := parser.ParseFile(fset, filepath.Join(dir, name), nil, 0)
		if err != nil {
			return nil, err
		}
		collectExported(f, out)
	}
	return out, nil
}

func collectExported(f *ast.File, out map[string]bool) {
	for _, decl := range f.Decls {
		switch d := decl.(type) {
		case *ast.FuncDecl:
			if d.Recv != nil || d.Name == nil || !d.Name.IsExported() {
				continue
			}
			out["func "+d.Name.Name] = true
		case *ast.GenDecl:
			kind := "var"
			switch d.Tok {
			case token.CONST:
				kind = "const"
			case token.TYPE:
				kind = "type"
			case token.VAR:
				kind = "var"
			default:
				continue
			}
			for _, spec := range d.Specs {
				switch s := spec.(type) {
				case *ast.TypeSpec:
					if s.Name.IsExported() {
						out["type "+s.Name.Name] = true
					}
				case *ast.ValueSpec:
					for _, n := range s.Names {
						if n.IsExported() {
							out[kind+" "+n.Name] = true
						}
					}
				}
			}
		}
	}
}
