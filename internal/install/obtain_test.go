package install

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"

	"my-workspace/internal/embedded"
	"my-workspace/pkg/protocol"
)

// fakeEmbedded makes this test binary carry the given add-ons (as a release
// build with tag embedaddons would), each holding body.
func fakeEmbedded(t *testing.T, release string, body string, names ...string) {
	t.Helper()
	oldIndex, oldOpen := embeddedIndex, embeddedOpen
	t.Cleanup(func() { embeddedIndex, embeddedOpen = oldIndex, oldOpen })
	var entries []embedded.Entry
	for _, n := range names {
		entries = append(entries, embedded.Entry{
			Name: n, Version: release, Protocol: protocol.Version,
			SHA256: sha(body), Size: int64(len(body)), File: "my-workspace-" + n + ".gz",
		})
	}
	embeddedIndex = func() ([]embedded.Entry, string, bool) { return entries, release, true }
	embeddedOpen = func(name string) (io.ReadCloser, embedded.Entry, error) {
		for _, e := range entries {
			if e.Name == name {
				return io.NopCloser(strings.NewReader(body)), e, nil
			}
		}
		return nil, embedded.Entry{}, embedded.ErrNotEmbedded
	}
}

// relOpts describes a release folder fixture holding one add-on.
type relOpts struct {
	name, version string
	protocol      int
	minCore       string
	body          string
}

// mkRelease writes a release folder (manifest.json, checksums.txt and the
// add-on asset for the host arch) and returns its path.
func mkRelease(t *testing.T, o relOpts) string {
	t.Helper()
	dir := t.TempDir()
	arch := runtime.GOARCH
	asset := AddonAsset(o.name, o.version, arch)
	var m Manifest
	m.Schema = ManifestSchema
	m.Version = o.version
	m.Released = "2026-11-30T00:00:00Z"
	m.Protocol = protocol.Version
	m.Addons = map[string]AddonRelease{o.name: {
		Version: o.version, Protocol: o.protocol, MinCore: o.minCore,
		Files: map[string]File{Platform(arch): {Name: asset, SHA256: sha(o.body), Size: int64(len(o.body))}},
	}}
	mb, err := MarshalManifest(m)
	if err != nil {
		t.Fatal(err)
	}
	writeRelease(t, dir, map[string]string{
		ManifestFile:  string(mb),
		ChecksumsFile: fmt.Sprintf("%s  %s\n", sha(o.body), asset),
		asset:         o.body,
	})
	return dir
}

func dirSourceFunc(dir string, calls *int) func() (Source, error) {
	return func() (Source, error) {
		if calls != nil {
			*calls++
		}
		return ParseSource(dir, "")
	}
}

func readOrigin(t *testing.T, o Origin) string {
	t.Helper()
	rc, err := o.Open()
	if err != nil {
		t.Fatalf("Origin.Open: %v", err)
	}
	defer rc.Close()
	b, err := io.ReadAll(rc)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestObtainEmbedded(t *testing.T) {
	fakeEmbedded(t, "9.9.9-test", addonBytes, "repo", "rbt")
	for _, r := range []ObtainRequest{
		{Name: "repo", Version: "9.9.9-test", CoreVersion: "9.9.9-test"},
		{Name: "repo", CoreVersion: "9.9.9-test"},
	} {
		calls := 0
		r.Arch, r.StageDir = runtime.GOARCH, t.TempDir()
		r.Source = func() (Source, error) { calls++; return nil, errors.New("no network here") }
		o, err := Obtain(r)
		if err != nil {
			t.Fatalf("%+v: %v", r, err)
		}
		if calls != 0 {
			t.Errorf("%+v: the source was consulted %d times for an embedded add-on", r, calls)
		}
		if o.Source != SourceEmbedded || o.SHA256 != sha(addonBytes) || o.Version != "9.9.9-test" || o.Protocol != protocol.Version {
			t.Errorf("origin = %+v", o)
		}
		if got := readOrigin(t, o); got != addonBytes {
			t.Errorf("bytes = %q", got)
		}
		if o.Cleanup != nil {
			o.Cleanup()
		}
	}
}

func TestObtainFromSource(t *testing.T) {
	fakeEmbedded(t, "9.9.9-test", addonBytes, "repo")
	const body = "#!/bin/sh\necho older repo\n"
	dir := mkRelease(t, relOpts{name: "repo", version: "9.9.8-test", protocol: 1, minCore: "9.9.8-test", body: body})
	stage := t.TempDir()
	calls := 0
	o, err := Obtain(ObtainRequest{
		Name: "repo", Version: "9.9.8-test", CoreVersion: "9.9.9-test",
		Arch: runtime.GOARCH, StageDir: stage, Source: dirSourceFunc(dir, &calls),
	})
	if err != nil {
		t.Fatalf("Obtain: %v", err)
	}
	if calls != 1 {
		t.Errorf("Source called %d times, want 1", calls)
	}
	if o.Source != CleanSource(dir) || o.SHA256 != sha(body) || o.Version != "9.9.8-test" || o.Protocol != 1 {
		t.Errorf("origin = %+v", o)
	}
	if got := readOrigin(t, o); got != body {
		t.Errorf("bytes = %q", got)
	}
	ents, _ := os.ReadDir(stage)
	if len(ents) != 1 {
		t.Fatalf("stage dir holds %d entries, want the one download", len(ents))
	}
	if o.Cleanup == nil {
		t.Fatal("no Cleanup for a download")
	}
	o.Cleanup()
	dirEmpty(t, stage)

	// The download feeds PlaceAddon like the embedded copy does.
	l := testLayout(t)
	o2, err := Obtain(ObtainRequest{Name: "repo", Version: "9.9.8-test", CoreVersion: "9.9.9-test",
		Arch: runtime.GOARCH, StageDir: l.AddonDir, Source: dirSourceFunc(dir, nil)})
	if err != nil {
		t.Fatal(err)
	}
	defer o2.Cleanup()
	c, err := PlaceAddon(PlaceRequest{Name: "repo", Open: o2.Open, WantSHA: o2.SHA256, Layout: l,
		Check: okCheck("repo", "9.9.8-test"), WantVersion: o2.Version, Source: o2.Source})
	if err != nil {
		t.Fatalf("PlaceAddon: %v", err)
	}
	if c.Source != CleanSource(dir) {
		t.Errorf("recorded source %q", c.Source)
	}
}

// TestObtainStageDirModeUmask: a stage dir Obtain has to create is 0755 under
// umask 077 too (A-WR-03).
func TestObtainStageDirModeUmask(t *testing.T) {
	old := syscall.Umask(0o077)
	t.Cleanup(func() { syscall.Umask(old) })
	dir := mkRelease(t, relOpts{name: "repo", version: "9.9.8-test", protocol: 1, body: addonBytes})
	base := t.TempDir()
	stage := filepath.Join(base, "lib", "addons")
	o, err := Obtain(ObtainRequest{Name: "repo", Version: "9.9.8-test", CoreVersion: "9.9.9-test",
		Arch: runtime.GOARCH, StageDir: stage, Source: dirSourceFunc(dir, nil)})
	if err != nil {
		t.Fatalf("Obtain: %v", err)
	}
	defer o.Cleanup()
	for _, d := range []string{"lib", "lib/addons"} {
		if fi, err := os.Stat(filepath.Join(base, d)); err != nil || fi.Mode().Perm() != 0o755 {
			t.Errorf("%s: %v, %v; want a 0755 directory", d, fi, err)
		}
	}
}

func TestObtainWrongVersion(t *testing.T) {
	dir := mkRelease(t, relOpts{name: "repo", version: "9.9.9-test", protocol: 1, body: addonBytes})
	_, err := Obtain(ObtainRequest{Name: "repo", Version: "9.9.8-test", CoreVersion: "9.9.9-test",
		Arch: runtime.GOARCH, StageDir: t.TempDir(), Source: dirSourceFunc(dir, nil)})
	want := "this source holds repo 9.9.9-test, you asked for 9.9.8-test"
	if err == nil || !strings.Contains(err.Error(), want) {
		t.Fatalf("err = %v, want %q", err, want)
	}
}

func TestObtainMissingAddon(t *testing.T) {
	dir := mkRelease(t, relOpts{name: "rbt", version: "9.9.8-test", protocol: 1, body: addonBytes})
	_, err := Obtain(ObtainRequest{Name: "repo", Version: "9.9.8-test", CoreVersion: "9.9.9-test",
		Arch: runtime.GOARCH, StageDir: t.TempDir(), Source: dirSourceFunc(dir, nil)})
	if err == nil || !strings.Contains(err.Error(), "this source has no add-on repo") {
		t.Fatalf("err = %v", err)
	}
}

func TestObtainProtocol(t *testing.T) {
	dir := mkRelease(t, relOpts{name: "repo", version: "9.9.8-test", protocol: 2, body: addonBytes})
	stage := t.TempDir()
	_, err := Obtain(ObtainRequest{Name: "repo", Version: "9.9.8-test", CoreVersion: "9.9.9-test",
		Arch: runtime.GOARCH, StageDir: stage, Source: dirSourceFunc(dir, nil)})
	if err == nil || !strings.Contains(err.Error(), "protocol 2") || !strings.Contains(err.Error(), "supports "+protocolList()) {
		t.Fatalf("err = %v", err)
	}
	dirEmpty(t, stage)
}

func TestObtainMinCore(t *testing.T) {
	dir := mkRelease(t, relOpts{name: "repo", version: "9.9.8-test", protocol: 1, minCore: "10.0.0", body: addonBytes})
	stage := t.TempDir()
	_, err := Obtain(ObtainRequest{Name: "repo", Version: "9.9.8-test", CoreVersion: "9.9.9-test",
		Arch: runtime.GOARCH, StageDir: stage, Source: dirSourceFunc(dir, nil)})
	if err == nil || !strings.Contains(err.Error(), "10.0.0") || !strings.Contains(err.Error(), "9.9.9-test") {
		t.Fatalf("err = %v", err)
	}
	dirEmpty(t, stage)
}

func TestObtainDevCore(t *testing.T) {
	calls := 0
	_, err := Obtain(ObtainRequest{Name: "repo", CoreVersion: "dev", Arch: runtime.GOARCH, StageDir: t.TempDir(),
		Source: func() (Source, error) { calls++; return nil, ErrNoSource }})
	if err == nil || !strings.Contains(err.Error(), "development build: name a version") {
		t.Fatalf("err = %v", err)
	}
	if calls != 0 {
		t.Error("the source was consulted for a dev build without a version")
	}
}

func TestObtainNoSource(t *testing.T) {
	fakeEmbedded(t, "9.9.9-test", addonBytes, "rbt")
	_, err := Obtain(ObtainRequest{Name: "repo", CoreVersion: "9.9.9-test", Arch: runtime.GOARCH, StageDir: t.TempDir(),
		Source: func() (Source, error) { return nil, ErrNoSource }})
	if err != ErrNoSource {
		t.Fatalf("err = %v, want ErrNoSource unchanged", err)
	}
}

func TestObtainBadVersion(t *testing.T) {
	_, err := Obtain(ObtainRequest{Name: "repo", Version: "1 2", CoreVersion: "9.9.9-test", Arch: runtime.GOARCH,
		StageDir: t.TempDir(), Source: func() (Source, error) { t.Error("source consulted"); return nil, ErrNoSource }})
	if err == nil {
		t.Fatal("accepted an invalid version")
	}
}

// TestPlaceEmbeddedChecked: the embedded copy goes through the same staged,
// checked placement.
func TestPlaceEmbeddedChecked(t *testing.T) {
	fakeEmbedded(t, "9.9.9-test", addonBytes, "repo")
	l := testLayout(t)
	c, err := PlaceEmbeddedChecked("repo", l, okCheck("repo", "9.9.9-test"))
	if err != nil {
		t.Fatalf("PlaceEmbeddedChecked: %v", err)
	}
	if c.Source != SourceEmbedded || c.Version != "9.9.9-test" || c.SHA256 != sha(addonBytes) {
		t.Errorf("component = %+v", c)
	}
	if _, err := PlaceEmbeddedChecked("rbt", l, okCheck("rbt", "9.9.9-test")); !errors.Is(err, embedded.ErrNotEmbedded) {
		t.Errorf("rbt: err = %v", err)
	}
	if _, err := PlaceEmbeddedChecked("repo", l, okCheck("repo", "9.9.8-test")); err == nil {
		t.Error("a version other than the index's was placed")
	}
}
