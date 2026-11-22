package repoaddon

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

// fakeKilledGit puts a git on PATH that answers ls-remote with refs/heads/main
// and, for clone, leaves a partial checkout, records its working directory (the
// hidden temporary directory) in the returned file and then kills itself with
// sig. The signal goes to git alone: this process never receives a copy, which
// is the losing side of the race where Ctrl-C reaches the whole process group,
// git dies at once and is reaped before os/signal has queued this process's own
// SIGINT on the clone's channel.
func fakeKilledGit(t *testing.T, sig string) (tmpRecord string) {
	t.Helper()
	bin := filepath.Join(t.TempDir(), "bin")
	if err := os.MkdirAll(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	tmpRecord = filepath.Join(filepath.Dir(bin), "clone.tmp")
	script := "#!/bin/sh\n" +
		"case \" $* \" in\n" +
		"*\" ls-remote \"*)\n" +
		"\tprintf '0123456789012345678901234567890123456789\\trefs/heads/main\\n'\n" +
		"\texit 0;;\n" +
		"*\" clone \"*)\n" +
		"\tfor last; do :; done\n" +
		"\tmkdir -p \"$last\" && echo partial > \"$last/partial.txt\" || exit 96\n" +
		"\tpwd > '" + tmpRecord + "'\n" +
		"\tkill -s " + sig + " $$\n" +
		"\texit 97;;\n" + // only reached if the shell survived its own signal
		"esac\n" +
		"exit 98\n"
	if err := os.WriteFile(filepath.Join(bin, "git"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	return tmpRecord
}

// TestCloneGitKilledBySignal (REPO-02, T-02-21): how git ended decides the
// outcome, not only whether this process's own signal has arrived yet. A git
// killed by SIGINT or SIGTERM (the signals clone catches) is an interrupted
// clone: exit 128+signal and "clone interrupted; nothing was kept", even when no
// signal ever reaches this process. Any other death, here SIGKILL, stays a
// failed clone (exit 1). Either way the hidden temporary directory is removed
// and nothing is registered or moved into place.
func TestCloneGitKilledBySignal(t *testing.T) {
	for _, tc := range []struct {
		sig      string
		wantCode int
		wantMsg  string
		notMsg   string
	}{
		{"INT", 128 + int(syscall.SIGINT), "repo: clone interrupted; nothing was kept", "clone failed"},
		{"TERM", 128 + int(syscall.SIGTERM), "repo: clone interrupted; nothing was kept", "clone failed"},
		{"KILL", 1, "repo: clone failed: signal: killed", "interrupted"},
	} {
		t.Run(tc.sig, func(t *testing.T) {
			a, _, errb, file := manageApp(t, "")
			tmpRecord := fakeKilledGit(t, tc.sig)
			parent := filepath.Join(a.Home, "work")

			code := a.clone([]string{"https://h.example/t/p.git", "main", "--dir", "p-main", "--parent", parent, "--no-cd"})

			if code != tc.wantCode {
				t.Errorf("rc = %d, want %d; stderr %q", code, tc.wantCode, errb.String())
			}
			if !strings.Contains(errb.String(), tc.wantMsg) || strings.Contains(errb.String(), tc.notMsg) {
				t.Errorf("stderr = %q, want %q and no %q", errb.String(), tc.wantMsg, tc.notMsg)
			}
			rec, err := os.ReadFile(tmpRecord)
			if err != nil {
				t.Fatalf("the fake git never reached the clone: %v; stderr %q", err, errb.String())
			}
			tmp := strings.TrimSpace(string(rec))
			if !strings.HasPrefix(filepath.Base(tmp), ".mw-clone-") {
				t.Fatalf("git ran in %q, want the hidden .mw-clone-* directory", tmp)
			}
			if _, err := os.Lstat(tmp); !os.IsNotExist(err) {
				t.Errorf("temporary directory %s still there (err %v)", tmp, err)
			}
			ents, err := os.ReadDir(parent)
			if err != nil {
				t.Fatal(err)
			}
			for _, e := range ents {
				t.Errorf("left behind in the parent: %s", e.Name())
			}
			if data, err := os.ReadFile(file); err == nil && strings.Contains(string(data), "p-main") {
				t.Errorf("repo.yaml registers the abandoned clone:\n%s", data)
			}
		})
	}
}
