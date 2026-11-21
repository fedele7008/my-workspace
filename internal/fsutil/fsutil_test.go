package fsutil

import (
	"bytes"
	"os"
	"path/filepath"
	"regexp"
	"sync"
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
