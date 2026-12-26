package load

import (
	"fmt"
	"go/build/constraint"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"
)

// pureList discovers the package matching pattern and its transitive imports
// without shelling out to `go list`. It walks the module and GOROOT trees,
// filters files with the wasmgc build constraints, and returns listPackage
// entries in dependency-first order (deps before importers; main last among
// equals is not guaranteed — callers only need an inventory keyed by path).
//
// moduleRoot is the directory containing go.mod for the main package.
// goroot is the materialized wasmgc GOROOT (may be empty if no std imports).
// fsys, when non-nil, is used instead of the OS filesystem (paths are
// slash-separated within fsys). When fsys is nil, dir/pattern/goroot are
// ordinary OS paths.
func pureList(dir, pattern, goroot string, filter FilterConfig, fsys fs.FS) ([]listPackage, error) {
	if pattern == "" {
		pattern = "."
	}
	rootDir, err := resolvePatternDir(dir, pattern, fsys)
	if err != nil {
		return nil, err
	}
	modRoot, modPath, err := findModule(rootDir, fsys)
	if err != nil {
		return nil, err
	}

	type pending struct {
		importPath string
		dir        string
		standard   bool
	}
	seen := map[string]bool{}
	var order []string // import paths in discovery order
	byPath := map[string]*listPackage{}

	var visit func(importPath, pkgDir string, standard bool) error
	visit = func(importPath, pkgDir string, standard bool) error {
		if importPath == "unsafe" || importPath == "C" {
			return nil
		}
		if seen[importPath] {
			return nil
		}
		seen[importPath] = true

		goFiles, pkgName, imports, err := scanPackageDir(pkgDir, filter, fsys)
		if err != nil {
			return fmt.Errorf("load: pure: %s: %w", importPath, err)
		}
		if len(goFiles) == 0 {
			return fmt.Errorf("load: pure: package %q has no Go files in %s", importPath, pkgDir)
		}
		if pkgName == "" {
			return fmt.Errorf("load: pure: package %q: no package clause", importPath)
		}

		// Visit imports first so byPath inventory is usable dependency-first.
		for _, imp := range imports {
			if imp == "unsafe" || imp == "C" {
				continue
			}
			childDir, childStd, err := resolveImport(imp, modRoot, modPath, goroot, fsys)
			if err != nil {
				return err
			}
			if err := visit(imp, childDir, childStd); err != nil {
				return err
			}
		}

		lp := &listPackage{
			Dir:         pkgDir,
			ImportPath:  importPath,
			Name:        pkgName,
			GoFiles:     goFiles,
			Goroot:      standard,
			Standard:    standard,
			preFiltered: true,
		}
		byPath[importPath] = lp
		order = append(order, importPath)
		return nil
	}

	mainPath, err := packageImportPath(rootDir, modRoot, modPath, fsys)
	if err != nil {
		return nil, err
	}
	if err := visit(mainPath, rootDir, false); err != nil {
		return nil, err
	}

	out := make([]listPackage, 0, len(order))
	for _, p := range order {
		out = append(out, *byPath[p])
	}
	return out, nil
}

func resolvePatternDir(dir, pattern string, fsys fs.FS) (string, error) {
	if pattern == "" || pattern == "." {
		if dir == "" {
			if fsys != nil {
				return ".", nil
			}
			wd, err := os.Getwd()
			if err != nil {
				return "", err
			}
			return wd, nil
		}
		return dir, nil
	}
	// Relative local patterns: ./foo or foo
	if strings.HasPrefix(pattern, "./") || strings.HasPrefix(pattern, "../") || !strings.Contains(pattern, ".") {
		// "cmd/wasmgc-go" style relative path (no module path dots in first elem
		// is ambiguous — treat as relative when it exists as a directory).
		cand := pattern
		if strings.HasPrefix(pattern, "./") {
			cand = pattern[2:]
		}
		joined := joinPath(dir, cand, fsys)
		if isDir(joined, fsys) {
			return joined, nil
		}
	}
	// Local path that looks like a relative directory under dir.
	joined := joinPath(dir, pattern, fsys)
	if isDir(joined, fsys) {
		return joined, nil
	}
	return "", fmt.Errorf("load: pure: cannot resolve pattern %q under %s", pattern, dir)
}

func findModule(start string, fsys fs.FS) (modRoot, modPath string, err error) {
	dir := start
	for {
		gomod := joinPath(dir, "go.mod", fsys)
		if fileExists(gomod, fsys) {
			path, err := readModulePath(gomod, fsys)
			if err != nil {
				return "", "", err
			}
			return dir, path, nil
		}
		parent := parentPath(dir, fsys)
		if parent == dir {
			return "", "", fmt.Errorf("load: pure: go.mod not found from %s", start)
		}
		dir = parent
	}
}

func readModulePath(gomod string, fsys fs.FS) (string, error) {
	data, err := readFile(gomod, fsys)
	if err != nil {
		return "", err
	}
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "module ") {
			return strings.TrimSpace(strings.TrimPrefix(line, "module ")), nil
		}
	}
	return "", fmt.Errorf("load: pure: no module line in %s", gomod)
}

func packageImportPath(pkgDir, modRoot, modPath string, fsys fs.FS) (string, error) {
	rel, err := relPath(modRoot, pkgDir, fsys)
	if err != nil {
		return "", err
	}
	if rel == "." || rel == "" {
		return modPath, nil
	}
	return path.Join(modPath, filepath.ToSlash(rel)), nil
}

func resolveImport(importPath, modRoot, modPath, goroot string, fsys fs.FS) (dir string, standard bool, err error) {
	if isStdImportPath(importPath) {
		if goroot == "" {
			return "", true, fmt.Errorf("load: pure: standard package %q required but GOROOT is unset", importPath)
		}
		dir = joinPath(goroot, path.Join("src", importPath), fsys)
		if !isDir(dir, fsys) {
			return "", true, fmt.Errorf("load: pure: package %q not found in GOROOT %s", importPath, goroot)
		}
		return dir, true, nil
	}
	if modPath != "" && (importPath == modPath || strings.HasPrefix(importPath, modPath+"/")) {
		rel := strings.TrimPrefix(importPath, modPath)
		rel = strings.TrimPrefix(rel, "/")
		dir = joinPath(modRoot, rel, fsys)
		if !isDir(dir, fsys) {
			return "", false, fmt.Errorf("load: pure: package %q not found under module root %s", importPath, modRoot)
		}
		return dir, false, nil
	}
	return "", false, fmt.Errorf("load: pure: external module import %q not supported (only std and module %q)", importPath, modPath)
}

// scanPackageDir lists filtered .go files, package name, and unique imports.
func scanPackageDir(pkgDir string, filter FilterConfig, fsys fs.FS) (goFiles []string, pkgName string, imports []string, err error) {
	names, err := readDirNames(pkgDir, fsys)
	if err != nil {
		return nil, "", nil, err
	}
	importSet := map[string]bool{}
	fset := token.NewFileSet()
	for _, name := range names {
		if !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		ok, err := matchGoFileFS(filter, pkgDir, name, fsys)
		if err != nil {
			return nil, "", nil, err
		}
		if !ok {
			continue
		}
		full := joinPath(pkgDir, name, fsys)
		goFiles = append(goFiles, full)
		data, err := readFile(full, fsys)
		if err != nil {
			return nil, "", nil, err
		}
		af, err := parser.ParseFile(fset, full, data, parser.ImportsOnly|parser.ParseComments)
		if err != nil {
			return nil, "", nil, err
		}
		if pkgName == "" {
			pkgName = af.Name.Name
		} else if af.Name.Name != pkgName {
			return nil, "", nil, fmt.Errorf("conflicting package names %q and %q in %s", pkgName, af.Name.Name, pkgDir)
		}
		for _, is := range af.Imports {
			imp, err := strconvUnquote(is.Path.Value)
			if err != nil {
				return nil, "", nil, err
			}
			if !importSet[imp] {
				importSet[imp] = true
				imports = append(imports, imp)
			}
		}
	}
	return goFiles, pkgName, imports, nil
}

func matchGoFileFS(filter FilterConfig, dir, name string, fsys fs.FS) (bool, error) {
	if fsys == nil {
		return filter.MatchGoFile(dir, name)
	}
	// Mirror go/build.Context.MatchFile with FS-backed open: suffix rules +
	// //go:build evaluation via go/build/constraint.
	if !strings.HasSuffix(name, ".go") {
		return false, nil
	}
	// Filename OS/Arch suffixes (same as go/build goodOSArchFile).
	if !goodOSArchFileName(filter.GOOS, filter.GOARCH, name) {
		return false, nil
	}
	full := joinPath(dir, name, fsys)
	data, err := readFile(full, fsys)
	if err != nil {
		return false, err
	}
	// Prefer //go:build; fall back to +build.
	var expr constraint.Expr
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		if !strings.HasPrefix(line, "//") {
			break // past file header
		}
		if constraint.IsGoBuild(line) {
			e, err := constraint.Parse(line)
			if err != nil {
				return false, err
			}
			expr = e
			break
		}
		if constraint.IsPlusBuild(line) && expr == nil {
			e, err := constraint.Parse(line)
			if err != nil {
				return false, err
			}
			expr = e
		}
	}
	if expr == nil {
		return true, nil
	}
	return expr.Eval(filter.tagOK), nil
}

func goodOSArchFileName(goos, goarch, name string) bool {
	// Strip .go
	base := strings.TrimSuffix(name, ".go")
	parts := strings.Split(base, "_")
	if len(parts) < 2 {
		return true
	}
	// Ignore _test already filtered. Check last and second-last for arch/os.
	n := parts[len(parts)-1]
	if knownArch(n) {
		if n != goarch {
			return false
		}
		if len(parts) >= 3 {
			osName := parts[len(parts)-2]
			if knownOS(osName) && osName != goos {
				return false
			}
		}
		return true
	}
	if knownOS(n) {
		return n == goos
	}
	return true
}

func strconvUnquote(s string) (string, error) {
	if len(s) >= 2 && s[0] == '"' && s[len(s)-1] == '"' {
		return s[1 : len(s)-1], nil
	}
	return "", fmt.Errorf("bad import path literal %q", s)
}

// --- path / FS helpers ---

func joinPath(base, elem string, fsys fs.FS) string {
	if fsys != nil {
		if base == "" || base == "." {
			return path.Clean(elem)
		}
		if elem == "" || elem == "." {
			return path.Clean(base)
		}
		return path.Clean(path.Join(base, elem))
	}
	if elem == "" || elem == "." {
		return base
	}
	return filepath.Join(base, elem)
}

func parentPath(p string, fsys fs.FS) string {
	if fsys != nil {
		d := path.Dir(p)
		if d == "" {
			return "."
		}
		return d
	}
	return filepath.Dir(p)
}

func relPath(base, target string, fsys fs.FS) (string, error) {
	if fsys != nil {
		b := path.Clean(base)
		t := path.Clean(target)
		if b == t {
			return ".", nil
		}
		prefix := b + "/"
		if !strings.HasPrefix(t, prefix) {
			return "", fmt.Errorf("load: pure: %s is not under %s", target, base)
		}
		return t[len(prefix):], nil
	}
	return filepath.Rel(base, target)
}

func isDir(p string, fsys fs.FS) bool {
	if fsys != nil {
		fi, err := fs.Stat(fsys, p)
		return err == nil && fi.IsDir()
	}
	fi, err := os.Stat(p)
	return err == nil && fi.IsDir()
}

func fileExists(p string, fsys fs.FS) bool {
	if fsys != nil {
		_, err := fs.Stat(fsys, p)
		return err == nil
	}
	_, err := os.Stat(p)
	return err == nil
}

func readFile(p string, fsys fs.FS) ([]byte, error) {
	if fsys != nil {
		return fs.ReadFile(fsys, p)
	}
	return os.ReadFile(p)
}

func readDirNames(dir string, fsys fs.FS) ([]string, error) {
	if fsys != nil {
		entries, err := fs.ReadDir(fsys, dir)
		if err != nil {
			return nil, err
		}
		var names []string
		for _, e := range entries {
			if !e.IsDir() {
				names = append(names, e.Name())
			}
		}
		return names, nil
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	var names []string
	for _, e := range entries {
		if !e.IsDir() {
			names = append(names, e.Name())
		}
	}
	return names, nil
}
