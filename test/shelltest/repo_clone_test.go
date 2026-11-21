package shelltest

import (
	"os"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

// TestLaneGit: every lane has a real git of at least 2.25 at /usr/bin/git. The
// argv-logging fake under /opt/mw/fixtures/bin is opt-in and must not shadow it.
func TestLaneGit(t *testing.T) {
	RequireContainer(t)
	h := NewHome(t)
	if _, err := os.Stat("/usr/bin/git"); err != nil {
		t.Fatalf("/usr/bin/git: %v", err)
	}
	cmd := exec.Command("git", "--version")
	cmd.Env = h.Env()
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git --version: %v\n%s", err, out)
	}
	m := regexp.MustCompile(`git version (\d+)\.(\d+)`).FindStringSubmatch(string(out))
	if m == nil {
		t.Fatalf("cannot parse %q", out)
	}
	major, _ := strconv.Atoi(m[1])
	minor, _ := strconv.Atoi(m[2])
	if major < 2 || (major == 2 && minor < 25) {
		t.Fatalf("lane git is %s.%s, want >= 2.25", m[1], m[2])
	}
	t.Logf("lane %s: %s", Lane(), strings.TrimSpace(string(out)))
}

// TestRepoClone (SC1, REPO-02): in a live shell `repo clone ~/remotes/prod.git
// release/7.10` makes a single-branch clone in ~/work/prod-7.10, registers it
// and cds the shell into it.
func TestRepoClone(t *testing.T) {
	for _, sh := range []Shell{Bash, Zsh, Fish} {
		t.Run(string(sh), func(t *testing.T) {
			RequireContainer(t)
			h := NewHome(t)
			makeRemote(t, h)
			enableRepo(h)
			s := Start(t, h, sh, Interactive, StartOpts{})

			r := s.Run("repo clone ~/remotes/prod.git release/7.10")
			if r.RC != 0 {
				t.Fatalf("repo clone rc = %d\ntranscript:\n%s", r.RC, s.Transcript())
			}
			want := h.Path("work/prod-7.10")
			if r.PWD != want {
				t.Fatalf("PWD after repo clone = %q, want %q\ntranscript:\n%s", r.PWD, want, s.Transcript())
			}
			if got := readFile(t, want+"/BRANCH"); got != "release/7.10\n" {
				t.Errorf("BRANCH = %q, want %q", got, "release/7.10\n")
			}
			yaml := readFile(t, h.Path(".config/my-workspace/repo.yaml"))
			for _, w := range []string{"dir: prod-7.10", "ref_type: branch", "ref: release/7.10", "parent: ~/work"} {
				if !strings.Contains(yaml, w) {
					t.Errorf("repo.yaml lacks %q:\n%s", w, yaml)
				}
			}
		})
	}
}
