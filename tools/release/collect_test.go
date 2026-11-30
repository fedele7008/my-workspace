package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"my-workspace/internal/install"
)

// collectVersion is the release version of the collect and check-dist
// fixtures (a test-only sentinel).
const collectVersion = "9.9.9-test"

// elfBytes is a fake release binary: the ELF magic, then content distinct per
// name, so check-dist.sh's magic check passes.
func elfBytes(name string) []byte {
	return append([]byte("\x7fELF"), fixtureBytes(name)...)
}

// collectFixture is a GoReleaser-like output: dist holds the two cores,
// checksums.txt (cores and add-ons), manifest.json, install.sh and two
// GoReleaser leftovers; build/addons holds the four add-on assets.
type collectFixture struct {
	dist, build, out string
}

// collectNames are the nine files a collected release directory holds.
func collectNames(version string) []string {
	var names []string
	for _, arch := range install.Arches {
		names = append(names, install.CoreAsset(arch))
		for _, a := range []string{"repo", "rbt"} {
			names = append(names, install.AddonAsset(a, version, arch))
		}
	}
	names = append(names, install.ChecksumsFile, install.ManifestFile, install.InstallScript)
	sort.Strings(names)
	return names
}

func newCollectFixture(t *testing.T) *collectFixture {
	t.Helper()
	root := t.TempDir()
	f := &collectFixture{
		dist:  filepath.Join(root, "dist"),
		build: filepath.Join(root, "build"),
		out:   filepath.Join(root, "out"),
	}
	addons := filepath.Join(f.build, "addons")
	for _, d := range []string{f.dist, addons} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	sums := map[string]string{}
	write := func(dir, name string, b []byte, mode os.FileMode) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), b, mode); err != nil {
			t.Fatal(err)
		}
	}
	for _, arch := range install.Arches {
		core := install.CoreAsset(arch)
		write(f.dist, core, elfBytes(core), 0o755)
		sums[core] = sha(elfBytes(core))
		for _, a := range []string{"repo", "rbt"} {
			asset := install.AddonAsset(a, collectVersion, arch)
			write(addons, asset, elfBytes(asset), 0o755)
			sums[asset] = sha(elfBytes(asset))
		}
	}
	names := make([]string, 0, len(sums))
	for n := range sums {
		names = append(names, n)
	}
	sort.Strings(names)
	var b strings.Builder
	for _, n := range names {
		fmt.Fprintf(&b, "%s  %s\n", sums[n], n)
	}
	write(f.dist, install.ChecksumsFile, []byte(b.String()), 0o644)
	write(f.dist, install.ManifestFile, []byte("{\n  \"schema\": 1,\n  \"version\": \""+collectVersion+"\"\n}\n"), 0o644)
	write(f.dist, install.InstallScript, []byte("#!/bin/sh\nset -eu\nmain() { echo fixture; }\nmain \"$@\"\n"), 0o755)
	// GoReleaser leftovers that must not reach the release directory.
	write(f.dist, "artifacts.json", []byte("[]\n"), 0o644)
	write(f.dist, "config.yaml", []byte("version: 2\n"), 0o644)
	return f
}

func (f *collectFixture) args() []string {
	return []string{"--dist", f.dist, "--build", f.build, "--out", f.out}
}

// runCollectCapture runs the collect subcommand with os.Stderr redirected and
// returns the exit status and what it printed.
func runCollectCapture(t *testing.T, args ...string) (int, string) {
	t.Helper()
	f, err := os.CreateTemp(t.TempDir(), "stderr-*")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	old := os.Stderr
	os.Stderr = f
	code := runCollect(args)
	os.Stderr = old
	out, err := os.ReadFile(f.Name())
	if err != nil {
		t.Fatal(err)
	}
	return code, string(out)
}

func dirNames(t *testing.T, dir string) []string {
	t.Helper()
	ents, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range ents {
		names = append(names, e.Name())
	}
	sort.Strings(names)
	return names
}

func TestCollect(t *testing.T) {
	t.Run("ExactlyTheReleaseFiles", func(t *testing.T) {
		f := newCollectFixture(t)
		args := f.args()
		if code, out := runCollectCapture(t, args...); code != 0 {
			t.Fatalf("collect %q: exit %d\n%s", args, code, out)
		}
		got := dirNames(t, f.out)
		want := collectNames(collectVersion)
		if strings.Join(got, "\n") != strings.Join(want, "\n") {
			t.Fatalf("out holds\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
		}
		for _, n := range got {
			src := filepath.Join(f.dist, n)
			if strings.HasPrefix(n, "my-workspace-") {
				src = filepath.Join(f.build, "addons", n)
			}
			a, err := os.ReadFile(src)
			if err != nil {
				t.Fatal(err)
			}
			b, err := os.ReadFile(filepath.Join(f.out, n))
			if err != nil {
				t.Fatal(err)
			}
			if string(a) != string(b) {
				t.Errorf("%s: content differs from its source", n)
			}
			fi, err := os.Stat(filepath.Join(f.out, n))
			if err != nil {
				t.Fatal(err)
			}
			want := os.FileMode(0o644)
			if install.AssetNameRE.MatchString(n) || n == install.InstallScript {
				want = 0o755
			}
			if fi.Mode().Perm() != want {
				t.Errorf("%s: mode %v, want %v", n, fi.Mode().Perm(), want)
			}
		}
	})

	t.Run("ShaMismatch", func(t *testing.T) {
		f := newCollectFixture(t)
		bad := install.AddonAsset("rbt", collectVersion, "arm64")
		if err := os.WriteFile(filepath.Join(f.build, "addons", bad), []byte("tampered"), 0o755); err != nil {
			t.Fatal(err)
		}
		args := f.args()
		code, out := runCollectCapture(t, args...)
		if code == 0 {
			t.Fatalf("collect %q: exit 0 on a tampered asset", args)
		}
		if !strings.Contains(out, bad) {
			t.Errorf("collect %q: error does not name %s:\n%s", args, bad, out)
		}
	})

	t.Run("MissingListedFile", func(t *testing.T) {
		f := newCollectFixture(t)
		gone := install.CoreAsset("amd64")
		if err := os.Remove(filepath.Join(f.dist, gone)); err != nil {
			t.Fatal(err)
		}
		args := f.args()
		code, out := runCollectCapture(t, args...)
		if code == 0 {
			t.Fatalf("collect %q: exit 0 with %s missing", args, gone)
		}
		if !strings.Contains(out, gone) {
			t.Errorf("collect %q: error does not name %s:\n%s", args, gone, out)
		}
	})

	t.Run("MissingManifest", func(t *testing.T) {
		f := newCollectFixture(t)
		if err := os.Remove(filepath.Join(f.dist, install.ManifestFile)); err != nil {
			t.Fatal(err)
		}
		args := f.args()
		code, out := runCollectCapture(t, args...)
		if code == 0 || !strings.Contains(out, install.ManifestFile) {
			t.Fatalf("collect %q: exit %d, want a failure naming %s:\n%s", args, code, install.ManifestFile, out)
		}
	})

	t.Run("RefusesNonEmptyOut", func(t *testing.T) {
		f := newCollectFixture(t)
		if err := os.MkdirAll(f.out, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(f.out, "stale"), []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
		args := f.args()
		code, out := runCollectCapture(t, args...)
		if code == 0 || !strings.Contains(out, "not empty") {
			t.Fatalf("collect %q: exit %d, want a non-empty --out refusal:\n%s", args, code, out)
		}
	})
}

// checkDistScript is test/release/check-dist.sh, relative to this package.
const checkDistScript = "../../test/release/check-dist.sh"

// copyTree copies the regular files of src into a new directory dst.
func copyTree(t *testing.T, src, dst string) {
	t.Helper()
	if err := os.MkdirAll(dst, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, n := range dirNames(t, src) {
		b, err := os.ReadFile(filepath.Join(src, n))
		if err != nil {
			t.Fatal(err)
		}
		fi, err := os.Stat(filepath.Join(src, n))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dst, n), b, fi.Mode().Perm()); err != nil {
			t.Fatal(err)
		}
	}
}

func runCheckDist(t *testing.T, dir, version string) (int, string) {
	t.Helper()
	argv := []string{"sh", checkDistScript, dir, version}
	cmd := exec.Command(argv[0], argv[1:]...)
	out, err := cmd.CombinedOutput()
	if err == nil {
		return 0, string(out)
	}
	ee, ok := err.(*exec.ExitError)
	if !ok {
		t.Fatalf("%q: %v", argv, err)
	}
	return ee.ExitCode(), string(out)
}

func TestCheckDistScript(t *testing.T) {
	f := newCollectFixture(t)
	args := f.args()
	if code, out := runCollectCapture(t, args...); code != 0 {
		t.Fatalf("collect %q: exit %d\n%s", args, code, out)
	}

	t.Run("OK", func(t *testing.T) {
		code, out := runCheckDist(t, f.out, collectVersion)
		if code != 0 || !strings.Contains(out, "check-dist: OK") {
			t.Fatalf("check-dist.sh %s %s: exit %d\n%s", f.out, collectVersion, code, out)
		}
	})

	cases := []struct {
		name   string
		mutate func(t *testing.T, dir string)
		want   string
	}{
		{"MissingFile", func(t *testing.T, dir string) {
			if err := os.Remove(filepath.Join(dir, install.AddonAsset("repo", collectVersion, "amd64"))); err != nil {
				t.Fatal(err)
			}
		}, install.AddonAsset("repo", collectVersion, "amd64")},
		{"ExtraFile", func(t *testing.T, dir string) {
			if err := os.WriteFile(filepath.Join(dir, "artifacts.json"), []byte("[]\n"), 0o644); err != nil {
				t.Fatal(err)
			}
		}, "artifacts.json"},
		{"ChecksumMismatch", func(t *testing.T, dir string) {
			p := filepath.Join(dir, install.CoreAsset("arm64"))
			if err := os.WriteFile(p, append(elfBytes("x"), 'x'), 0o755); err != nil {
				t.Fatal(err)
			}
		}, install.CoreAsset("arm64")},
		{"TokenLeft", func(t *testing.T, dir string) {
			p := filepath.Join(dir, install.InstallScript)
			body := "#!/bin/sh\nset -eu\nsrc='__MW_DEFAULT_SOURCE__'\nmain() { echo \"$src\"; }\nmain \"$@\"\n"
			if err := os.WriteFile(p, []byte(body), 0o755); err != nil {
				t.Fatal(err)
			}
		}, "__MW_"},
		{"ManifestVersion", func(t *testing.T, dir string) {
			p := filepath.Join(dir, install.ManifestFile)
			if err := os.WriteFile(p, []byte("{\n  \"schema\": 1,\n  \"version\": \"9.9.8-test\"\n}\n"), 0o644); err != nil {
				t.Fatal(err)
			}
		}, install.ManifestFile},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), "rel")
			copyTree(t, f.out, dir)
			c.mutate(t, dir)
			code, out := runCheckDist(t, dir, collectVersion)
			if code != 1 {
				t.Fatalf("check-dist.sh %s %s: exit %d, want 1\n%s", dir, collectVersion, code, out)
			}
			if strings.Contains(out, "check-dist: OK") {
				t.Errorf("check-dist.sh printed OK on a broken dir:\n%s", out)
			}
			found := false
			for _, line := range strings.Split(out, "\n") {
				if strings.HasPrefix(line, "check-dist: ") && strings.Contains(line, c.want) {
					found = true
				}
			}
			if !found {
				t.Errorf("check-dist.sh output does not name %q:\n%s", c.want, out)
			}
		})
	}
}
