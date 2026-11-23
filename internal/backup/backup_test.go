package backup

import (
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"syscall"
	"testing"
	"time"
)

var stampRE = regexp.MustCompile(`^\d{8}T\d{6}Z(-\d+)?$`)

var at = time.Date(2026, 11, 22, 23, 30, 5, 0, time.UTC)

func write(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func mode(t *testing.T, path string) os.FileMode {
	t.Helper()
	fi, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	return fi.Mode().Perm()
}

// TestSessionLazy: naming a session creates nothing; Used turns true only once
// something is written, by Save or by an add-on writing into AddonDir.
func TestSessionLazy(t *testing.T) {
	state := t.TempDir()
	s := New(state, at)
	if got, want := s.Dir(), filepath.Join(state, "backups", "20261122T233005Z"); got != want {
		t.Fatalf("Dir = %q, want %q", got, want)
	}
	if !stampRE.MatchString(filepath.Base(s.Dir())) {
		t.Errorf("folder name %q does not match the stamp format", filepath.Base(s.Dir()))
	}
	if got := s.AddonDir("repo"); got != filepath.Join(s.Dir(), "repo") {
		t.Errorf("AddonDir = %q", got)
	}
	if _, err := os.Lstat(filepath.Join(state, "backups")); err == nil {
		t.Errorf("New created the backups folder")
	}
	if s.Used() {
		t.Errorf("Used before anything was written")
	}

	// A Save of a file that does not exist makes no copy and creates nothing.
	if ok, err := s.Save(filepath.Join(state, "missing.yaml"), "missing.yaml"); ok || err != nil {
		t.Errorf("Save of a missing file = %v, %v, want false, nil", ok, err)
	}
	if s.Used() {
		t.Errorf("Used after a Save that copied nothing")
	}

	// An add-on writing into its own folder makes the session used.
	if err := os.MkdirAll(s.AddonDir("repo"), 0o700); err != nil {
		t.Fatal(err)
	}
	if !s.Used() {
		t.Errorf("Used is false after an add-on wrote into AddonDir")
	}
}

// TestSessionSave: the copy has the bytes of the source, directories are 0700 and
// the file 0600 whatever the source's mode was, a second Save keeps the first
// copy, a symlinked source is read through, and an unclean rel is refused.
func TestSessionSave(t *testing.T) {
	state := t.TempDir()
	src := filepath.Join(t.TempDir(), "repo.yaml")
	write(t, src, "first\n")
	s := New(state, at)

	ok, err := s.Save(src, "repo/repo.yaml")
	if !ok || err != nil {
		t.Fatalf("Save = %v, %v", ok, err)
	}
	dst := filepath.Join(s.Dir(), "repo", "repo.yaml")
	if b, _ := os.ReadFile(dst); string(b) != "first\n" {
		t.Errorf("copy = %q, want the source bytes", b)
	}
	if m := mode(t, dst); m != 0o600 {
		t.Errorf("copy mode = %v, want 0600", m)
	}
	for _, d := range []string{s.Dir(), filepath.Join(s.Dir(), "repo"), filepath.Join(state, "backups")} {
		if m := mode(t, d); m != 0o700 {
			t.Errorf("%s mode = %v, want 0700", d, m)
		}
	}
	if !s.Used() {
		t.Errorf("Used is false after a copy")
	}

	// The first copy wins.
	write(t, src, "second\n")
	if ok, err := s.Save(src, "repo/repo.yaml"); ok || err != nil {
		t.Errorf("second Save = %v, %v, want false, nil", ok, err)
	}
	if b, _ := os.ReadFile(dst); string(b) != "first\n" {
		t.Errorf("the second Save replaced the first copy: %q", b)
	}

	// A symlinked source is copied from the file it points at.
	link := filepath.Join(t.TempDir(), "link.yaml")
	if err := os.Symlink(src, link); err != nil {
		t.Fatal(err)
	}
	if ok, err := s.Save(link, "linked.yaml"); !ok || err != nil {
		t.Fatalf("Save through a symlink = %v, %v", ok, err)
	}
	if b, _ := os.ReadFile(filepath.Join(s.Dir(), "linked.yaml")); string(b) != "second\n" {
		t.Errorf("copy through a symlink = %q", b)
	}

	for _, rel := range []string{"", "/abs", "../up", "a/../b", ".."} {
		if ok, err := s.Save(src, rel); ok || err == nil {
			t.Errorf("Save(%q) = %v, %v, want a refusal", rel, ok, err)
		}
	}
}

// TestSessionNameCollision: a second session in the same second gets -2, a third
// -3, and each name still matches the stamp format. Nothing is deleted.
func TestSessionNameCollision(t *testing.T) {
	state := t.TempDir()
	first := New(state, at)
	if err := os.MkdirAll(first.Dir(), 0o700); err != nil {
		t.Fatal(err)
	}
	second := New(state, at)
	if got, want := second.Dir(), first.Dir()+"-2"; got != want {
		t.Fatalf("second Dir = %q, want %q", got, want)
	}
	if err := os.MkdirAll(second.Dir(), 0o700); err != nil {
		t.Fatal(err)
	}
	third := New(state, at)
	if got, want := third.Dir(), first.Dir()+"-3"; got != want {
		t.Fatalf("third Dir = %q, want %q", got, want)
	}
	for _, s := range []*Session{first, second, third} {
		if !stampRE.MatchString(filepath.Base(s.Dir())) {
			t.Errorf("%q does not match the stamp format", filepath.Base(s.Dir()))
		}
	}
	// A time zone other than UTC is written in UTC.
	zone := time.FixedZone("x", 9*3600)
	if got := filepath.Base(New(t.TempDir(), time.Date(2026, 11, 23, 8, 30, 5, 0, zone)).Dir()); got != "20261122T233005Z" {
		t.Errorf("name for a +09:00 time = %q, want the UTC stamp", got)
	}
}

// TestMoveIn (D-21): a folder is renamed into <session>/<rel>, parents are 0700,
// the new path is returned and the bytes are the original's; a refused rel, a
// missing source and a taken destination change nothing; a rename that crosses a
// file system is ErrCrossDevice and leaves the source, and the session, untouched.
func TestMoveIn(t *testing.T) {
	mkSrc := func(t *testing.T) string {
		src := filepath.Join(t.TempDir(), "work", "solo")
		write(t, filepath.Join(src, "a.txt"), "alpha\n")
		write(t, filepath.Join(src, "sub", "b.txt"), "beta\n")
		return src
	}

	t.Run("moves-a-folder", func(t *testing.T) {
		state := t.TempDir()
		s := New(state, at)
		src := mkSrc(t)
		got, err := s.MoveIn(src, "trees/solo")
		if err != nil {
			t.Fatal(err)
		}
		if want := filepath.Join(s.Dir(), "trees", "solo"); got != want {
			t.Errorf("MoveIn = %q, want %q", got, want)
		}
		if _, err := os.Lstat(src); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("the source is still there: %v", err)
		}
		if b, _ := os.ReadFile(filepath.Join(got, "sub", "b.txt")); string(b) != "beta\n" {
			t.Errorf("moved content = %q", b)
		}
		for _, d := range []string{s.Dir(), filepath.Join(s.Dir(), "trees")} {
			if m := mode(t, d); m != 0o700 {
				t.Errorf("%s mode = %v, want 0700", d, m)
			}
		}
		if !s.Used() {
			t.Errorf("Used is false after a move")
		}
	})

	t.Run("moves-a-file", func(t *testing.T) {
		s := New(t.TempDir(), at)
		src := filepath.Join(t.TempDir(), "solo")
		write(t, src, "i am a file\n")
		got, err := s.MoveIn(src, "trees/solo")
		if err != nil {
			t.Fatal(err)
		}
		if b, _ := os.ReadFile(got); string(b) != "i am a file\n" {
			t.Errorf("moved file = %q", b)
		}
	})

	t.Run("refusals-change-nothing", func(t *testing.T) {
		s := New(t.TempDir(), at)
		src := mkSrc(t)
		for _, rel := range []string{"", "/abs", "../up", "a/../b", ".."} {
			if _, err := s.MoveIn(src, rel); err == nil {
				t.Errorf("MoveIn(%q) was accepted", rel)
			}
		}
		if _, err := s.MoveIn(filepath.Join(t.TempDir(), "missing"), "trees/x"); err == nil {
			t.Errorf("a missing source was accepted")
		}
		if s.Used() {
			t.Errorf("a refused move created the session folder")
		}
		if b, _ := os.ReadFile(filepath.Join(src, "a.txt")); string(b) != "alpha\n" {
			t.Errorf("the source changed")
		}
	})

	t.Run("a-taken-destination-is-never-replaced", func(t *testing.T) {
		s := New(t.TempDir(), at)
		write(t, filepath.Join(s.Dir(), "trees", "solo", "keep.txt"), "first\n")
		src := mkSrc(t)
		if _, err := s.MoveIn(src, "trees/solo"); err == nil {
			t.Fatal("a taken destination was accepted")
		}
		if b, _ := os.ReadFile(filepath.Join(s.Dir(), "trees", "solo", "keep.txt")); string(b) != "first\n" {
			t.Errorf("the earlier backup changed")
		}
		if b, _ := os.ReadFile(filepath.Join(src, "a.txt")); string(b) != "alpha\n" {
			t.Errorf("the source changed")
		}
	})

	t.Run("cross-device", func(t *testing.T) {
		old := rename
		rename = func(a, b string) error { return &os.LinkError{Op: "rename", Old: a, New: b, Err: syscall.EXDEV} }
		t.Cleanup(func() { rename = old })
		s := New(t.TempDir(), at)
		src := mkSrc(t)
		_, err := s.MoveIn(src, "trees/solo")
		if !errors.Is(err, ErrCrossDevice) {
			t.Fatalf("MoveIn err = %v, want ErrCrossDevice", err)
		}
		if b, _ := os.ReadFile(filepath.Join(src, "a.txt")); string(b) != "alpha\n" {
			t.Errorf("the source changed")
		}
		if s.Used() {
			t.Errorf("a failed move left the session folder behind")
		}
	})
}
