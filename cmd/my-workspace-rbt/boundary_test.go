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

// The rbt add-on may use the public protocol surface, the leaf helper packages
// and its own implementation, and nothing else of the module: it must not reach
// core internals or other add-ons' files (ADDON-05 spirit). In particular it must
// not import internal/repoaddon: the repo add-on's data is reached only through
// the core's repo.resolve query.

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
// A directory that does not exist yet (a leaf package a later plan adds) has no
// imports.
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

// TestRbtImportBoundary: the transitive in-module import graph of the rbt
// add-on is a subset of pkg/protocol, pkg/addonsdk, internal/yamlio,
// internal/fsutil, internal/formrun, internal/matcher, internal/shellarg,
// internal/backup, internal/table (the table writer shared with the repo add-on)
// and internal/rbtaddon. The two leaf packages that do not exist
// yet (internal/shellarg, internal/backup) are listed now, so no later plan edits
// this test. internal/repoaddon is not allowed. Build constraints are ignored,
// which can only over-approximate the graph.
func TestRbtImportBoundary(t *testing.T) {
	root, module := moduleRoot(t)
	allowed := map[string]bool{
		"pkg/protocol":      true,
		"pkg/addonsdk":      true,
		"internal/yamlio":   true,
		"internal/formrun":  true,
		"internal/fsutil":   true,
		"internal/matcher":  true,
		"internal/shellarg": true,
		"internal/backup":   true,
		"internal/table":    true,
		"internal/rbtaddon": true,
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
	t.Logf("in-module packages reached from cmd/my-workspace-rbt: %v", got)
	for _, rel := range got {
		if !allowed[rel] {
			t.Errorf("the rbt add-on reaches in-module package %s; allowed: pkg/protocol, pkg/addonsdk, internal/yamlio, internal/fsutil, internal/formrun, internal/matcher, internal/shellarg, internal/backup, internal/table, internal/rbtaddon", rel)
		}
	}
	for _, must := range []string{"pkg/addonsdk", "internal/rbtaddon"} {
		if !reached[must] {
			t.Errorf("%s is not reached: the add-on must be built on the SDK and its implementation package", must)
		}
	}
}
