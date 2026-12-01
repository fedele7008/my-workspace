package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"my-workspace/internal/embedded"
	"my-workspace/internal/install"
	"my-workspace/pkg/protocol"
)

// releaseFixture is a temp repository root holding a dist directory (cores and
// checksums.txt), build/addons (add-on assets) and one index.json per arch.
type releaseFixture struct {
	root, dist, build string
	version           string
	sums              map[string]string // asset name -> sha256 for checksums.txt
	sizes             map[string]int64
}

// fixtureBytes is the content of one fake release file: distinct per name.
func fixtureBytes(name string) []byte {
	return []byte(strings.Repeat("fake "+name+"\n", 8))
}

func sha(b []byte) string {
	s := sha256.Sum256(b)
	return hex.EncodeToString(s[:])
}

// newReleaseFixture writes a complete, consistent release for version with the
// add-ons repo, rbt and kube on amd64 and arm64.
func newReleaseFixture(t *testing.T, version string) *releaseFixture {
	t.Helper()
	root := t.TempDir()
	f := &releaseFixture{
		root:    root,
		dist:    filepath.Join(root, "dist"),
		build:   filepath.Join(root, "build"),
		version: version,
		sums:    map[string]string{},
		sizes:   map[string]int64{},
	}
	for _, d := range []string{f.dist, filepath.Join(f.build, "addons")} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for _, arch := range install.Arches {
		f.writeFile(t, filepath.Join(f.dist, install.CoreAsset(arch)))
		idx := stagedIndex{Schema: 1, Version: version}
		for _, name := range []string{"kube", "rbt", "repo"} {
			asset := install.AddonAsset(name, version, arch)
			b := f.writeFile(t, filepath.Join(f.build, "addons", asset))
			idx.Addons = append(idx.Addons, embedded.Entry{
				Name: name, Version: version, Protocol: protocol.Version,
				SHA256: sha(b), Size: int64(len(b)), File: "my-workspace-" + name + ".gz",
			})
		}
		f.writeIndex(t, arch, idx)
	}
	f.writeChecksums(t)
	return f
}

// writeFile writes fixtureBytes for the file's base name and records its sum.
func (f *releaseFixture) writeFile(t *testing.T, path string) []byte {
	t.Helper()
	b := fixtureBytes(filepath.Base(path))
	if err := os.WriteFile(path, b, 0o755); err != nil {
		t.Fatal(err)
	}
	f.sums[filepath.Base(path)] = sha(b)
	f.sizes[filepath.Base(path)] = int64(len(b))
	return b
}

func (f *releaseFixture) indexPath(arch string) string {
	return filepath.Join(f.root, "internal", "embedded", "assets", "linux_"+arch, "index.json")
}

func (f *releaseFixture) writeIndex(t *testing.T, arch string, idx stagedIndex) {
	t.Helper()
	p := f.indexPath(arch)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	b, err := json.MarshalIndent(idx, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, append(b, '\n'), 0o644); err != nil {
		t.Fatal(err)
	}
}

// writeChecksums writes dist/checksums.txt from f.sums, sorted by name.
func (f *releaseFixture) writeChecksums(t *testing.T) {
	t.Helper()
	names := make([]string, 0, len(f.sums))
	for n := range f.sums {
		names = append(names, n)
	}
	sort.Strings(names)
	var b strings.Builder
	for _, n := range names {
		fmt.Fprintf(&b, "%s  %s\n", f.sums[n], n)
	}
	if err := os.WriteFile(filepath.Join(f.dist, install.ChecksumsFile), []byte(b.String()), 0o644); err != nil {
		t.Fatal(err)
	}
}

// args are the manifest flags for this fixture plus extra.
func (f *releaseFixture) args(extra ...string) []string {
	return append([]string{"--dist", f.dist, "--build", f.build, "--root", f.root, "--version", f.version}, extra...)
}

// runManifestCapture runs the manifest subcommand with os.Stderr redirected and
// returns the exit status and what it printed.
func runManifestCapture(t *testing.T, args ...string) (int, string) {
	t.Helper()
	f, err := os.CreateTemp(t.TempDir(), "stderr-*")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	old := os.Stderr
	os.Stderr = f
	code := runManifest(args)
	os.Stderr = old
	out, err := os.ReadFile(f.Name())
	if err != nil {
		t.Fatal(err)
	}
	return code, string(out)
}

func (f *releaseFixture) readManifest(t *testing.T) install.Manifest {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(f.dist, install.ManifestFile))
	if err != nil {
		t.Fatal(err)
	}
	m, err := install.ParseManifest(b)
	if err != nil {
		t.Fatalf("ParseManifest: %v\n%s", err, b)
	}
	return m
}

func TestManifestFromFixture(t *testing.T) {
	t.Setenv("SOURCE_DATE_EPOCH", "1700000000")
	f := newReleaseFixture(t, "0.2.0")
	args := f.args()
	code, stderr := runManifestCapture(t, args...)
	if code != 0 {
		t.Fatalf("manifest %q: exit %d\n%s", args, code, stderr)
	}
	fi, err := os.Stat(filepath.Join(f.dist, install.ManifestFile))
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode().Perm() != 0o644 {
		t.Errorf("manifest.json mode = %v, want 0644", fi.Mode().Perm())
	}
	m := f.readManifest(t)
	if m.Schema != 1 || m.Version != "0.2.0" || m.Protocol != protocol.Version {
		t.Errorf("schema/version/protocol = %d/%q/%d", m.Schema, m.Version, m.Protocol)
	}
	check := func(what string, got install.File, name string) {
		t.Helper()
		want := install.File{Name: name, SHA256: f.sums[name], Size: f.sizes[name]}
		if got != want {
			t.Errorf("%s = %+v, want %+v", what, got, want)
		}
	}
	for _, arch := range install.Arches {
		p := install.Platform(arch)
		check("core "+p, m.Core.Files[p], install.CoreAsset(arch))
	}
	if len(m.Addons) != 3 {
		t.Fatalf("addons = %v, want repo, rbt and kube", m.Addons)
	}
	for _, name := range []string{"repo", "rbt", "kube"} {
		a, ok := m.Addons[name]
		if !ok {
			t.Fatalf("add-on %s missing", name)
		}
		if a.Version != "0.2.0" || a.Protocol != protocol.Version || a.MinCore != "0.2.0" {
			t.Errorf("add-on %s version/protocol/min_core = %q/%d/%q", name, a.Version, a.Protocol, a.MinCore)
		}
		for _, arch := range install.Arches {
			p := install.Platform(arch)
			check("add-on "+name+" "+p, a.Files[p], install.AddonAsset(name, "0.2.0", arch))
		}
	}

	// Same inputs, same bytes.
	first, _ := os.ReadFile(filepath.Join(f.dist, install.ManifestFile))
	if code, stderr := runManifestCapture(t, args...); code != 0 {
		t.Fatalf("second run: exit %d\n%s", code, stderr)
	}
	second, _ := os.ReadFile(filepath.Join(f.dist, install.ManifestFile))
	if string(first) != string(second) {
		t.Errorf("two runs differ:\n%s\n---\n%s", first, second)
	}

	// One arch only (what `assemble` asks for).
	one := newReleaseFixture(t, "0.2.0")
	if err := os.Remove(filepath.Join(one.dist, install.CoreAsset("arm64"))); err != nil {
		t.Fatal(err)
	}
	for n := range one.sums {
		if strings.HasSuffix(n, "_linux_arm64") {
			delete(one.sums, n)
		}
	}
	one.writeChecksums(t)
	if code, stderr := runManifestCapture(t, one.args("--arch", "amd64")...); code != 0 {
		t.Fatalf("--arch amd64: exit %d\n%s", code, stderr)
	}
	om := one.readManifest(t)
	if _, ok := om.Core.Files["linux/arm64"]; ok || len(om.Core.Files) != 1 {
		t.Errorf("--arch amd64 core files = %v", om.Core.Files)
	}
}

func TestManifestRefusesStale(t *testing.T) {
	cases := map[string]string{
		"core":   install.CoreAsset("arm64"),
		"add-on": install.AddonAsset("repo", "0.2.0", "amd64"),
	}
	for what, name := range cases {
		t.Run(what, func(t *testing.T) {
			f := newReleaseFixture(t, "0.2.0")
			dir := f.dist
			if what == "add-on" {
				dir = filepath.Join(f.build, "addons")
			}
			if err := os.WriteFile(filepath.Join(dir, name), []byte("rebuilt later\n"), 0o755); err != nil {
				t.Fatal(err)
			}
			args := f.args()
			code, stderr := runManifestCapture(t, args...)
			if code == 0 {
				t.Fatalf("manifest %q: exit 0 with a stale %s", args, name)
			}
			if !strings.Contains(stderr, name) {
				t.Errorf("error does not name %s:\n%s", name, stderr)
			}
			if _, err := os.Stat(filepath.Join(f.dist, install.ManifestFile)); err == nil {
				t.Error("manifest.json written despite the error")
			}
		})
	}
}

func TestManifestRefusesMissing(t *testing.T) {
	t.Run("file", func(t *testing.T) {
		f := newReleaseFixture(t, "0.2.0")
		name := install.AddonAsset("rbt", "0.2.0", "arm64")
		if err := os.Remove(filepath.Join(f.build, "addons", name)); err != nil {
			t.Fatal(err)
		}
		code, stderr := runManifestCapture(t, f.args()...)
		if code == 0 || !strings.Contains(stderr, name) {
			t.Fatalf("exit %d, want an error naming %s:\n%s", code, name, stderr)
		}
	})
	t.Run("checksums line", func(t *testing.T) {
		f := newReleaseFixture(t, "0.2.0")
		name := install.CoreAsset("amd64")
		delete(f.sums, name)
		f.writeChecksums(t)
		code, stderr := runManifestCapture(t, f.args()...)
		if code == 0 || !strings.Contains(stderr, name) {
			t.Fatalf("exit %d, want an error naming %s:\n%s", code, name, stderr)
		}
	})
	t.Run("unlisted extra asset", func(t *testing.T) {
		f := newReleaseFixture(t, "0.2.0")
		name := install.AddonAsset("repo", "0.1.0", "amd64")
		f.sums[name] = sha([]byte("old"))
		f.writeChecksums(t)
		code, stderr := runManifestCapture(t, f.args()...)
		if code == 0 || !strings.Contains(stderr, name) {
			t.Fatalf("exit %d, want an error naming %s:\n%s", code, name, stderr)
		}
	})
}

func TestManifestRefusesVersionDrift(t *testing.T) {
	f := newReleaseFixture(t, "0.2.0")
	b, err := os.ReadFile(f.indexPath("amd64"))
	if err != nil {
		t.Fatal(err)
	}
	var idx stagedIndex
	if err := json.Unmarshal(b, &idx); err != nil {
		t.Fatal(err)
	}
	idx.Addons[1].Version = "0.1.0"
	f.writeIndex(t, "amd64", idx)
	args := f.args()
	code, stderr := runManifestCapture(t, args...)
	if code == 0 {
		t.Fatalf("manifest %q: exit 0 with an add-on at 0.1.0", args)
	}
	for _, want := range []string{idx.Addons[1].Name, "0.1.0", "0.2.0"} {
		if !strings.Contains(stderr, want) {
			t.Errorf("error does not name %q:\n%s", want, stderr)
		}
	}

	// The index itself from another release.
	g := newReleaseFixture(t, "0.2.0")
	g.writeIndex(t, "arm64", stagedIndex{Schema: 1, Version: "0.1.0"})
	code, stderr = runManifestCapture(t, g.args()...)
	if code == 0 || !strings.Contains(stderr, "0.1.0") || !strings.Contains(stderr, "0.2.0") {
		t.Fatalf("index at 0.1.0: exit %d\n%s", code, stderr)
	}
}

func TestManifestReleasedTime(t *testing.T) {
	t.Run("flag", func(t *testing.T) {
		t.Setenv("SOURCE_DATE_EPOCH", "1700000000")
		f := newReleaseFixture(t, "0.2.0")
		if code, stderr := runManifestCapture(t, f.args("--released", "2026-01-02T03:04:05Z")...); code != 0 {
			t.Fatalf("exit %d\n%s", code, stderr)
		}
		if got := f.readManifest(t).Released; got != "2026-01-02T03:04:05Z" {
			t.Errorf("released = %q", got)
		}
	})
	t.Run("SOURCE_DATE_EPOCH", func(t *testing.T) {
		t.Setenv("SOURCE_DATE_EPOCH", "1700000000")
		f := newReleaseFixture(t, "0.2.0")
		if code, stderr := runManifestCapture(t, f.args()...); code != 0 {
			t.Fatalf("exit %d\n%s", code, stderr)
		}
		if got := f.readManifest(t).Released; got != "2023-11-14T22:13:20Z" {
			t.Errorf("released = %q", got)
		}
	})
	t.Run("bad values", func(t *testing.T) {
		f := newReleaseFixture(t, "0.2.0")
		t.Setenv("SOURCE_DATE_EPOCH", "")
		if code, _ := runManifestCapture(t, f.args("--released", "yesterday")...); code == 0 {
			t.Error("--released yesterday accepted")
		}
		t.Setenv("SOURCE_DATE_EPOCH", "soon")
		if code, _ := runManifestCapture(t, f.args()...); code == 0 {
			t.Error("SOURCE_DATE_EPOCH=soon accepted")
		}
	})
}
