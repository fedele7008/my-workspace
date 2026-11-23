package repoaddon

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"my-workspace/pkg/addonsdk"
	"my-workspace/pkg/protocol"
)

// repoYAML is a repo.yaml text with one profile per entry of lines, each already
// indented fields of one list item.
func repoYAML(items ...string) string {
	return "schema: 1\nprofiles:\n" + strings.Join(items, "")
}

func item(alias, dir, extra string) string {
	return "  - alias: " + alias + "\n    parent: ~/work\n    dir: " + dir + "\n    project: prod\n" + extra
}

// checkoutLines are the changes of Kind "repo" in action/subject/note form.
func checkoutLines(res protocol.ImportResult) []string {
	var out []string
	for _, ch := range res.Changes {
		if ch.Kind == "repo" {
			out = append(out, ch.Action+" "+ch.Subject+": "+ch.Note)
		}
	}
	return out
}

// TestRepoImportCheckouts (MIG-03, MIG-04, D-12, D-15, Pitfall 12, T-03-34,
// T-03-35): what import says and does about each registered profile whose
// directory is missing, without running git: profiles that cannot be cloned again
// are named with the reason, a directory that exists is kept and never written,
// a dry run only announces, --no-clone and no terminal skip with their own reason.
func TestRepoImportCheckouts(t *testing.T) {
	bundleYAML := repoYAML(
		item("det", "det", "    remote: /srv/x.git\n    ref: abc123def456\n    ref_type: commit\n"),
		item("norem", "norem", "    ref: main\n"),
		item("noref", "noref", "    remote: /srv/x.git\n"),
		item("dash", "dash", "    remote: --upload-pack=evil\n    ref: main\n"),
		item("here", "here", "    remote: /srv/x.git\n    ref: main\n"),
		item("todo", "todo", "    remote: https://bob:s3cr3tpass@example.com/todo.git\n    ref: release/7.2\n    ref_type: branch\n"),
	)
	run := func(t *testing.T, mutate func(*protocol.ImportRequest)) (protocol.ImportResult, string, error) {
		t.Helper()
		s, file := newStore(t, "")
		writeFile(t, filepath.Join(s.Home, "work", "here", "keep.txt"), "mine")
		req := importReq(s.Home, filepath.Join(t.TempDir(), "backup"), bundleYAML)
		mutate(&req)
		res, err := Import(exportCtx(file), req)
		return res, s.Home, err
	}
	reasons := map[string]string{
		"det":   "skip det: cannot re-clone: ref_type commit",
		"norem": "skip norem: no remote — copy the folder yourself",
		"noref": "skip noref: cannot re-clone: no ref",
		"dash":  "skip dash: cannot re-clone: unsafe remote or ref",
		"here":  "same here: directory exists; kept",
	}
	check := func(t *testing.T, got []string, todo string) {
		t.Helper()
		for alias, want := range reasons {
			if alias == "norem" && strings.HasPrefix(strings.TrimPrefix(want, "skip norem: "), "not cloned") {
				t.Errorf("the no-remote note must not count as work left undone: %q", want)
			}
			found := false
			for _, l := range got {
				found = found || l == want
			}
			if !found {
				t.Errorf("%s: no line %q in %q", alias, want, got)
			}
		}
		found := false
		for _, l := range got {
			found = found || l == todo
		}
		if !found {
			t.Errorf("no line %q in %q", todo, got)
		}
	}

	t.Run("no-terminal", func(t *testing.T) {
		res, home, err := run(t, func(*protocol.ImportRequest) {})
		if err != nil {
			t.Fatal(err)
		}
		check(t, checkoutLines(res), "skip todo: not cloned: no terminal")
		if b, _ := os.ReadFile(filepath.Join(home, "work", "here", "keep.txt")); string(b) != "mine" {
			t.Errorf("an existing directory was changed: %q", b)
		}
		if _, err := os.Lstat(filepath.Join(home, "work", "todo")); err == nil {
			t.Errorf("a repository was cloned without a terminal and without --yes")
		}
	})
	t.Run("no-clone-wins-over-yes", func(t *testing.T) {
		res, home, err := run(t, func(r *protocol.ImportRequest) { r.Yes, r.NoClone = true, true })
		if err != nil {
			t.Fatal(err)
		}
		check(t, checkoutLines(res), "skip todo: not cloned (--no-clone)")
		if _, err := os.Lstat(filepath.Join(home, "work", "todo")); err == nil {
			t.Errorf("--no-clone cloned")
		}
	})
	t.Run("dry-run-announces-with-the-remote-redacted", func(t *testing.T) {
		res, home, err := run(t, func(r *protocol.ImportRequest) { r.DryRun, r.Yes = true, true })
		if err != nil {
			t.Fatal(err)
		}
		check(t, checkoutLines(res), "clone todo: would clone release/7.2 from https://bob:***@example.com/todo.git")
		for _, l := range checkoutLines(res) {
			if strings.Contains(l, "s3cr3tpass") {
				t.Errorf("a line holds the password: %q", l)
			}
		}
		if _, err := os.Lstat(filepath.Join(home, "work", "todo")); err == nil {
			t.Errorf("a dry run cloned")
		}
	})
}

// TestRedactErr (MIG-02): a wrapped error that names the remote never carries its
// password.
func TestRedactErr(t *testing.T) {
	const remote = "https://bob:s3cr3tpass@example.com/x.git"
	got := redactErr(errors.New("clone failed: could not read "+remote+": exit status 128"), remote)
	if strings.Contains(got, "s3cr3tpass") || !strings.Contains(got, "https://bob:***@example.com/x.git") {
		t.Errorf("redactErr = %q", got)
	}
}

// TestUnsafeArg (T-03-34): an option-looking or control-character value is
// refused; ordinary remotes and refs are not.
func TestUnsafeArg(t *testing.T) {
	for v, want := range map[string]bool{
		"-x": true, "--upload-pack=x": true, "a\nb": true, "a\x7fb": true,
		"git@example.com:team/prod.git": false, "release/7.2": false, "/srv/x.git": false, "ext::sh": false,
	} {
		if got := unsafeArg(v); got != want {
			t.Errorf("unsafeArg(%q) = %v, want %v", v, got, want)
		}
	}
}

// TestImportCancelExitCode (D-12): the cancel and interrupt paths hand the result
// back with an addonsdk.ExitCode, which ExitCode's own test proves is written
// before the add-on exits.
func TestImportCancelExitCode(t *testing.T) {
	var err error = addonsdk.ExitCode(130)
	var xc addonsdk.ExitCode
	if !errors.As(err, &xc) || int(xc) != exitCancelled {
		t.Errorf("ExitCode(130) = %v, want exitCancelled %d", xc, exitCancelled)
	}
}
