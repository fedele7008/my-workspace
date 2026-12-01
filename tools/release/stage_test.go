package main

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"

	"my-workspace/pkg/protocol"
)

const testVersion = "9.9.9-test"

// fakeBytes is the executable the stubbed buildAddon writes for an add-on and
// arch: fixed, distinct per add-on and arch, and large enough to compress.
func fakeBytes(name, goarch string) []byte {
	return bytes.Repeat([]byte("fake my-workspace-"+name+" for "+goarch+"\n"), 64)
}

// stubBuild replaces buildAddon and readManifest for one test. The build stub
// writes fakeBytes (no compiling); the manifest stub reports the add-on name
// taken from the executable's file name and the given version.
func stubBuild(t *testing.T, manifestVersion string) {
	t.Helper()
	oldBuild, oldRead := buildAddon, readManifest
	t.Cleanup(func() { buildAddon, readManifest = oldBuild, oldRead })
	buildAddon = func(_ context.Context, _, name, _, _, goarch, out string) error {
		return os.WriteFile(out, fakeBytes(name, goarch), 0o755)
	}
	readManifest = func(_ context.Context, exe string) (protocol.Manifest, error) {
		name := strings.TrimPrefix(filepath.Base(exe), "my-workspace-")
		return protocol.Manifest{
			Protocol: protocol.Version,
			Name:     name,
			Version:  manifestVersion,
			Summary:  name + " add-on",
		}, nil
	}
}

// runStageCapture runs the stage subcommand with os.Stderr redirected to a temp
// file and returns the exit status and what it printed.
func runStageCapture(t *testing.T, args ...string) (int, string) {
	t.Helper()
	f, err := os.CreateTemp(t.TempDir(), "stderr-*")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	old := os.Stderr
	os.Stderr = f
	code := runStage(args)
	os.Stderr = old
	out, err := os.ReadFile(f.Name())
	if err != nil {
		t.Fatal(err)
	}
	return code, string(out)
}

// listTree returns every path under root, relative to it.
func listTree(t *testing.T, root string) []string {
	t.Helper()
	var out []string
	err := filepath.WalkDir(root, func(p string, _ os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if p != root {
			rel, _ := filepath.Rel(root, p)
			out = append(out, rel)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// TestStageRefusesExample: the example add-on is never embedded; the run exits
// non-zero naming it and writes nothing under the root.
func TestStageRefusesExample(t *testing.T) {
	stubBuild(t, testVersion)
	root := t.TempDir()
	args := []string{"--version", testVersion, "--arch", "amd64", "--addons", "repo,example", "--root", root}
	code, stderr := runStageCapture(t, args...)
	if code == 0 {
		t.Fatalf("stage %q: exit 0, want non-zero", args)
	}
	if !strings.Contains(stderr, "example") {
		t.Fatalf("stage %q: stderr %q does not name the example add-on", args, stderr)
	}
	if got := listTree(t, root); len(got) != 0 {
		t.Fatalf("stage %q wrote %v, want nothing", args, got)
	}
}

// TestStageVersionMismatch: an add-on whose __manifest reports another version
// than --version is refused with both versions named, before any payload is
// written.
func TestStageVersionMismatch(t *testing.T) {
	stubBuild(t, "1.0.0")
	root := t.TempDir()
	args := []string{"--version", testVersion, "--arch", "amd64", "--addons", "repo", "--root", root}
	code, stderr := runStageCapture(t, args...)
	if code == 0 {
		t.Fatalf("stage %q: exit 0, want non-zero", args)
	}
	for _, want := range []string{"1.0.0", testVersion} {
		if !strings.Contains(stderr, want) {
			t.Fatalf("stage %q: stderr %q does not name version %q", args, stderr, want)
		}
	}
	if _, err := os.Stat(filepath.Join(root, "internal")); !os.IsNotExist(err) {
		t.Fatalf("stage %q: payload dir exists after a refused run (stat err %v)", args, err)
	}
}

// TestStageWritesIndex: index.json lists repo and rbt with the uncompressed
// sha256 and size and the .gz file names; each .gz gunzips to the built bytes;
// a stale .gz is removed; a second run gives byte-identical .gz files.
func TestStageWritesIndex(t *testing.T) {
	stubBuild(t, testVersion)
	root := t.TempDir()
	payload := filepath.Join(root, "internal", "embedded", "assets", "linux_amd64")
	if err := os.MkdirAll(payload, 0o755); err != nil {
		t.Fatal(err)
	}
	stale := filepath.Join(payload, "old.gz")
	if err := os.WriteFile(stale, []byte("stale"), 0o644); err != nil {
		t.Fatal(err)
	}
	args := []string{"--version", testVersion, "--arch", "amd64", "--addons", "rbt,repo", "--root", root}
	if code, stderr := runStageCapture(t, args...); code != 0 {
		t.Fatalf("stage %q: exit %d, stderr %q", args, code, stderr)
	}
	if _, err := os.Lstat(stale); !os.IsNotExist(err) {
		t.Fatalf("stale %s still present after stage (lstat err %v)", stale, err)
	}

	raw, err := os.ReadFile(filepath.Join(payload, "index.json"))
	if err != nil {
		t.Fatal(err)
	}
	var idx stagedIndex
	if err := json.Unmarshal(raw, &idx); err != nil {
		t.Fatalf("index.json: %v", err)
	}
	if idx.Schema != 1 || idx.Version != testVersion {
		t.Fatalf("index schema %d version %q, want 1 %q", idx.Schema, idx.Version, testVersion)
	}
	if len(idx.Addons) != 2 || idx.Addons[0].Name != "rbt" || idx.Addons[1].Name != "repo" {
		t.Fatalf("index add-ons %+v, want rbt then repo", idx.Addons)
	}
	first := map[string][]byte{}
	for _, e := range idx.Addons {
		want := fakeBytes(e.Name, "amd64")
		sum := sha256.Sum256(want)
		if e.SHA256 != hex.EncodeToString(sum[:]) || e.Size != int64(len(want)) {
			t.Errorf("%s: sha256 %s size %d, want the uncompressed %x %d", e.Name, e.SHA256, e.Size, sum, len(want))
		}
		if e.File != "my-workspace-"+e.Name+".gz" {
			t.Errorf("%s: file %q", e.Name, e.File)
		}
		if e.Version != testVersion || e.Protocol != protocol.Version {
			t.Errorf("%s: version %q protocol %d", e.Name, e.Version, e.Protocol)
		}
		gz, err := os.ReadFile(filepath.Join(payload, e.File))
		if err != nil {
			t.Fatal(err)
		}
		zr, err := gzip.NewReader(bytes.NewReader(gz))
		if err != nil {
			t.Fatalf("%s: %v", e.File, err)
		}
		got, err := io.ReadAll(zr)
		if err != nil {
			t.Fatalf("%s: %v", e.File, err)
		}
		if !bytes.Equal(got, want) {
			t.Errorf("%s does not gunzip to the built executable", e.File)
		}
		if zr.Header.Name != "" || !zr.Header.ModTime.IsZero() {
			t.Errorf("%s: gzip header name %q mtime %v, want empty", e.File, zr.Header.Name, zr.Header.ModTime)
		}
		first[e.File] = gz
		asset := filepath.Join(root, "build", "addons", "my-workspace-"+e.Name+"_"+testVersion+"_linux_amd64")
		if b, err := os.ReadFile(asset); err != nil || !bytes.Equal(b, want) {
			t.Errorf("release asset %s: err %v, equal %v", asset, err, bytes.Equal(b, want))
		}
	}
	if code, stderr := runStageCapture(t, args...); code != 0 {
		t.Fatalf("second stage %q: exit %d, stderr %q", args, code, stderr)
	}
	for file, gz := range first {
		again, err := os.ReadFile(filepath.Join(payload, file))
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(again, gz) {
			t.Errorf("%s differs between two runs", file)
		}
	}
	raw2, err := os.ReadFile(filepath.Join(payload, "index.json"))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(raw, raw2) {
		t.Errorf("index.json differs between two runs")
	}
}

// TestStageDefaultAddons: without --addons the payload embeds every shipped
// add-on: repo, rbt and kube (a new add-on joins the embed list, 04.2).
func TestStageDefaultAddons(t *testing.T) {
	stubBuild(t, testVersion)
	root := t.TempDir()
	args := []string{"--version", testVersion, "--arch", "amd64", "--root", root}
	if code, stderr := runStageCapture(t, args...); code != 0 {
		t.Fatalf("stage %q: exit %d, stderr %q", args, code, stderr)
	}
	raw, err := os.ReadFile(filepath.Join(root, "internal", "embedded", "assets", "linux_amd64", "index.json"))
	if err != nil {
		t.Fatal(err)
	}
	var idx stagedIndex
	if err := json.Unmarshal(raw, &idx); err != nil {
		t.Fatalf("index.json: %v", err)
	}
	var names []string
	for _, e := range idx.Addons {
		names = append(names, e.Name)
	}
	sort.Strings(names)
	if want := []string{"kube", "rbt", "repo"}; !reflect.DeepEqual(names, want) {
		t.Fatalf("stage %q embeds %q, want %q", args, names, want)
	}
}
