package shelltest

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// cloneFixture clones release/7.2 of the fixture remote into ~/work/prod-7.2
// with the lane's real git, so `repo add` and the forms have a real checkout to
// read.
func cloneFixture(t *testing.T, h *Home) string {
	t.Helper()
	remote := makeRemote(t, h)
	dest := h.Path("work/prod-7.2")
	if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := gitIn(h.Dir, h.Env(), "clone", "-q", "-b", "release/7.2", "--", remote, dest); err != nil {
		t.Fatalf("clone fixture: %v", err)
	}
	return dest
}

// wantYAML fails the test for every fragment repo.yaml lacks.
func wantYAML(t *testing.T, h *Home, fragments ...string) {
	t.Helper()
	yaml := readFile(t, h.Path(".config/my-workspace/repo.yaml"))
	for _, w := range fragments {
		if !strings.Contains(yaml, w) {
			t.Errorf("repo.yaml lacks %q:\n%s", w, yaml)
		}
	}
}

// TestRepoAddForm (REPO-03, D-03): `repo add` with no flags inside a clone opens
// the form on the terminal, prefilled from the checkout; an alias and Enter for
// every other field register the profile and `rj p72` jumps to it. TERM=dumb makes
// huh use its line mode, which a pty test can drive line by line.
func TestRepoAddForm(t *testing.T) {
	for _, sh := range []Shell{Bash} {
		t.Run(string(sh), func(t *testing.T) {
			RequireContainer(t)
			h := NewHome(t)
			enableRepo(h)
			dest := cloneFixture(t, h)
			s := Start(t, h, sh, Interactive, StartOpts{})

			if r := s.Run("cd ~/work/prod-7.2"); r.RC != 0 || r.PWD != dest {
				t.Fatalf("cd rc = %d, PWD = %q\ntranscript:\n%s", r.RC, r.PWD, s.Transcript())
			}
			r := s.RunKeys("repo add",
				Key{"Alias", "p72\r"},
				Key{"Project", "\r"},
				Key{"Version", "\r"},
				Key{"Remote URL", "\r"},
				Key{"Branch or tag", "\r"},
				Key{"Ref type", "\r"})
			if r.RC != 0 {
				t.Fatalf("repo add rc = %d\ntranscript:\n%s", r.RC, s.Transcript())
			}
			if r := s.Run("cd /"); r.RC != 0 {
				t.Fatalf("cd / rc = %d", r.RC)
			}
			r = s.Run("rj p72")
			if r.RC != 0 || r.PWD != dest {
				t.Fatalf("rj p72 rc = %d, PWD = %q, want %q\ntranscript:\n%s", r.RC, r.PWD, dest, s.Transcript())
			}
			wantYAML(t, h, "alias: p72", "project: prod", `version: "7.2"`, "ref: release/7.2", "ref_type: branch")
		})
	}
}

// TestRepoAddInfer (D-17): with flags, every field that was not given comes from
// the checkout, so `repo add --alias p72` inside the clone is a complete profile.
func TestRepoAddInfer(t *testing.T) {
	for _, sh := range []Shell{Bash} {
		t.Run(string(sh), func(t *testing.T) {
			RequireContainer(t)
			h := NewHome(t)
			enableRepo(h)
			cloneFixture(t, h)
			s := Start(t, h, sh, Interactive, StartOpts{})

			if r := s.Run("cd ~/work/prod-7.2"); r.RC != 0 {
				t.Fatalf("cd rc = %d", r.RC)
			}
			r := s.Run("repo add --alias p72")
			if r.RC != 0 {
				t.Fatalf("repo add --alias rc = %d\ntranscript:\n%s", r.RC, s.Transcript())
			}
			wantYAML(t, h, "alias: p72", "project: prod", `version: "7.2"`, "ref: release/7.2", "ref_type: branch")
		})
	}
}
