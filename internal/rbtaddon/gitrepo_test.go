package rbtaddon

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// gitRepo is a throwaway git repository for the bug detection tests. It lives in
// t.TempDir, and HOME, XDG_CONFIG_HOME and the system config are pointed away from
// the host, so no developer git configuration leaks in and nothing outside the
// temporary directory is touched. It sticks to git 2.25 (the oldest lane): no
// `init -b`, no GIT_CONFIG_GLOBAL.
type gitRepo struct {
	t   *testing.T
	dir string
}

// newGitRepo creates the repository with one commit, "initial", on main. It skips
// the test when git is not installed.
func newGitRepo(t *testing.T) *gitRepo {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}
	isolateGit(t)
	r := &gitRepo{t: t, dir: t.TempDir()}
	r.git("init", "-q", ".")
	r.git("symbolic-ref", "HEAD", "refs/heads/main")
	r.commit("initial", "")
	return r
}

// isolateGit points every git config source away from the host and clears the
// variables a git hook sets (GIT_DIR and friends), which would aim git at another
// repository.
func isolateGit(t *testing.T) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_CEILING_DIRECTORIES", filepath.Dir(home))
	for _, k := range []string{"GIT_DIR", "GIT_WORK_TREE", "GIT_INDEX_FILE", "GIT_OBJECT_DIRECTORY", "GIT_COMMON_DIR", "GIT_NAMESPACE"} {
		t.Setenv(k, "")
		os.Unsetenv(k)
	}
}

// git runs git in the repository and returns its trimmed stdout; a failure ends
// the test.
func (r *gitRepo) git(args ...string) string {
	r.t.Helper()
	full := append([]string{"-c", "user.name=mw", "-c", "user.email=mw@test", "-c", "commit.gpgsign=false"}, args...)
	cmd := exec.Command("git", full...)
	cmd.Dir = r.dir
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
	var stderr strings.Builder
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		r.t.Fatalf("git %v: %v\n%s", args, err, stderr.String())
	}
	return strings.TrimSpace(string(out))
}

// commit makes an empty commit with the subject and, when not empty, the body,
// and returns its short hash.
func (r *gitRepo) commit(subject, body string) string {
	r.t.Helper()
	args := []string{"commit", "-q", "--allow-empty", "-m", subject}
	if body != "" {
		args = append(args, "-m", body)
	}
	r.git(args...)
	return r.git("rev-parse", "--short", "HEAD")
}

// branch creates the branch at HEAD and checks it out.
func (r *gitRepo) branch(name string) { r.t.Helper(); r.git("checkout", "-q", "-b", name) }

// checkout checks out ref (a commit hash detaches HEAD).
func (r *gitRepo) checkout(ref string) { r.t.Helper(); r.git("checkout", "-q", ref) }

// remoteTracking creates refs/remotes/origin/<name> at HEAD and makes it the
// upstream of the current branch. The remote origin points at a path that does
// not exist: nothing may ever contact it.
func (r *gitRepo) remoteTracking(name string) {
	r.t.Helper()
	if !strings.Contains(r.git("remote"), "origin") {
		r.git("remote", "add", "origin", filepath.Join(r.dir, "no-such-remote.git"))
	}
	r.git("update-ref", "refs/remotes/origin/"+name, "HEAD")
	r.git("branch", "-q", "--set-upstream-to=origin/"+name)
}

// chdir makes the repository the working directory for the rest of the test.
func (r *gitRepo) chdir() { r.t.Helper(); r.t.Chdir(r.dir) }
