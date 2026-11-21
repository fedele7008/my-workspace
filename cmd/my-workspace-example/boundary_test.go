package main

import (
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"
)

// The tests in this file are host-safe and use only the standard library. They
// pin the example add-on to the public protocol surface, so it can never hide a
// protocol gap by reaching into core internals (T-01-31), and keep the whole
// module's YAML dependency behind its one wrapper (CLAUDE.md).

// yamlModulePrefixes are the import paths no file outside internal/yamlio may
// use: the YAML module the project standardised on, and the archived upstream
// it replaced.
var yamlModulePrefixes = []string{"go.yaml.in/yaml/", "gopkg.in/yaml"}

// moduleRoot finds the directory holding go.mod by walking up from the test's
// working directory, and returns it with the module path.
func moduleRoot(t *testing.T) (root, module string) {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	for {
		data, err := os.ReadFile(filepath.Join(dir, "go.mod"))
		if err == nil {
			for _, line := range strings.Split(string(data), "\n") {
				if rest, ok := strings.CutPrefix(strings.TrimSpace(line), "module "); ok {
					return dir, strings.Trim(strings.TrimSpace(rest), `"`)
				}
			}
			t.Fatalf("%s/go.mod has no module line", dir)
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			t.Fatal("no go.mod found above the test's working directory")
		}
		dir = parent
	}
}

// importsOf returns the import paths of the non-test .go files directly in dir.
func importsOf(t *testing.T, dir string) []string {
	t.Helper()
	ents, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("read %s: %v", dir, err)
	}
	var out []string
	for _, e := range ents {
		name := e.Name()
		if e.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		out = append(out, fileImports(t, filepath.Join(dir, name))...)
	}
	return out
}

// fileImports parses one file in ImportsOnly mode.
func fileImports(t *testing.T, path string) []string {
	t.Helper()
	f, err := parser.ParseFile(token.NewFileSet(), path, nil, parser.ImportsOnly)
	if err != nil {
		t.Fatalf("parse %s: %v", path, err)
	}
	var out []string
	for _, spec := range f.Imports {
		p, err := strconv.Unquote(spec.Path.Value)
		if err != nil {
			t.Fatalf("%s: bad import literal %s", path, spec.Path.Value)
		}
		out = append(out, p)
	}
	return out
}

// TestImportBoundary: the example add-on's transitive in-module import graph is
// exactly pkg/protocol, pkg/addonsdk and internal/yamlio (the leaf YAML codec).
// Any other reached in-module package fails, so internal/yamlio importing
// something else from the module would fail here too. Build constraints are
// ignored, which can only over-approximate the graph, never miss an edge.
func TestImportBoundary(t *testing.T) {
	root, module := moduleRoot(t)
	allowed := map[string]bool{
		"pkg/protocol":    true,
		"pkg/addonsdk":    true,
		"internal/yamlio": true,
	}

	reached := map[string]bool{}
	var walk func(dir string)
	walk = func(dir string) {
		for _, imp := range importsOf(t, dir) {
			rel, ok := strings.CutPrefix(imp, module+"/")
			if !ok || reached[rel] {
				continue
			}
			reached[rel] = true
			walk(filepath.Join(root, filepath.FromSlash(rel)))
		}
	}
	walk(".")

	var got []string
	for rel := range reached {
		got = append(got, rel)
	}
	sort.Strings(got)
	t.Logf("in-module packages reached from cmd/my-workspace-example: %v", got)
	for _, rel := range got {
		if !allowed[rel] {
			t.Errorf("the example add-on reaches in-module package %s; allowed: pkg/protocol, pkg/addonsdk, internal/yamlio", rel)
		}
	}
	if !reached["pkg/addonsdk"] {
		t.Errorf("pkg/addonsdk is not reached: the conformance add-on must go through the public SDK")
	}
}

// TestYAMLOnlyViaYamlio: no Go file of the module outside internal/yamlio,
// test files included, imports the YAML module (CLAUDE.md: one wrapper). It also
// fails when internal/yamlio itself imports nothing from it, so the check can
// never pass on an empty match.
func TestYAMLOnlyViaYamlio(t *testing.T) {
	root, _ := moduleRoot(t)
	wrapper := filepath.Join(root, "internal", "yamlio")
	wrapperImports := false
	scanned := 0

	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if path != root && (strings.HasPrefix(d.Name(), ".") || d.Name() == "testdata") {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") {
			return nil
		}
		scanned++
		inWrapper := path == wrapper || strings.HasPrefix(path, wrapper+string(filepath.Separator))
		for _, imp := range fileImports(t, path) {
			for _, prefix := range yamlModulePrefixes {
				if !strings.HasPrefix(imp, prefix) {
					continue
				}
				if inWrapper {
					wrapperImports = true
				} else {
					rel, _ := filepath.Rel(root, path)
					t.Errorf("%s imports %s; only internal/yamlio may import the YAML module", rel, imp)
				}
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if scanned == 0 {
		t.Fatalf("no .go files found under %s", root)
	}
	if !wrapperImports {
		t.Errorf("internal/yamlio imports no YAML module: the check matched nothing")
	}
	t.Logf("scanned %d Go files", scanned)
}
