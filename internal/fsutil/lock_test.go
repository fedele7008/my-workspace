package fsutil

import (
	"errors"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gofrs/flock"
)

const testMax = 1 << 20

// listDir returns the sorted entry names of dir.
func listDir(t *testing.T, dir string) []string {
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

func replaceWith(s string) func([]byte) ([]byte, error) {
	return func([]byte) ([]byte, error) { return []byte(s), nil }
}

// TestUpdateFileSymlink (CONF-03): through a relative, an absolute and a dangling
// symlink the target file is replaced, the link stays a link, the lock file sits
// beside the target and no temp file is left in either directory.
func TestUpdateFileSymlink(t *testing.T) {
	cases := []struct {
		name  string
		setup func(cfg, dots string) (target string)
	}{
		{"relative", func(cfg, dots string) string {
			target := filepath.Join(dots, "repo.yaml")
			must(t, os.WriteFile(target, []byte("old\n"), 0o600))
			rel, err := filepath.Rel(cfg, target)
			must(t, err)
			must(t, os.Symlink(rel, filepath.Join(cfg, "repo.yaml")))
			return target
		}},
		{"absolute", func(cfg, dots string) string {
			target := filepath.Join(dots, "repo.yaml")
			must(t, os.WriteFile(target, []byte("old\n"), 0o600))
			must(t, os.Symlink(target, filepath.Join(cfg, "repo.yaml")))
			return target
		}},
		{"dangling", func(cfg, dots string) string {
			target := filepath.Join(dots, "repo.yaml") // never created
			must(t, os.Symlink(target, filepath.Join(cfg, "repo.yaml")))
			return target
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			cfg, dots := filepath.Join(root, "cfg"), filepath.Join(root, "dots")
			must(t, os.MkdirAll(cfg, 0o755))
			must(t, os.MkdirAll(dots, 0o755))
			target := tc.setup(cfg, dots)
			link := filepath.Join(cfg, "repo.yaml")

			if err := UpdateFile(link, 0o600, testMax, replaceWith("new\n")); err != nil {
				t.Fatal(err)
			}
			fi, err := os.Lstat(link)
			must(t, err)
			if fi.Mode()&os.ModeSymlink == 0 {
				t.Fatalf("link was replaced by a regular file (mode %v)", fi.Mode())
			}
			got, err := os.ReadFile(target)
			must(t, err)
			if string(got) != "new\n" {
				t.Fatalf("target = %q, want %q", got, "new\n")
			}
			if names := listDir(t, dots); strings.Join(names, ",") != ".repo.yaml.lock,repo.yaml" {
				t.Errorf("target directory holds %v, want the data file and its lock only", names)
			}
			if names := listDir(t, cfg); strings.Join(names, ",") != "repo.yaml" {
				t.Errorf("link directory holds %v, want only the link", names)
			}
		})
	}
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// TestUpdateFileLockTimeout (T-02-39): a lock held elsewhere yields an error
// wrapping ErrLockTimeout that names the lock file, in about LockTimeout, and the
// data file is untouched.
func TestUpdateFileLockTimeout(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "repo.yaml")
	must(t, os.WriteFile(path, []byte("keep\n"), 0o600))
	lockPath := filepath.Join(dir, ".repo.yaml.lock")
	holder := flock.New(lockPath)
	if err := holder.Lock(); err != nil {
		t.Fatal(err)
	}
	defer holder.Unlock()

	old := LockTimeout
	LockTimeout = 200 * time.Millisecond
	t.Cleanup(func() { LockTimeout = old })

	called := false
	start := time.Now()
	err := UpdateFile(path, 0o600, testMax, func([]byte) ([]byte, error) {
		called = true
		return []byte("changed\n"), nil
	})
	elapsed := time.Since(start)
	if !errors.Is(err, ErrLockTimeout) {
		t.Fatalf("err = %v, want ErrLockTimeout", err)
	}
	if !strings.Contains(err.Error(), lockPath) {
		t.Errorf("error %q does not name the lock file %s", err, lockPath)
	}
	if called {
		t.Error("fn ran without the lock")
	}
	if elapsed > 3*time.Second {
		t.Errorf("waited %v, the timeout is 200ms", elapsed)
	}
	got, _ := os.ReadFile(path)
	if string(got) != "keep\n" {
		t.Errorf("data file = %q, want it unchanged", got)
	}
}

// TestUpdateFileUnchangedAndError: returning the old bytes writes nothing (mtime
// kept), returning an error writes nothing, and an existing file keeps its mode.
func TestUpdateFileUnchangedAndError(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "repo.yaml")
	must(t, os.WriteFile(path, []byte("content\n"), 0o640))
	must(t, os.Chmod(path, 0o640)) // umask-proof
	past := time.Now().Add(-48 * time.Hour).Truncate(time.Second)
	must(t, os.Chtimes(path, past, past))

	t.Run("same bytes", func(t *testing.T) {
		err := UpdateFile(path, 0o600, testMax, func(old []byte) ([]byte, error) { return old, nil })
		must(t, err)
		fi, err := os.Stat(path)
		must(t, err)
		if !fi.ModTime().Equal(past) {
			t.Errorf("mtime = %v, want %v (a no-change update must not write)", fi.ModTime(), past)
		}
	})
	t.Run("equal copy of the bytes", func(t *testing.T) {
		err := UpdateFile(path, 0o600, testMax, replaceWith("content\n"))
		must(t, err)
		fi, _ := os.Stat(path)
		if !fi.ModTime().Equal(past) {
			t.Errorf("mtime = %v, want %v", fi.ModTime(), past)
		}
	})
	t.Run("fn error", func(t *testing.T) {
		boom := errors.New("boom")
		err := UpdateFile(path, 0o600, testMax, func([]byte) ([]byte, error) { return []byte("x"), boom })
		if !errors.Is(err, boom) {
			t.Fatalf("err = %v, want boom", err)
		}
		got, _ := os.ReadFile(path)
		if string(got) != "content\n" {
			t.Errorf("file = %q after an fn error", got)
		}
	})
	t.Run("keeps mode", func(t *testing.T) {
		must(t, UpdateFile(path, 0o600, testMax, replaceWith("changed\n")))
		fi, err := os.Stat(path)
		must(t, err)
		if fi.Mode().Perm() != 0o640 {
			t.Errorf("mode = %v, want 0640 kept", fi.Mode().Perm())
		}
		got, _ := os.ReadFile(path)
		if string(got) != "changed\n" {
			t.Errorf("file = %q", got)
		}
	})
	t.Run("new file uses perm", func(t *testing.T) {
		np := filepath.Join(dir, "new.yaml")
		must(t, UpdateFile(np, 0o600, testMax, replaceWith("fresh\n")))
		fi, err := os.Stat(np)
		must(t, err)
		if fi.Mode().Perm() != 0o600 {
			t.Errorf("mode = %v, want 0600", fi.Mode().Perm())
		}
	})
	t.Run("missing file with empty result", func(t *testing.T) {
		np := filepath.Join(dir, "never.yaml")
		must(t, UpdateFile(np, 0o600, testMax, func(old []byte) ([]byte, error) { return nil, nil }))
		if _, err := os.Stat(np); err == nil {
			t.Error("an empty result created the file")
		}
	})
	if names := listDir(t, dir); strings.Join(names, ",") != ".never.yaml.lock,.new.yaml.lock,.repo.yaml.lock,new.yaml,repo.yaml" {
		t.Errorf("directory holds %v (temp file left?)", names)
	}
}

// TestUpdateFileConcurrent: 32 goroutines each append one distinct line; none is
// lost.
func TestUpdateFileConcurrent(t *testing.T) {
	path := filepath.Join(t.TempDir(), "repo.yaml")
	const n = 32
	var wg sync.WaitGroup
	errs := make(chan error, n)
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			line := "line-" + string(rune('A'+i/26)) + string(rune('a'+i%26)) + "\n"
			errs <- UpdateFile(path, 0o600, testMax, func(old []byte) ([]byte, error) {
				return append(append([]byte(nil), old...), line...), nil
			})
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	data, err := os.ReadFile(path)
	must(t, err)
	lines := strings.Split(strings.TrimSuffix(string(data), "\n"), "\n")
	seen := map[string]bool{}
	for _, l := range lines {
		seen[l] = true
	}
	if len(lines) != n || len(seen) != n {
		t.Fatalf("file has %d lines, %d distinct, want %d of each:\n%s", len(lines), len(seen), n, data)
	}
}

// TestUpdatePrivateFile (B-WR-01): the private variant writes mode 0600 whatever
// the old file's mode was, so new bytes (a token) never sit in a file others can
// read; same bytes are still no write, and a new file is 0600.
func TestUpdatePrivateFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "rbt.yaml")
	must(t, os.WriteFile(path, []byte("content\n"), 0o644))
	must(t, os.Chmod(path, 0o644)) // umask-proof

	t.Run("same bytes write nothing", func(t *testing.T) {
		must(t, UpdatePrivateFile(path, testMax, replaceWith("content\n")))
		fi, err := os.Stat(path)
		must(t, err)
		if fi.Mode().Perm() != 0o644 {
			t.Errorf("mode = %v, want 0644 (no write)", fi.Mode().Perm())
		}
	})
	t.Run("a change drops group and other bits", func(t *testing.T) {
		must(t, UpdatePrivateFile(path, testMax, replaceWith("token: s3cret\n")))
		fi, err := os.Stat(path)
		must(t, err)
		if fi.Mode().Perm() != 0o600 {
			t.Errorf("mode = %v, want 0600", fi.Mode().Perm())
		}
		if got, _ := os.ReadFile(path); string(got) != "token: s3cret\n" {
			t.Errorf("file = %q", got)
		}
	})
	t.Run("a new file is 0600", func(t *testing.T) {
		np := filepath.Join(dir, "new.yaml")
		must(t, UpdatePrivateFile(np, testMax, replaceWith("fresh\n")))
		fi, err := os.Stat(np)
		must(t, err)
		if fi.Mode().Perm() != 0o600 {
			t.Errorf("mode = %v, want 0600", fi.Mode().Perm())
		}
	})
}

// TestWithLock (Pitfall 9, T-04.2-08): fn runs under the lock and its error is
// returned; the lock file is 0600 in a 0700 directory created on demand; a
// second holder of the same lock path gives up after LockTimeout with an error
// wrapping ErrLockTimeout that names the lock file; the lock is released when
// WithLock returns.
func TestWithLock(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "state")
	lockPath := filepath.Join(dir, "installed.yaml.lock")

	ran := false
	if err := WithLock(lockPath, func() error { ran = true; return nil }); err != nil {
		t.Fatalf("WithLock: %v", err)
	}
	if !ran {
		t.Fatal("fn did not run")
	}
	fi, err := os.Stat(lockPath)
	if err != nil {
		t.Fatalf("lock file: %v", err)
	}
	if fi.Mode().Perm() != 0o600 {
		t.Errorf("lock file mode = %v, want 0600", fi.Mode().Perm())
	}
	di, err := os.Stat(dir)
	if err != nil {
		t.Fatal(err)
	}
	if di.Mode().Perm() != 0o700 {
		t.Errorf("lock dir mode = %v, want 0700", di.Mode().Perm())
	}

	sentinel := errors.New("fn failed")
	if err := WithLock(lockPath, func() error { return sentinel }); !errors.Is(err, sentinel) {
		t.Errorf("WithLock err = %v, want the fn error", err)
	}

	old := LockTimeout
	LockTimeout = 100 * time.Millisecond
	t.Cleanup(func() { LockTimeout = old })

	var inner error
	innerRan := false
	start := time.Now()
	err = WithLock(lockPath, func() error {
		inner = WithLock(lockPath, func() error { innerRan = true; return nil })
		return nil
	})
	if err != nil {
		t.Fatalf("outer WithLock: %v", err)
	}
	if !errors.Is(inner, ErrLockTimeout) {
		t.Fatalf("second holder err = %v, want ErrLockTimeout", inner)
	}
	if !strings.Contains(inner.Error(), lockPath) {
		t.Errorf("error %q does not name the lock file %s", inner, lockPath)
	}
	if innerRan {
		t.Error("the second holder's fn ran without the lock")
	}
	if elapsed := time.Since(start); elapsed > 3*time.Second {
		t.Errorf("waited %v, the timeout is 100ms", elapsed)
	}

	// Released on return: another process-level holder gets it at once.
	h := flock.New(lockPath)
	got, err := h.TryLock()
	if err != nil || !got {
		t.Fatalf("lock not released after WithLock: got=%v err=%v", got, err)
	}
	_ = h.Unlock()
}
