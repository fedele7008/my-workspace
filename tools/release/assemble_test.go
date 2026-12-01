package main

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"

	"my-workspace/internal/install"
)

// stubCore replaces buildCore for one test: it records every argv it gets and
// writes fixed bytes to the file named after -o.
func stubCore(t *testing.T) *[][]string {
	t.Helper()
	old := buildCore
	t.Cleanup(func() { buildCore = old })
	var calls [][]string
	buildCore = func(_ context.Context, _, goarch string, args []string) error {
		calls = append(calls, append([]string(nil), args...))
		for i, a := range args {
			if a == "-o" && i+1 < len(args) {
				return os.WriteFile(args[i+1], fakeBytes("core", goarch), 0o755)
			}
		}
		t.Fatalf("core build argv has no -o: %q", args)
		return nil
	}
	return &calls
}

// runAssembleCapture runs the assemble subcommand with os.Stderr redirected and
// returns the exit status and what it printed.
func runAssembleCapture(t *testing.T, args ...string) (int, string) {
	t.Helper()
	f, err := os.CreateTemp(t.TempDir(), "stderr-*")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	old := os.Stderr
	os.Stderr = f
	code := runAssemble(args)
	os.Stderr = old
	out, err := os.ReadFile(f.Name())
	if err != nil {
		t.Fatal(err)
	}
	return code, string(out)
}

// TestAssembleLayout: one release dir for one CPU holds exactly the core, the
// three add-on assets, checksums.txt, manifest.json and install.sh; checksums.txt
// parses, is sorted with two spaces, and the manifest lists only linux/amd64.
func TestAssembleLayout(t *testing.T) {
	stubBuild(t, testVersion)
	stubCore(t)
	t.Setenv("SOURCE_DATE_EPOCH", "1700000000")
	root := t.TempDir()
	dist := filepath.Join(t.TempDir(), "rel", testVersion)

	code, out := runAssembleCapture(t, "--version", testVersion, "--arch", "amd64",
		"--dist", dist, "--root", root)
	if code != 0 {
		t.Fatalf("assemble --version %s --arch amd64 --dist %s: exit %d\n%s", testVersion, dist, code, out)
	}

	want := []string{
		"checksums.txt",
		"install.sh",
		"manifest.json",
		"my-workspace-kube_9.9.9-test_linux_amd64",
		"my-workspace-rbt_9.9.9-test_linux_amd64",
		"my-workspace-repo_9.9.9-test_linux_amd64",
		"my-workspace_linux_amd64",
	}
	got := listTree(t, dist)
	sort.Strings(got)
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("release dir holds %q, want %q", got, want)
	}

	raw, err := os.ReadFile(filepath.Join(dist, install.ChecksumsFile))
	if err != nil {
		t.Fatal(err)
	}
	sums, err := install.ParseChecksums(raw)
	if err != nil {
		t.Fatalf("checksums.txt does not parse: %v\n%s", err, raw)
	}
	if len(sums) != 4 {
		t.Fatalf("checksums.txt lists %d files, want 4:\n%s", len(sums), raw)
	}
	var names []string
	for _, line := range strings.Split(strings.TrimSuffix(string(raw), "\n"), "\n") {
		parts := strings.SplitN(line, "  ", 2)
		if len(parts) != 2 {
			t.Fatalf("checksums.txt line %q has no two-space separator", line)
		}
		names = append(names, parts[1])
	}
	if !sort.StringsAreSorted(names) {
		t.Fatalf("checksums.txt is not sorted by name: %q", names)
	}
	if !strings.HasSuffix(string(raw), "\n") {
		t.Fatal("checksums.txt has no trailing newline")
	}
	for name, sum := range sums {
		b, err := os.ReadFile(filepath.Join(dist, name))
		if err != nil {
			t.Fatal(err)
		}
		if sha(b) != sum {
			t.Fatalf("checksums.txt sum of %s does not match the file", name)
		}
	}

	mraw, err := os.ReadFile(filepath.Join(dist, install.ManifestFile))
	if err != nil {
		t.Fatal(err)
	}
	m, err := install.ParseManifest(mraw)
	if err != nil {
		t.Fatalf("manifest.json does not parse: %v", err)
	}
	if m.Version != testVersion {
		t.Fatalf("manifest version %q, want %q", m.Version, testVersion)
	}
	if keys := mapKeys(m.Core.Files); !reflect.DeepEqual(keys, []string{"linux/amd64"}) {
		t.Fatalf("manifest core platforms %q, want only linux/amd64", keys)
	}
	if keys := mapKeys(m.Addons); !reflect.DeepEqual(keys, []string{"kube", "rbt", "repo"}) {
		t.Fatalf("manifest add-ons %q, want kube, rbt and repo", keys)
	}
	for n, a := range m.Addons {
		if keys := mapKeys(a.Files); !reflect.DeepEqual(keys, []string{"linux/amd64"}) {
			t.Fatalf("manifest add-on %s platforms %q, want only linux/amd64", n, keys)
		}
	}

	fi, err := os.Stat(filepath.Join(dist, install.InstallScript))
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode().Perm()&0o111 == 0 {
		t.Fatalf("install.sh mode %v is not executable", fi.Mode())
	}
}

// TestAssembleCoreFlags: the core build argv carries the embed tag, no VCS
// stamp, -trimpath and the version, and the DefaultSource ldflag only when
// --default-source is given.
func TestAssembleCoreFlags(t *testing.T) {
	const src = "https://mirror.example/r/v{version}"
	for _, tc := range []struct {
		name  string
		extra []string
		want  bool
	}{
		{"no default source", nil, false},
		{"default source", []string{"--default-source", src}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			stubBuild(t, testVersion)
			calls := stubCore(t)
			t.Setenv("SOURCE_DATE_EPOCH", "1700000000")
			root := t.TempDir()
			dist := filepath.Join(t.TempDir(), "out")
			args := append([]string{"--version", testVersion, "--arch", "arm64", "--dist", dist, "--root", root}, tc.extra...)
			code, out := runAssembleCapture(t, args...)
			if code != 0 {
				t.Fatalf("assemble %q: exit %d\n%s", args, code, out)
			}
			if len(*calls) != 1 {
				t.Fatalf("core built %d times, want 1", len(*calls))
			}
			argv := (*calls)[0]
			joined := strings.Join(argv, " ")
			for _, w := range []string{"-tags embedaddons", "-buildvcs=false", "-trimpath", "-X main.version=" + testVersion} {
				if !strings.Contains(joined, w) {
					t.Errorf("core build argv %q lacks %q", argv, w)
				}
			}
			ds := "-X my-workspace/internal/install.DefaultSource=" + src
			if got := strings.Contains(joined, ds); got != tc.want {
				t.Errorf("core build argv %q: DefaultSource ldflag present=%v, want %v", argv, got, tc.want)
			}
			if !tc.want && strings.Contains(joined, "DefaultSource") {
				t.Errorf("core build argv %q sets DefaultSource without --default-source", argv)
			}
			if !strings.Contains(joined, "./cmd/my-workspace") {
				t.Errorf("core build argv %q does not build ./cmd/my-workspace", argv)
			}
			if _, err := os.Stat(filepath.Join(dist, install.CoreAsset("arm64"))); err != nil {
				t.Errorf("core asset missing: %v", err)
			}
		})
	}
}

// TestAssembleRefusesNonEmptyDist: a dist dir that already holds files is
// refused, so a stale file can never ride along unlisted.
func TestAssembleRefusesNonEmptyDist(t *testing.T) {
	stubBuild(t, testVersion)
	stubCore(t)
	dist := t.TempDir()
	if err := os.WriteFile(filepath.Join(dist, "stale"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	code, out := runAssembleCapture(t, "--version", testVersion, "--arch", "amd64",
		"--dist", dist, "--root", t.TempDir())
	if code == 0 {
		t.Fatalf("assemble into a non-empty dist exited 0\n%s", out)
	}
	if !strings.Contains(out, "not empty") {
		t.Fatalf("assemble output does not say the dist is not empty:\n%s", out)
	}
}

func mapKeys[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
