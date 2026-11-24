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

	"my-workspace/pkg/addonsdk"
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

// capture runs fn with os.Stdout and os.Stderr redirected into files and returns
// what it wrote to each.
func capture(t *testing.T, fn func() int) (rc int, stdout, stderr string) {
	t.Helper()
	dir := t.TempDir()
	outF, err := os.Create(filepath.Join(dir, "out"))
	if err != nil {
		t.Fatal(err)
	}
	errF, err := os.Create(filepath.Join(dir, "err"))
	if err != nil {
		t.Fatal(err)
	}
	oldOut, oldErr := os.Stdout, os.Stderr
	os.Stdout, os.Stderr = outF, errF
	defer func() { os.Stdout, os.Stderr = oldOut, oldErr }()
	rc = fn()
	_ = outF.Close()
	_ = errF.Close()
	o, _ := os.ReadFile(filepath.Join(dir, "out"))
	e, _ := os.ReadFile(filepath.Join(dir, "err"))
	return rc, string(o), string(e)
}

// TestHelpAndUsageErrors (D-01, D-02, D-04, D-10): the verb overview and every
// verb's help come out under the user's name for the command with exit 0 and
// nothing on stderr; a wrong verb, flag or argument count is the three-line usage
// error with exit 2 (it was exit 1 before the SDK helpers).
func TestHelpAndUsageErrors(t *testing.T) {
	t.Setenv("MW_COMMAND_NAMES", `{"go":"jmp"}`)
	ctx := addonsdk.FromEnv()
	call := func(args ...string) (int, string, string) {
		return capture(t, func() int { return run(ctx, "go", args) })
	}

	for _, ask := range [][]string{{"-h"}, {"--help"}, {"help"}} {
		rc, out, errOut := call(ask...)
		if rc != 0 || errOut != "" || !strings.HasPrefix(out, "usage: jmp <verb>") {
			t.Errorf("%v: rc = %d, stdout %q, stderr %q", ask, rc, out, errOut)
		}
		for _, v := range verbs {
			if !strings.Contains(out, "jmp "+v.name) {
				t.Errorf("%v: the overview does not list %q:\n%s", ask, v.name, out)
			}
		}
	}
	for _, v := range verbs {
		for _, ask := range []string{"-h", "--help", "help"} {
			rc, out, errOut := call(v.name, ask)
			want := "usage: jmp " + v.spec().Usage
			if rc != 0 || errOut != "" || !strings.HasPrefix(out, want+"\n") {
				t.Errorf("%s %s: rc = %d, stdout %q (want it to start with %q), stderr %q", v.name, ask, rc, out, want, errOut)
			}
		}
	}

	for _, tc := range []struct {
		args []string
		help string
	}{
		{nil, "jmp -h"},
		{[]string{"nope"}, "jmp -h"},
		{[]string{"--definitely-not-a-flag"}, "jmp -h"},
		{[]string{"go"}, "jmp go -h"},
		{[]string{"go", "a", "b"}, "jmp go -h"},
		{[]string{"list", "extra"}, "jmp list -h"},
		{[]string{"emit", "--exit", "300"}, "jmp emit -h"},
		{[]string{"where", "--definitely-not-a-flag"}, "jmp where -h"},
	} {
		rc, out, errOut := call(tc.args...)
		lines := strings.Split(strings.TrimSuffix(errOut, "\n"), "\n")
		if rc != 2 || out != "" || len(lines) != 3 || !strings.HasPrefix(lines[0], "jmp") ||
			!strings.HasPrefix(lines[1], "usage: jmp ") || lines[2] != "run '"+tc.help+"' for help" {
			t.Errorf("%v: rc = %d, stdout %q, stderr %q; want exit 2 and the three-line usage error", tc.args, rc, out, errOut)
		}
	}
}

// TestComplete (D-10): Tab offers the verbs with their summaries, the bookmark
// names of example.yaml with their folders after go, path and unpath, and the
// flags of a verb; a missing example.yaml or an unknown verb offers nothing.
func TestComplete(t *testing.T) {
	dir := t.TempDir()
	cfg := filepath.Join(dir, "example.yaml")
	if err := os.WriteFile(cfg, []byte("schema: 1\nbookmarks:\n  work: /srv/work\n  wiki: /srv/wiki\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	ctx := addonsdk.Context{AddonConfig: cfg}
	values := func(ctx addonsdk.Context, words ...string) []string {
		ans, err := complete(ctx, "go", words)
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, c := range ans.Candidates {
			out = append(out, c.Value)
		}
		return out
	}
	join := func(v []string) string { return strings.Join(v, " ") }

	if got := join(values(ctx, "")); got != "go forget path unpath emit list settings where" {
		t.Errorf("first word: %s", got)
	}
	if got := join(values(ctx, "p")); got != "path" {
		t.Errorf("first word p: %s", got)
	}
	for _, v := range []string{"go", "path", "unpath"} {
		if got := join(values(ctx, v, "w")); got != "wiki work" {
			t.Errorf("%s w: %s", v, got)
		}
	}
	ans, _ := complete(ctx, "go", []string{"go", "wo"})
	if len(ans.Candidates) != 1 || ans.Candidates[0].Description != "/srv/work" || ans.NoSpace {
		t.Errorf("go wo = %+v, want work described by its folder, a space after it", ans)
	}
	if got := join(values(ctx, "go", "work", "")); got != "" {
		t.Errorf("a second bookmark word completes %q, want nothing", got)
	}
	if got := join(values(ctx, "emit", "--")); got != "--exit --help" {
		t.Errorf("emit --: %s", got)
	}
	if got := join(values(ctx, "nope", "")); got != "" {
		t.Errorf("unknown verb: %s", got)
	}
	if got := join(values(addonsdk.Context{AddonConfig: filepath.Join(dir, "absent.yaml")}, "go", "")); got != "" {
		t.Errorf("missing example.yaml: %s", got)
	}
}
