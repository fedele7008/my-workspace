package rbtaddon

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"my-workspace/pkg/addonsdk"
	"my-workspace/pkg/protocol"
)

// helpApp is an App whose command names are the user's own (xr for the wrapper, xv
// for the verbs command, rbt-ordinary for the escape hatch), over an empty config
// directory, with both output streams captured. Real rbt's stdout is the same
// buffer as the App's, so a test sees the order the user would.
func helpApp(t *testing.T, cmdID string) (*App, *bytes.Buffer, *bytes.Buffer) {
	t.Helper()
	t.Setenv(protocol.EnvCommandNames, `{"rbt":"xr","review":"xv","rbt.original":"rbt-ordinary"}`)
	dir := t.TempDir()
	ctx := addonsdk.FromEnv()
	ctx.CommandID = cmdID
	ctx.AddonConfig = filepath.Join(dir, "rbt.yaml")
	ctx.ConfigDir = dir
	var out, errb bytes.Buffer
	oldOut := childStdout
	childStdout = &out
	oldExec := execRbt
	// Nothing in a help test may replace the test process with a real rbt.
	execRbt = func(string, []string, []string) error { return errors.New("exec is not expected here") }
	t.Cleanup(func() { childStdout, execRbt = oldOut, oldExec })
	a := &App{Ctx: ctx, Stdout: &out, Stderr: &errb, Getenv: func(string) string { return "" }}
	return a, &out, &errb
}

// stubRbt makes real rbt a script that prints text on stdout and exits with rc.
func stubRbt(t *testing.T, text string, rc string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "rbt")
	script := "#!/bin/sh\necho '" + text + "'\nexit " + rc + "\n"
	if err := os.WriteFile(path, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	old := lookRbt
	t.Cleanup(func() { lookRbt = old })
	lookRbt = func() (string, error) { return path, nil }
}

func noRbt(t *testing.T) {
	t.Helper()
	old := lookRbt
	t.Cleanup(func() { lookRbt = old })
	lookRbt = func() (string, error) { return "", errors.New("not found") }
}

// TestWrapperHelp (RESEARCH Pitfall 6, D-01, D-02, D-04): the help words alone
// show real rbt's help and then what the wrapper adds; a wrapper verb's own help
// wins for `help <verb>`; nothing goes to stderr.
func TestWrapperHelp(t *testing.T) {
	for _, word := range []string{"-h", "--help", "help"} {
		t.Run("rbt missing: "+word, func(t *testing.T) {
			noRbt(t)
			a, out, errb := helpApp(t, "rbt")
			if rc := a.safeWrap([]string{word}); rc != 0 {
				t.Fatalf("rc = %d, want 0 (stderr %q)", rc, errb)
			}
			if errb.Len() != 0 {
				t.Errorf("stderr = %q, want it empty", errb)
			}
			want := "usage: xr [--profile NAME | -P NAME] [--no-profile] [--dry-run] <rbt command> [args]"
			if !strings.HasPrefix(out.String(), want) {
				t.Errorf("stdout does not start with %q:\n%s", want, out)
			}
			for _, verb := range []string{"update", "alias", "bug", "profile", "link", "unlink", "search"} {
				if !strings.Contains(out.String(), "xr "+verb) {
					t.Errorf("stdout does not list %q:\n%s", verb, out)
				}
			}
			for _, flag := range []string{"--profile", "-P", "--no-profile", "--dry-run"} {
				if !strings.Contains(out.String(), flag) {
					t.Errorf("stdout does not describe %s:\n%s", flag, out)
				}
			}
			if !strings.Contains(out.String(), "the original rbt: rbt-ordinary") {
				t.Errorf("stdout does not name the escape hatch:\n%s", out)
			}
			// D-17: the bug flags are always listed, after --dry-run, in the same column.
			lines := strings.Split(out.String(), "\n")
			col := func(prefix string) int {
				for _, l := range lines {
					if rest, ok := strings.CutPrefix(l, "  "+prefix); ok {
						return len(l) - len(strings.TrimLeft(rest, " "))
					}
				}
				return -1
			}
			dry := col("--dry-run")
			for _, flag := range []string{"--bug ID", "--no-bugs"} {
				if !strings.Contains(out.String(), "  "+flag+" ") {
					t.Errorf("stdout does not describe %s:\n%s", flag, out)
				}
				if got := col(flag); got != dry {
					t.Errorf("%s description starts at column %d, --dry-run's at %d:\n%s", flag, got, dry, out)
				}
			}
			flags := out.String()[strings.Index(out.String(), "wrapper flags"):]
			if strings.Index(flags, "--no-bugs") < strings.Index(flags, "--dry-run") || strings.Index(flags, "--bug ID") < strings.Index(flags, "--dry-run") {
				t.Errorf("the bug flags must come after --dry-run:\n%s", out)
			}
			if strings.Count(out.String(), "usage: xr ") != 1 || strings.Contains(strings.SplitN(out.String(), "\n", 2)[0], "--bug") {
				t.Errorf("the usage line must stay as it was:\n%s", out)
			}
		})
	}
	t.Run("real rbt's help comes first, its failing status is ignored", func(t *testing.T) {
		stubRbt(t, "RBT HELP", "1")
		a, out, errb := helpApp(t, "rbt")
		if rc := a.safeWrap([]string{"--help"}); rc != 0 {
			t.Fatalf("rc = %d, want 0 (stderr %q)", rc, errb)
		}
		if !strings.HasPrefix(out.String(), "RBT HELP\n") {
			t.Errorf("stdout does not start with rbt's help:\n%s", out)
		}
		i, j := strings.Index(out.String(), "added by my-workspace"), strings.Index(out.String(), "usage: xr ")
		if i < 0 || j < i {
			t.Errorf("the section must have the heading and then the usage line:\n%s", out)
		}
		if errb.Len() != 0 {
			t.Errorf("stderr = %q, want it empty", errb)
		}
	})
	t.Run("help of a wrapper verb is the wrapper's", func(t *testing.T) {
		noRbt(t)
		for _, args := range [][]string{{"help", "update"}, {"update", "-h"}, {"update", "help"}} {
			a, out, errb := helpApp(t, "rbt")
			if rc := a.safeWrap(args); rc != 0 {
				t.Fatalf("%v: rc = %d (stderr %q)", args, rc, errb)
			}
			if !strings.Contains(out.String(), "usage: xr update [<alias or bug>]") || errb.Len() != 0 {
				t.Errorf("%v: stdout %q stderr %q", args, out, errb)
			}
		}
	})
	t.Run("help of an rbt verb goes to real rbt", func(t *testing.T) {
		a, _, _ := helpApp(t, "rbt")
		var got []string
		oldLook := lookRbt
		t.Cleanup(func() { lookRbt = oldLook })
		lookRbt = func() (string, error) { return "/x/rbt", nil }
		execRbt = func(_ string, argv []string, _ []string) error { got = argv; return nil }
		a.safeWrap([]string{"help", "status"})
		if want := []string{"rbt", "help", "status"}; !slices.Equal(got, want) {
			t.Errorf("rbt got %q, want %q", got, want)
		}
	})
}

// TestReviewOverview: the verbs command's help names both of the user's names, a
// bare call is a usage error, and an unknown word or flag is the three-line one.
func TestReviewOverview(t *testing.T) {
	for _, word := range []string{"-h", "--help", "help"} {
		a, out, errb := helpApp(t, "review")
		if rc := a.review([]string{word}); rc != 0 {
			t.Fatalf("%s: rc = %d", word, rc)
		}
		for _, want := range []string{"usage: xv <verb> [args]", "xv update", "these also work as xr <verb>", "post new changes to the review request an alias or bug names"} {
			if !strings.Contains(out.String(), want) {
				t.Errorf("%s: stdout lacks %q:\n%s", word, want, out)
			}
		}
		if errb.Len() != 0 {
			t.Errorf("%s: stderr = %q", word, errb)
		}
	}
	for _, bad := range []string{"--definitely-not-a-flag", "frobnicate"} {
		a, out, errb := helpApp(t, "review")
		if rc := a.review([]string{bad}); rc != 2 {
			t.Errorf("%s: rc = %d, want 2", bad, rc)
		}
		lines := strings.Split(strings.TrimSuffix(errb.String(), "\n"), "\n")
		if out.Len() != 0 || len(lines) != 3 || !strings.HasPrefix(lines[1], "usage: xv ") || lines[2] != "run 'xv -h' for help" {
			t.Errorf("%s: stdout %q, stderr %q", bad, out, errb)
		}
	}
}

// TestGroupUsage: a verb group (profile, alias, bug) and update answer a bad flag
// or an unknown sub-verb with the three-line usage error under the user's name,
// exit 2, nothing on stdout, under both commands.
func TestGroupUsage(t *testing.T) {
	for _, cmdID := range []string{"rbt", "review"} {
		name := map[string]string{"rbt": "xr", "review": "xv"}[cmdID]
		for _, verb := range []string{"profile", "alias", "bug", "update"} {
			for _, bad := range []string{"--definitely-not-a-flag", "frobnicate"} {
				if verb == "update" && bad == "frobnicate" {
					continue // an alias, not a mistake the usage can tell
				}
				a, out, errb := helpApp(t, cmdID)
				sc, ok := findSubcommand(verb)
				if !ok {
					t.Fatalf("no verb %s", verb)
				}
				rc := sc.run(a, []string{bad})
				lines := strings.Split(strings.TrimSuffix(errb.String(), "\n"), "\n")
				switch {
				case rc != 2:
					t.Errorf("%s %s %s: rc = %d, want 2 (stderr %q)", cmdID, verb, bad, rc, errb)
				case out.Len() != 0:
					t.Errorf("%s %s %s: stdout = %q", cmdID, verb, bad, out)
				case len(lines) != 3:
					t.Errorf("%s %s %s: %d stderr lines, want 3:\n%s", cmdID, verb, bad, len(lines), errb)
				case !strings.HasPrefix(lines[1], "usage: "+name+" "+verb):
					t.Errorf("%s %s %s: second line %q", cmdID, verb, bad, lines[1])
				case lines[2] != "run '"+name+" "+verb+" -h' for help":
					t.Errorf("%s %s %s: third line %q", cmdID, verb, bad, lines[2])
				}
			}
		}
	}
	t.Run("group help lists the sub-verbs", func(t *testing.T) {
		a, out, _ := helpApp(t, "review")
		sc, _ := findSubcommand("alias")
		if rc := sc.run(a, []string{"-h"}); rc != 0 || !strings.Contains(out.String(), "xv alias add") {
			t.Errorf("rc %d, stdout %q", rc, out)
		}
	})
	t.Run("groupSpec names the group", func(t *testing.T) {
		for _, g := range []string{"profile", "alias", "bug"} {
			s := groupSpec(g)
			if s.Sub != g || !strings.HasPrefix(s.Usage, g+" ") {
				t.Errorf("groupSpec(%q) = Sub %q Usage %q", g, s.Sub, s.Usage)
			}
		}
	})
}
