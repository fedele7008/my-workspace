package install

import (
	"bytes"
	"errors"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"syscall"
	"testing"

	"my-workspace/pkg/protocol"
)

const addonBytes = "#!/bin/sh\necho fake add-on\n"

func opener(body string) func() (io.ReadCloser, error) {
	return func() (io.ReadCloser, error) { return io.NopCloser(strings.NewReader(body)), nil }
}

func okCheck(name, version string) func(string) (protocol.Manifest, error) {
	return func(string) (protocol.Manifest, error) {
		return protocol.Manifest{Name: name, Version: version, Protocol: protocol.Version}, nil
	}
}

// noStage fails when a .mw-stage- folder is left in dir.
func noStage(t *testing.T, dir string) {
	t.Helper()
	ents, err := os.ReadDir(dir)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	for _, e := range ents {
		if strings.HasPrefix(e.Name(), ".mw-stage-") {
			t.Errorf("staging folder %s left behind", e.Name())
		}
	}
}

func placeReq(l Layout, body string, check func(string) (protocol.Manifest, error)) PlaceRequest {
	return PlaceRequest{
		Name: "repo", Open: opener(body), WantSHA: sha(body), Layout: l,
		Check: check, WantVersion: "9.9.9-test", Source: SourceEmbedded,
	}
}

func TestPlaceAddonOK(t *testing.T) {
	l := testLayout(t)
	var seen string
	var seenMode os.FileMode
	check := func(p string) (protocol.Manifest, error) {
		seen = p
		if fi, err := os.Stat(p); err == nil {
			seenMode = fi.Mode().Perm()
		}
		return okCheck("repo", "9.9.9-test")(p)
	}
	c, err := PlaceAddon(placeReq(l, addonBytes, check))
	if err != nil {
		t.Fatalf("PlaceAddon: %v", err)
	}
	dst := l.AddonPath("repo")
	fi, err := os.Stat(dst)
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode().Perm() != 0o755 {
		t.Errorf("mode = %v", fi.Mode())
	}
	if b, _ := os.ReadFile(dst); string(b) != addonBytes {
		t.Errorf("content = %q", b)
	}
	if filepath.Base(seen) != "my-workspace-repo" || !strings.HasPrefix(filepath.Base(filepath.Dir(seen)), ".mw-stage-") ||
		filepath.Dir(filepath.Dir(seen)) != l.AddonDir {
		t.Errorf("Check ran on %s, want <AddonDir>/.mw-stage-*/my-workspace-repo", seen)
	}
	if seenMode != 0o755 {
		t.Errorf("Check saw mode %v, want 0755", seenMode)
	}
	noStage(t, l.AddonDir)
	if c.Version != "9.9.9-test" || c.Path != dst || c.SHA256 != sha(addonBytes) || c.Source != SourceEmbedded ||
		c.Protocol != protocol.Version || c.InstalledAt.IsZero() || c.OS == "" || c.Arch == "" {
		t.Errorf("component = %+v", c)
	}
}

func TestPlaceAddonMismatch(t *testing.T) {
	l := testLayout(t)
	writeFile(t, l.AddonPath("repo"), "old add-on", 0o755)
	called := false
	r := placeReq(l, addonBytes, func(string) (protocol.Manifest, error) {
		called = true
		return protocol.Manifest{}, nil
	})
	r.WantSHA = sha("something else")
	_, err := PlaceAddon(r)
	if err == nil || !strings.Contains(err.Error(), "checksum mismatch") {
		t.Fatalf("err = %v, want checksum mismatch", err)
	}
	if called {
		t.Error("the add-on was run although its checksum did not match")
	}
	if b, _ := os.ReadFile(l.AddonPath("repo")); string(b) != "old add-on" {
		t.Errorf("the old add-on changed: %q", b)
	}
	noStage(t, l.AddonDir)
}

func TestPlaceAddonTooLarge(t *testing.T) {
	l := testLayout(t)
	r := placeReq(l, addonBytes, okCheck("repo", "9.9.9-test"))
	r.MaxBytes = 4
	if _, err := PlaceAddon(r); err == nil || !strings.Contains(err.Error(), "larger than") {
		t.Fatalf("err = %v", err)
	}
	if _, err := os.Lstat(l.AddonPath("repo")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("an oversize add-on was placed")
	}
	noStage(t, l.AddonDir)
}

func TestPlaceAddonWrongManifest(t *testing.T) {
	cases := map[string]protocol.Manifest{
		"name":     {Name: "rbt", Version: "9.9.9-test", Protocol: 1},
		"protocol": {Name: "repo", Version: "9.9.9-test", Protocol: 2},
		"version":  {Name: "repo", Version: "9.9.8-test", Protocol: 1},
	}
	for what, m := range cases {
		t.Run(what, func(t *testing.T) {
			l := testLayout(t)
			writeFile(t, l.AddonPath("repo"), "old add-on", 0o755)
			_, err := PlaceAddon(placeReq(l, addonBytes, func(string) (protocol.Manifest, error) { return m, nil }))
			if err == nil {
				t.Fatal("placed an add-on whose manifest does not match")
			}
			if b, _ := os.ReadFile(l.AddonPath("repo")); string(b) != "old add-on" {
				t.Errorf("the old add-on changed: %q", b)
			}
			noStage(t, l.AddonDir)
		})
	}
	t.Run("check error", func(t *testing.T) {
		l := testLayout(t)
		_, err := PlaceAddon(placeReq(l, addonBytes, func(string) (protocol.Manifest, error) {
			return protocol.Manifest{}, errors.New("boom")
		}))
		if err == nil || !strings.Contains(err.Error(), "boom") {
			t.Fatalf("err = %v", err)
		}
		if _, err := os.Lstat(l.AddonPath("repo")); !errors.Is(err, os.ErrNotExist) {
			t.Error("placed although the check failed")
		}
		noStage(t, l.AddonDir)
	})
}

func TestPlaceAddonETXTBSY(t *testing.T) {
	l := testLayout(t)
	n := 0
	check := func(p string) (protocol.Manifest, error) {
		n++
		if n <= 2 {
			return protocol.Manifest{}, &os.PathError{Op: "fork/exec", Path: p, Err: syscall.ETXTBSY}
		}
		return okCheck("repo", "9.9.9-test")(p)
	}
	if _, err := PlaceAddon(placeReq(l, addonBytes, check)); err != nil {
		t.Fatalf("PlaceAddon: %v", err)
	}
	if n != 3 {
		t.Errorf("Check ran %d times, want 3", n)
	}
	if b, _ := os.ReadFile(l.AddonPath("repo")); string(b) != addonBytes {
		t.Errorf("content = %q", b)
	}
}

func TestPlaceAddonReplacesSymlink(t *testing.T) {
	l := testLayout(t)
	other := filepath.Join(t.TempDir(), "elsewhere")
	writeFile(t, other, "keep me", 0o755)
	if err := os.MkdirAll(l.AddonDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(other, l.AddonPath("repo")); err != nil {
		t.Fatal(err)
	}
	if _, err := PlaceAddon(placeReq(l, addonBytes, okCheck("repo", "9.9.9-test"))); err != nil {
		t.Fatalf("PlaceAddon: %v", err)
	}
	if fi, _ := os.Lstat(l.AddonPath("repo")); !fi.Mode().IsRegular() {
		t.Errorf("target is %v, want a regular file", fi.Mode())
	}
	if b, _ := os.ReadFile(other); string(b) != "keep me" {
		t.Errorf("written through the symlink: %q", b)
	}
}

func TestRemoveAddon(t *testing.T) {
	managed := t.TempDir()
	other := t.TempDir()
	dirs := []string{managed}

	writeFile(t, filepath.Join(managed, "my-workspace-repo"), "x", 0o755)
	p, err := RemoveAddon("repo", dirs)
	if err != nil || p != filepath.Join(managed, "my-workspace-repo") {
		t.Fatalf("RemoveAddon(repo) = %q, %v", p, err)
	}
	if _, err := os.Lstat(p); !errors.Is(err, os.ErrNotExist) {
		t.Error("regular file not removed")
	}

	target := filepath.Join(other, "real")
	writeFile(t, target, "real", 0o755)
	if err := os.Symlink(target, filepath.Join(managed, "my-workspace-link")); err != nil {
		t.Fatal(err)
	}
	if _, err := RemoveAddon("link", dirs); err != nil {
		t.Fatalf("RemoveAddon(link): %v", err)
	}
	if _, err := os.Lstat(filepath.Join(managed, "my-workspace-link")); !errors.Is(err, os.ErrNotExist) {
		t.Error("symlink not removed")
	}
	if b, _ := os.ReadFile(target); string(b) != "real" {
		t.Error("the symlink's target was touched")
	}

	writeFile(t, filepath.Join(other, "my-workspace-rbt"), "x", 0o755)
	_, err = RemoveAddon("rbt", dirs)
	if err == nil || !strings.Contains(err.Error(), "not managed by my-workspace") || !errors.Is(err, ErrNotManaged) {
		t.Errorf("PATH-only add-on: err = %v", err)
	}
	if _, err := os.Stat(filepath.Join(other, "my-workspace-rbt")); err != nil {
		t.Error("an add-on outside the managed dirs was removed")
	}

	if err := os.MkdirAll(filepath.Join(managed, "my-workspace-kube"), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := RemoveAddon("kube", dirs); err == nil {
		t.Error("a directory was accepted")
	}
	if _, err := os.Stat(filepath.Join(managed, "my-workspace-kube")); err != nil {
		t.Error("the directory was removed")
	}

	for _, bad := range []string{"", "../x", "Repo", "a/b"} {
		if _, err := RemoveAddon(bad, dirs); err == nil {
			t.Errorf("name %q accepted", bad)
		}
	}
}

// TestRemoveAddonPartial: when the add-on is in two managed dirs and removing the
// second copy fails, the first is gone and the error says so: the returned path
// is the first removed and the error is a *PartialRemoveError naming what was
// removed and what stayed (A-WR-06). The failure of the first copy does not stop
// the second from being removed.
func TestRemoveAddonPartial(t *testing.T) {
	a, b := t.TempDir(), t.TempDir()
	pa, pb := filepath.Join(a, "my-workspace-repo"), filepath.Join(b, "my-workspace-repo")
	writeFile(t, pa, "x", 0o755)
	writeFile(t, pb, "x", 0o755)
	old := removeFile
	t.Cleanup(func() { removeFile = old })

	removeFile = func(p string) error {
		if p == pb {
			return &os.PathError{Op: "remove", Path: p, Err: syscall.EACCES}
		}
		return os.Remove(p)
	}
	got, err := RemoveAddon("repo", []string{a, b})
	if got != pa {
		t.Errorf("returned path = %q, want the removed %q", got, pa)
	}
	var pe *PartialRemoveError
	if !errors.As(err, &pe) {
		t.Fatalf("err = %v, want a *PartialRemoveError", err)
	}
	if !reflect.DeepEqual(pe.Removed, []string{pa}) || !reflect.DeepEqual(pe.Remaining, []string{pb}) {
		t.Errorf("Removed = %q, Remaining = %q", pe.Removed, pe.Remaining)
	}
	if !errors.Is(err, syscall.EACCES) {
		t.Errorf("err does not wrap the cause: %v", err)
	}
	for _, want := range []string{pa, pb, "permission denied"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("message %q lacks %q", err, want)
		}
	}
	if _, err := os.Lstat(pa); !errors.Is(err, os.ErrNotExist) {
		t.Error("the first copy stayed")
	}

	// The first copy failing does not keep the second from going.
	writeFile(t, pa, "x", 0o755)
	removeFile = func(p string) error {
		if p == pa {
			return &os.PathError{Op: "remove", Path: p, Err: syscall.EACCES}
		}
		return os.Remove(p)
	}
	got, err = RemoveAddon("repo", []string{a, b})
	if got != pb || !errors.As(err, &pe) || !reflect.DeepEqual(pe.Removed, []string{pb}) || !reflect.DeepEqual(pe.Remaining, []string{pa}) {
		t.Errorf("got %q, %v", got, err)
	}

	// Nothing removed: a plain failure, no path.
	writeFile(t, pb, "x", 0o755)
	removeFile = func(p string) error { return &os.PathError{Op: "remove", Path: p, Err: syscall.EACCES} }
	got, err = RemoveAddon("repo", []string{a, b})
	if got != "" || err == nil || errors.As(err, &pe) {
		t.Errorf("nothing removed: got %q, %v; want no path and a plain error", got, err)
	}
}

func TestInventory(t *testing.T) {
	a := t.TempDir()
	b := t.TempDir()
	log := filepath.Join(t.TempDir(), "ran")
	ran := "#!/bin/sh\necho ran >> " + log + "\n"
	writeFile(t, filepath.Join(a, "my-workspace-rbt"), ran, 0o755)
	writeFile(t, filepath.Join(a, "my-workspace-repo"), ran, 0o755)
	writeFile(t, filepath.Join(a, "my-workspace-noexec"), ran, 0o644)
	writeFile(t, filepath.Join(a, "my-workspace-Bad"), ran, 0o755)
	writeFile(t, filepath.Join(a, "my-workspace"), ran, 0o755)
	writeFile(t, filepath.Join(a, "other"), ran, 0o755)
	if err := os.MkdirAll(filepath.Join(a, "my-workspace-dir"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(a, ".mw-stage-123"), 0o700); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(a, ".mw-stage-123", "my-workspace-half"), ran, 0o755)
	writeFile(t, filepath.Join(b, "my-workspace-kube"), ran, 0o755)

	got := Inventory([]string{a, b, filepath.Join(b, "missing")})
	want := []Found{
		{Name: "kube", Path: filepath.Join(b, "my-workspace-kube")},
		{Name: "rbt", Path: filepath.Join(a, "my-workspace-rbt")},
		{Name: "repo", Path: filepath.Join(a, "my-workspace-repo")},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("Inventory = %+v\nwant %+v", got, want)
	}
	if b, err := os.ReadFile(log); err == nil || len(bytes.TrimSpace(b)) > 0 {
		t.Errorf("Inventory executed an add-on")
	}
}

func TestManagedDirs(t *testing.T) {
	l := testLayout(t)
	if got := ManagedDirs(l); !reflect.DeepEqual(got, []string{l.AddonDir}) {
		t.Errorf("default prefix: %v", got)
	}
	l2, err := ResolveLayout(l.Prefix, func(k string) string {
		if k == "MW_ADDON_DIR" {
			return "/elsewhere/addons"
		}
		return ""
	})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"/elsewhere/addons", filepath.Join(l.Prefix, "lib", "my-workspace", "addons")}
	if got := ManagedDirs(l2); !reflect.DeepEqual(got, want) {
		t.Errorf("MW_ADDON_DIR: %v, want %v", got, want)
	}
}

// TestPlaceAddonDirModeUmask: the add-on dir PlaceAddon creates is 0755 even under
// umask 077, so a root install does not hide the shared dir from other users
// (A-WR-03).
func TestPlaceAddonDirModeUmask(t *testing.T) {
	old := syscall.Umask(0o077)
	t.Cleanup(func() { syscall.Umask(old) })
	base := t.TempDir()
	l := Layout{AddonDir: filepath.Join(base, "lib", "my-workspace", "addons")}
	if _, err := PlaceAddon(placeReq(l, addonBytes, okCheck("repo", "9.9.9-test"))); err != nil {
		t.Fatalf("PlaceAddon: %v", err)
	}
	for _, d := range []string{"lib", "lib/my-workspace", "lib/my-workspace/addons"} {
		fi, err := os.Stat(filepath.Join(base, d))
		if err != nil {
			t.Fatal(err)
		}
		if fi.Mode().Perm() != 0o755 {
			t.Errorf("%s: mode %v, want 0755", d, fi.Mode().Perm())
		}
	}
	noStage(t, l.AddonDir)
}
