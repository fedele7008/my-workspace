package backup

import (
	"os"
	"path/filepath"
	"regexp"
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
