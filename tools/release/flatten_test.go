package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"my-workspace/internal/install"
)

// goreleaserDist writes a dist directory the way GoReleaser v2 leaves it for
// `archives.formats: [binary]`: each core in its build directory, artifacts.json
// naming the uploadable binary, and checksums.txt listing it by asset name.
// It returns the root (the directory GoReleaser ran in).
func goreleaserDist(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	type artifact struct {
		Name  string         `json:"name"`
		Path  string         `json:"path"`
		Type  string         `json:"type"`
		Extra map[string]any `json:"extra"`
	}
	var arts []artifact
	var sums []string
	for arch, dir := range map[string]string{"amd64": "core_linux_amd64_v1", "arm64": "core_linux_arm64_v8.0"} {
		rel := filepath.ToSlash(filepath.Join("dist", dir, "my-workspace"))
		b := elfBytes("core " + arch)
		if err := os.MkdirAll(filepath.Join(root, "dist", dir), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, rel), b, 0o755); err != nil {
			t.Fatal(err)
		}
		arts = append(arts,
			artifact{Name: "my-workspace", Path: rel, Type: "Binary", Extra: map[string]any{"ID": "core"}},
			artifact{Name: install.CoreAsset(arch), Path: rel, Type: "Binary",
				Extra: map[string]any{"Format": "binary", "ID": "core", "Checksum": "sha256:" + sha(b)}})
		sums = append(sums, fmt.Sprintf("%s  %s\n", sha(b), install.CoreAsset(arch)))
	}
	arts = append(arts, artifact{Name: "checksums.txt", Path: "dist/checksums.txt", Type: "Checksum"})
	sort.Strings(sums)
	js, err := json.Marshal(arts)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "dist", "artifacts.json"), js, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "dist", install.ChecksumsFile), []byte(strings.Join(sums, "")), 0o644); err != nil {
		t.Fatal(err)
	}
	return root
}

func runFlattenCapture(t *testing.T, args ...string) (int, string) {
	t.Helper()
	f, err := os.CreateTemp(t.TempDir(), "stderr-*")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	old := os.Stderr
	os.Stderr = f
	code := runFlatten(args)
	os.Stderr = old
	out, err := os.ReadFile(f.Name())
	if err != nil {
		t.Fatal(err)
	}
	return code, string(out)
}

func TestFlatten(t *testing.T) {
	t.Run("PlacesCores", func(t *testing.T) {
		root := goreleaserDist(t)
		args := []string{"--dist", filepath.Join(root, "dist"), "--root", root}
		if code, out := runFlattenCapture(t, args...); code != 0 {
			t.Fatalf("flatten %q: exit %d\n%s", args, code, out)
		}
		for _, arch := range install.Arches {
			p := filepath.Join(root, "dist", install.CoreAsset(arch))
			b, err := os.ReadFile(p)
			if err != nil {
				t.Fatal(err)
			}
			if string(b) != string(elfBytes("core "+arch)) {
				t.Errorf("%s: wrong content", p)
			}
			fi, err := os.Stat(p)
			if err != nil {
				t.Fatal(err)
			}
			if fi.Mode().Perm() != 0o755 {
				t.Errorf("%s: mode %v, want 0755", p, fi.Mode().Perm())
			}
		}
	})

	t.Run("ShaMismatch", func(t *testing.T) {
		root := goreleaserDist(t)
		p := filepath.Join(root, "dist", "core_linux_arm64_v8.0", "my-workspace")
		if err := os.WriteFile(p, []byte("tampered"), 0o755); err != nil {
			t.Fatal(err)
		}
		args := []string{"--dist", filepath.Join(root, "dist"), "--root", root}
		code, out := runFlattenCapture(t, args...)
		if code == 0 || !strings.Contains(out, install.CoreAsset("arm64")) {
			t.Fatalf("flatten %q: exit %d, want a failure naming %s:\n%s", args, code, install.CoreAsset("arm64"), out)
		}
		if _, err := os.Stat(filepath.Join(root, "dist", install.CoreAsset("arm64"))); err == nil {
			t.Error("a core that failed its checksum was left in dist")
		}
	})

	t.Run("RefusesPathOutsideDist", func(t *testing.T) {
		root := goreleaserDist(t)
		js := `[{"name":"my-workspace_linux_amd64","path":"../etc/passwd","type":"Binary","extra":{"Format":"binary"}}]`
		if err := os.WriteFile(filepath.Join(root, "dist", "artifacts.json"), []byte(js), 0o644); err != nil {
			t.Fatal(err)
		}
		args := []string{"--dist", filepath.Join(root, "dist"), "--root", root, "--arch", "amd64"}
		code, out := runFlattenCapture(t, args...)
		if code == 0 || !strings.Contains(out, "outside") {
			t.Fatalf("flatten %q: exit %d, want an outside-dist refusal:\n%s", args, code, out)
		}
	})

	t.Run("MissingArch", func(t *testing.T) {
		root := goreleaserDist(t)
		js := `[]`
		if err := os.WriteFile(filepath.Join(root, "dist", "artifacts.json"), []byte(js), 0o644); err != nil {
			t.Fatal(err)
		}
		args := []string{"--dist", filepath.Join(root, "dist"), "--root", root}
		code, out := runFlattenCapture(t, args...)
		if code == 0 || !strings.Contains(out, install.CoreAsset("amd64")) {
			t.Fatalf("flatten %q: exit %d, want a failure naming the missing core:\n%s", args, code, out)
		}
	})
}
