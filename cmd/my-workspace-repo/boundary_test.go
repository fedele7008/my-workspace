package main

import (
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"
)

// The repo add-on may use the public protocol surface, the leaf helper packages
// and its own implementation, and nothing else of the module: it must not reach
// core internals or other add-ons' files (ADDON-05 spirit).

// moduleRoot finds the directory holding go.mod and returns it with the module
// path.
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
// A directory that does not exist yet (internal/matcher before Plan 02-03) has
// no imports.
func importsOf(t *testing.T, dir string) []string {
	t.Helper()
	ents, err := os.ReadDir(dir)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		t.Fatalf("read %s: %v", dir, err)
	}
	var out []string
	for _, e := range ents {
		name := e.Name()
		if e.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(token.NewFileSet(), filepath.Join(dir, name), nil, parser.ImportsOnly)
		if err != nil {
			t.Fatalf("parse %s: %v", filepath.Join(dir, name), err)
		}
		for _, spec := range f.Imports {
			p, err := strconv.Unquote(spec.Path.Value)
			if err != nil {
				t.Fatalf("%s: bad import literal %s", name, spec.Path.Value)
			}
			out = append(out, p)
		}
	}
	return out
}

// TestRepoImportBoundary: the transitive in-module import graph of the repo
// add-on is a subset of pkg/protocol, pkg/addonsdk, internal/yamlio,
// internal/fsutil, internal/formrun (the shared editor launcher, stdlib only),
// internal/matcher, internal/shellarg (the shared shell-word quoter), internal/table
// (the table writer shared with the rbt add-on) and internal/repoaddon. internal/matcher arrives in Plan
// 02-03; listing it now means no later plan edits this test.
// Build constraints are ignored, which can only over-approximate the graph.
func TestRepoImportBoundary(t *testing.T) {
	root, module := moduleRoot(t)
	allowed := map[string]bool{
		"pkg/protocol":       true,
		"pkg/addonsdk":       true,
		"internal/yamlio":    true,
		"internal/formrun":   true,
		"internal/fsutil":    true,
		"internal/matcher":   true,
		"internal/repoaddon": true,
		"internal/shellarg":  true,
		"internal/table":     true,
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
	t.Logf("in-module packages reached from cmd/my-workspace-repo: %v", got)
	for _, rel := range got {
		if !allowed[rel] {
			t.Errorf("the repo add-on reaches in-module package %s; allowed: pkg/protocol, pkg/addonsdk, internal/yamlio, internal/fsutil, internal/formrun, internal/matcher, internal/shellarg, internal/table, internal/repoaddon", rel)
		}
	}
	for _, must := range []string{"pkg/addonsdk", "internal/repoaddon"} {
		if !reached[must] {
			t.Errorf("%s is not reached: the add-on must be built on the SDK and its implementation package", must)
		}
	}
}
