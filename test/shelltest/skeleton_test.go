package shelltest

import (
	"debug/elf"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestSkeleton starts the walking skeleton in every shell: a live shell whose rc
// holds only the documented init line has the entry function and, with the
// example add-on enabled in config.yaml, the add-on function bm, and `bm go work`
// changes the live shell's directory and environment through the real core and
// add-on.
func TestSkeleton(t *testing.T) {
	for _, sh := range []Shell{Bash, Zsh, Fish} {
		t.Run(string(sh), func(t *testing.T) {
			RequireContainer(t)
			h := NewHome(t)
			enableExample(h)
			s := Start(t, h, sh, Interactive, StartOpts{})

			if got := s.TypeOf("mw"); got != "function" {
				t.Fatalf("type of mw = %q, want function\ntranscript:\n%s", got, s.Transcript())
			}
			r := s.Run("mw version")
			if r.RC != 0 {
				t.Fatalf("mw version rc = %d\ntranscript:\n%s", r.RC, s.Transcript())
			}
			if !strings.Contains(s.Transcript(), "my-workspace ") {
				t.Fatalf("transcript lacks the version line:\n%s", s.Transcript())
			}
			assertJump(t, h, s, "bm")
		})
	}
}

// assertJump checks that `<fn> go work` returns 0, lands the live shell in the
// bookmark directory and exports MW_EXAMPLE_LAST=work.
func assertJump(t *testing.T, h *Home, s *Session, fn string) {
	t.Helper()
	if got := s.TypeOf(fn); got != "function" {
		t.Fatalf("type of %s = %q, want function\ntranscript:\n%s", fn, got, s.Transcript())
	}
	r := s.Run(fn + " go work")
	if r.RC != 0 {
		t.Fatalf("%s go work rc = %d\ntranscript:\n%s", fn, r.RC, s.Transcript())
	}
	if want := h.Path("work"); r.PWD != want {
		t.Fatalf("PWD after %s go work = %q, want %q\ntranscript:\n%s", fn, r.PWD, want, s.Transcript())
	}
	if v, ok := s.Getenv("MW_EXAMPLE_LAST"); !ok || v != "work" {
		t.Fatalf("MW_EXAMPLE_LAST = %q (set %v), want work\ntranscript:\n%s", v, ok, s.Transcript())
	}
}

// TestStaticBinaries proves every binary the build stage ships is statically
// linked: no PT_INTERP program header and no DT_NEEDED entry. That is the
// lane-side proof that CGO_ENABLED=0 reached every go build and go test -c, so
// the same binaries also run on the older-glibc lanes.
func TestStaticBinaries(t *testing.T) {
	RequireContainer(t)
	var found []string
	for _, dir := range []string{"/opt/mw/bin", "/opt/mw/addons"} {
		err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				if os.IsNotExist(err) && path == dir {
					return filepath.SkipDir
				}
				return err
			}
			if !d.Type().IsRegular() {
				return nil
			}
			found = append(found, path)
			f, err := elf.Open(path)
			if err != nil {
				t.Errorf("%s: not an ELF binary: %v", path, err)
				return nil
			}
			defer f.Close()
			for _, p := range f.Progs {
				if p.Type == elf.PT_INTERP {
					t.Errorf("%s: dynamically linked (PT_INTERP program header present)", path)
				}
			}
			libs, err := f.ImportedLibraries()
			if err != nil {
				t.Errorf("%s: read DT_NEEDED: %v", path, err)
			}
			if len(libs) > 0 {
				t.Errorf("%s: links shared libraries %v (DT_NEEDED)", path, libs)
			}
			return nil
		})
		if err != nil {
			t.Fatalf("walk %s: %v", dir, err)
		}
	}
	for _, must := range []string{"/opt/mw/bin/my-workspace", "/opt/mw/bin/shelltest"} {
		ok := false
		for _, f := range found {
			if f == must {
				ok = true
			}
		}
		if !ok {
			t.Errorf("%s not found among shipped binaries %v", must, found)
		}
	}
}
