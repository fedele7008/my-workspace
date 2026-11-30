package fsutil

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

// TestWriteFileAtomicConcurrent: 8 writers, each with its own payload, race 8
// readers; every read equals exactly one complete payload (CONF-01).
func TestWriteFileAtomicConcurrent(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sub", "last-good.json")
	payloads := make([][]byte, 8)
	for i := range payloads {
		payloads[i] = bytes.Repeat([]byte{byte('a' + i)}, 64*1024)
	}
	if err := WriteFileAtomic(path, payloads[0], 0o600); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	stop := make(chan struct{})
	errs := make(chan string, 64)
	for i := range payloads {
		wg.Add(1)
		go func(p []byte) {
			defer wg.Done()
			for n := 0; n < 40; n++ {
				if err := WriteFileAtomic(path, p, 0o600); err != nil {
					errs <- "write: " + err.Error()
					return
				}
			}
		}(payloads[i])
	}
	var rg sync.WaitGroup
	for i := 0; i < 8; i++ {
		rg.Add(1)
		go func() {
			defer rg.Done()
			for {
				select {
				case <-stop:
					return
				default:
				}
				got, err := os.ReadFile(path)
				if err != nil {
					errs <- "read: " + err.Error()
					return
				}
				match := false
				for _, p := range payloads {
					if bytes.Equal(got, p) {
						match = true
						break
					}
				}
				if !match {
					errs <- "torn read"
					return
				}
			}
		}()
	}
	wg.Wait()
	close(stop)
	rg.Wait()
	close(errs)
	for e := range errs {
		t.Error(e)
	}
	// No temp files are left behind.
	ents, err := os.ReadDir(filepath.Dir(path))
	if err != nil {
		t.Fatal(err)
	}
	if len(ents) != 1 {
		t.Fatalf("directory holds %d entries, want only the target", len(ents))
	}
}

// TestWriteFileAtomicSkipIdentical: identical bytes skip the rename, so the
// inode (and mtime) stay the same.
func TestWriteFileAtomicSkipIdentical(t *testing.T) {
	path := filepath.Join(t.TempDir(), "f")
	if err := WriteFileAtomic(path, []byte("one"), 0o600); err != nil {
		t.Fatal(err)
	}
	old := time.Unix(1_000_000, 0)
	if err := os.Chtimes(path, old, old); err != nil {
		t.Fatal(err)
	}
	before, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := WriteFileAtomic(path, []byte("one"), 0o600); err != nil {
		t.Fatal(err)
	}
	after, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if !os.SameFile(before, after) || !after.ModTime().Equal(old) {
		t.Fatal("identical write replaced the file")
	}
	if err := WriteFileAtomic(path, []byte("two"), 0o600); err != nil {
		t.Fatal(err)
	}
	after2, _ := os.Stat(path)
	if os.SameFile(before, after2) {
		t.Fatal("different bytes did not replace the file")
	}
	if got, _ := os.ReadFile(path); string(got) != "two" {
		t.Fatalf("content = %q", got)
	}
}

// TestReadOwnedRegular: a regular owned file reads; a symlink and an oversize
// file are rejected. Permission bits are never relied on (the build stage runs
// as root).
func TestReadOwnedRegular(t *testing.T) {
	dir := t.TempDir()
	good := filepath.Join(dir, "good")
	if err := os.WriteFile(good, []byte("hello"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got, err := ReadOwnedRegular(good, 16); err != nil || string(got) != "hello" {
		t.Fatalf("good file: %q, %v", got, err)
	}
	link := filepath.Join(dir, "link")
	if err := os.Symlink(good, link); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadOwnedRegular(link, 16); err == nil {
		t.Fatal("symlink accepted")
	}
	if _, err := ReadOwnedRegular(good, 4); err == nil {
		t.Fatal("oversize file accepted")
	}
	if _, err := ReadOwnedRegular(dir, 16); err == nil {
		t.Fatal("directory accepted")
	}
	if _, err := ReadOwnedRegular(filepath.Join(dir, "missing"), 16); err == nil {
		t.Fatal("missing file accepted")
	}
}

// TestGCStale: only regular, own, prefixed files older than the threshold go.
// Mtimes are set with Chtimes; nothing relies on permission bits (the build
// stage runs as root).
func TestGCStale(t *testing.T) {
	dir := t.TempDir()
	touch := func(name string, age time.Duration) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
		ts := time.Now().Add(-age)
		if err := os.Chtimes(p, ts, ts); err != nil {
			t.Fatal(err)
		}
		return p
	}
	oldX := touch("mw.x", 25*time.Hour)
	freshY := touch("mw.y", time.Hour)
	oldForeign := touch("other.z", 25*time.Hour)

	// A symlink named mw.link pointing at an old file outside the prefix: the
	// link is not a regular file, so neither it nor its target may be removed.
	target := touch("target", 30*time.Hour)
	link := filepath.Join(dir, "mw.link")
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	// An old directory with the prefix is left alone.
	subdir := filepath.Join(dir, "mw.dir")
	if err := os.Mkdir(subdir, 0o700); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-48 * time.Hour)
	if err := os.Chtimes(subdir, old, old); err != nil {
		t.Fatal(err)
	}

	n, err := GCStale(dir, "mw.", 24*time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Errorf("removed %d files, want 1", n)
	}
	if _, err := os.Lstat(oldX); err == nil {
		t.Error("stale mw.x survived")
	}
	for _, p := range []string{freshY, oldForeign, target, link, subdir} {
		if _, err := os.Lstat(p); err != nil {
			t.Errorf("%s was removed: %v", p, err)
		}
	}
}

func TestGCStaleMissingDir(t *testing.T) {
	if n, err := GCStale(filepath.Join(t.TempDir(), "nope"), "mw.", time.Hour); err == nil || n != 0 {
		t.Fatalf("n=%d err=%v, want 0 and an error", n, err)
	}
}

// TestGCStaleMatching: only files whose whole name matches the pattern, with the
// exact permission bits, owned by us and old enough are removed.
func TestGCStaleMatching(t *testing.T) {
	dir := t.TempDir()
	re := regexp.MustCompile(`^mw\.[A-Za-z0-9]{8}$`)
	touch := func(name string, mode os.FileMode, age time.Duration) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(p, mode); err != nil {
			t.Fatal(err)
		}
		ts := time.Now().Add(-age)
		if err := os.Chtimes(p, ts, ts); err != nil {
			t.Fatal(err)
		}
		return p
	}
	stale := touch("mw.Ab3dE9xZ", 0o600, 48*time.Hour)
	keep := []string{
		touch("mw.Fr3shAbc", 0o600, time.Hour),
		touch("mw.log", 0o600, 48*time.Hour),
		touch("mw.Ab3dE9xZZ", 0o600, 48*time.Hour),
		touch("xmw.Ab3dE9xZ", 0o600, 48*time.Hour),
		touch("mw.Mode0644", 0o644, 48*time.Hour),
	}
	n, err := GCStaleMatching(dir, re, 0o600, 24*time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Errorf("removed %d files, want 1", n)
	}
	if _, err := os.Lstat(stale); err == nil {
		t.Error("stale matching file survived")
	}
	for _, p := range keep {
		if _, err := os.Lstat(p); err != nil {
			t.Errorf("%s was removed: %v", p, err)
		}
	}
	if _, err := GCStaleMatching(dir, nil, 0o600, time.Hour); err == nil {
		t.Error("nil pattern accepted")
	}
}

// failingReader yields some bytes, then an error, like a gunzip that hits a
// corrupt block halfway.
type failingReader struct{ sent bool }

func (f *failingReader) Read(p []byte) (int, error) {
	if !f.sent {
		f.sent = true
		return copy(p, "partial new content"), nil
	}
	return 0, errors.New("read failed")
}

// TestInstallFile pins the placement contract of an installed executable
// (T-04.2-02): missing folders are created 0755 and the file gets the given
// mode; a symlink at dst is replaced by a regular file without writing through
// it; a failing reader leaves no temp file and the old dst intact. Modes are
// read back with Stat, never relied on for access (the Docker build stage runs
// as root).
func TestInstallFile(t *testing.T) {
	old := syscall.Umask(0o022)
	t.Cleanup(func() { syscall.Umask(old) })

	t.Run("creates folders and sets mode", func(t *testing.T) {
		base := t.TempDir()
		dst := filepath.Join(base, "a", "b", "bin", "my-workspace")
		data := []byte("#!/bin/sh\necho new\n")
		if err := InstallFile(dst, bytes.NewReader(data), 0o755); err != nil {
			t.Fatalf("InstallFile(%s): %v", dst, err)
		}
		for _, d := range []string{"a", "a/b", "a/b/bin"} {
			fi, err := os.Stat(filepath.Join(base, d))
			if err != nil {
				t.Fatal(err)
			}
			if !fi.IsDir() || fi.Mode().Perm() != 0o755 {
				t.Errorf("%s: mode %v, want a 0755 directory", d, fi.Mode())
			}
		}
		fi, err := os.Lstat(dst)
		if err != nil {
			t.Fatal(err)
		}
		if !fi.Mode().IsRegular() || fi.Mode().Perm() != 0o755 {
			t.Errorf("dst mode %v, want a regular 0755 file", fi.Mode())
		}
		if got, _ := os.ReadFile(dst); !bytes.Equal(got, data) {
			t.Errorf("dst holds %q, want %q", got, data)
		}
		// A second install with another mode replaces content and mode.
		if err := InstallFile(dst, strings.NewReader("v2"), 0o644); err != nil {
			t.Fatal(err)
		}
		fi, err = os.Lstat(dst)
		if err != nil {
			t.Fatal(err)
		}
		if fi.Mode().Perm() != 0o644 {
			t.Errorf("reinstalled dst mode %v, want 0644", fi.Mode())
		}
		if got, _ := os.ReadFile(dst); string(got) != "v2" {
			t.Errorf("reinstalled dst holds %q, want v2", got)
		}
		assertNoTemp(t, filepath.Dir(dst))
	})

	t.Run("replaces a symlink without following it", func(t *testing.T) {
		base := t.TempDir()
		target := filepath.Join(base, "elsewhere", "victim")
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(target, []byte("victim content"), 0o600); err != nil {
			t.Fatal(err)
		}
		dst := filepath.Join(base, "bin", "my-workspace-repo")
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(target, dst); err != nil {
			t.Fatal(err)
		}
		if err := InstallFile(dst, strings.NewReader("installed"), 0o755); err != nil {
			t.Fatalf("InstallFile(%s): %v", dst, err)
		}
		fi, err := os.Lstat(dst)
		if err != nil {
			t.Fatal(err)
		}
		if !fi.Mode().IsRegular() {
			t.Fatalf("dst mode %v, want a regular file in place of the symlink", fi.Mode())
		}
		if got, _ := os.ReadFile(dst); string(got) != "installed" {
			t.Errorf("dst holds %q, want installed", got)
		}
		got, err := os.ReadFile(target)
		if err != nil || string(got) != "victim content" {
			t.Errorf("symlink target changed: %q, err %v", got, err)
		}
		if tfi, err := os.Stat(target); err != nil || tfi.Mode().Perm() != 0o600 {
			t.Errorf("symlink target mode changed: %v, err %v", tfi.Mode(), err)
		}
		assertNoTemp(t, filepath.Dir(dst))
	})

	t.Run("failing reader leaves old dst and no temp", func(t *testing.T) {
		base := t.TempDir()
		dst := filepath.Join(base, "my-workspace")
		if err := os.WriteFile(dst, []byte("old"), 0o755); err != nil {
			t.Fatal(err)
		}
		err := InstallFile(dst, &failingReader{}, 0o755)
		if err == nil {
			t.Fatal("InstallFile with a failing reader returned nil")
		}
		if got, _ := os.ReadFile(dst); string(got) != "old" {
			t.Errorf("dst holds %q after a failed install, want old", got)
		}
		assertNoTemp(t, base)
	})

	t.Run("failing reader into a new dir leaves no dst", func(t *testing.T) {
		base := t.TempDir()
		dst := filepath.Join(base, "bin", "my-workspace")
		if err := InstallFile(dst, &failingReader{}, 0o755); err == nil {
			t.Fatal("InstallFile with a failing reader returned nil")
		}
		if _, err := os.Lstat(dst); !os.IsNotExist(err) {
			t.Errorf("dst exists after a failed install (lstat err %v)", err)
		}
		assertNoTemp(t, filepath.Dir(dst))
	})
}

// assertNoTemp fails if dir holds a leftover InstallFile temp file.
func assertNoTemp(t *testing.T, dir string) {
	t.Helper()
	ents, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range ents {
		if strings.Contains(e.Name(), ".tmp-") {
			t.Errorf("leftover temp file %s in %s", e.Name(), dir)
		}
	}
}

// TestMkdirAllShared: folders the call creates are 0755 whatever the umask, so a
// root install under umask 077 does not make the shared add-on or bin dir
// unreadable to everyone else (A-WR-03); a folder that already existed keeps its
// mode.
func TestMkdirAllShared(t *testing.T) {
	old := syscall.Umask(0o077)
	t.Cleanup(func() { syscall.Umask(old) })

	base := t.TempDir()
	pre := filepath.Join(base, "pre")
	if err := os.Mkdir(pre, 0o700); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(pre, "lib", "my-workspace", "addons")
	if err := MkdirAllShared(dir, 0o755); err != nil {
		t.Fatalf("MkdirAllShared: %v", err)
	}
	for _, d := range []string{"lib", "lib/my-workspace", "lib/my-workspace/addons"} {
		fi, err := os.Stat(filepath.Join(pre, d))
		if err != nil {
			t.Fatal(err)
		}
		if !fi.IsDir() || fi.Mode().Perm() != 0o755 {
			t.Errorf("%s: mode %v, want a 0755 directory", d, fi.Mode())
		}
	}
	if fi, _ := os.Stat(pre); fi.Mode().Perm() != 0o700 {
		t.Errorf("an existing folder changed to %v", fi.Mode())
	}
	// Idempotent, and an existing dir is left as it is.
	if err := os.Chmod(dir, 0o750); err != nil {
		t.Fatal(err)
	}
	if err := MkdirAllShared(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if fi, _ := os.Stat(dir); fi.Mode().Perm() != 0o750 {
		t.Errorf("an existing dir changed to %v", fi.Mode())
	}
	// A file in the way is an error.
	f := filepath.Join(base, "file")
	if err := os.WriteFile(f, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := MkdirAllShared(filepath.Join(f, "x"), 0o755); err == nil {
		t.Error("a file in the way: want an error")
	}
}

// TestInstallFileUmask: InstallFile's new folders are 0755 under umask 077 too.
func TestInstallFileUmask(t *testing.T) {
	old := syscall.Umask(0o077)
	t.Cleanup(func() { syscall.Umask(old) })
	base := t.TempDir()
	dst := filepath.Join(base, "p", "bin", "my-workspace")
	if err := InstallFile(dst, strings.NewReader("x"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, d := range []string{"p", "p/bin"} {
		if fi, _ := os.Stat(filepath.Join(base, d)); fi.Mode().Perm() != 0o755 {
			t.Errorf("%s: mode %v, want 0755", d, fi.Mode())
		}
	}
}

// TestGCStaleDirs: only directories whose whole name matches the pattern, with
// the exact permission bits, owned by us and old enough are removed, with their
// content; files, symlinks and everything else stay (A-WR-01).
func TestGCStaleDirs(t *testing.T) {
	dir := t.TempDir()
	re := regexp.MustCompile(`^\.stage-[0-9]+$`)
	mk := func(name string, mode os.FileMode, age time.Duration) string {
		p := filepath.Join(dir, name)
		if err := os.Mkdir(p, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(p, "payload"), []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(p, mode); err != nil {
			t.Fatal(err)
		}
		ts := time.Now().Add(-age)
		if err := os.Chtimes(p, ts, ts); err != nil {
			t.Fatal(err)
		}
		return p
	}
	stale := mk(".stage-123", 0o700, 48*time.Hour)
	keep := []string{
		mk(".stage-456", 0o700, time.Minute),
		mk(".stage-abc", 0o700, 48*time.Hour),
		mk("x.stage-789", 0o700, 48*time.Hour),
		mk(".stage-111", 0o755, 48*time.Hour),
	}
	file := filepath.Join(dir, ".stage-222")
	if err := os.WriteFile(file, []byte("x"), 0o700); err != nil {
		t.Fatal(err)
	}
	ts := time.Now().Add(-48 * time.Hour)
	if err := os.Chtimes(file, ts, ts); err != nil {
		t.Fatal(err)
	}
	outside := t.TempDir()
	link := filepath.Join(dir, ".stage-333")
	if err := os.Symlink(outside, link); err != nil {
		t.Fatal(err)
	}
	keep = append(keep, file, link)

	n, err := GCStaleDirs(dir, re, 0o700, 24*time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Errorf("removed %d dirs, want 1", n)
	}
	if _, err := os.Lstat(stale); err == nil {
		t.Error("stale matching dir survived")
	}
	for _, p := range keep {
		if _, err := os.Lstat(p); err != nil {
			t.Errorf("%s was removed: %v", p, err)
		}
	}
	if _, err := os.Stat(outside); err != nil {
		t.Errorf("a symlink's target was removed: %v", err)
	}
	if _, err := GCStaleDirs(dir, nil, 0o700, time.Hour); err == nil {
		t.Error("nil pattern accepted")
	}
	if _, err := GCStaleDirs(filepath.Join(dir, "nope"), re, 0o700, time.Hour); err == nil {
		t.Error("a missing dir: want an error")
	}
}
