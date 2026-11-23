package shelltest

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"my-workspace/internal/dialect"
	"my-workspace/internal/rchook"
)

// hookShellCases name the rc file `hook install <shell>` writes in the harness
// home (it sets ZDOTDIR and XDG_CONFIG_HOME), and the init line the block holds.
var hookShellCases = []struct {
	sh       Shell
	rc       string
	initLine string
}{
	{Bash, ".bashrc", `eval "$(my-workspace init bash)"`},
	{Zsh, "z/.zshrc", `eval "$(my-workspace init zsh)"`},
	{Fish, ".config/fish/config.fish", `my-workspace init fish | source`},
}

// TestHookTracer (MIG-05, D-14): in a home with no rc hook, one `hook install
// <shell> --yes` writes one marker block holding the documented init line into
// the shell's rc file, and a new interactive shell started from that rc, with no
// help from the harness, has the entry function mw.
func TestHookTracer(t *testing.T) {
	RequireContainer(t)
	for _, c := range hookShellCases {
		t.Run(string(c.sh), func(t *testing.T) {
			h := NewHome(t)
			h.WriteConfig("schema: 1\n")
			r := runCore(t, h, nil, "hook", "install", string(c.sh), "--yes")
			if r.RC != 0 {
				t.Fatalf("hook install rc = %d\n%s", r.RC, r.Stderr)
			}
			rc := readFile(t, h.Path(c.rc))
			if n := strings.Count(rc, rchook.BeginMarker+"\n"); n != 1 {
				t.Errorf("%s holds %d begin markers, want 1:\n%s", c.rc, n, rc)
			}
			if !strings.Contains(rc, "\n"+c.initLine+"\n") {
				t.Errorf("%s lacks the init line %q:\n%s", c.rc, c.initLine, rc)
			}

			s := Start(t, h, c.sh, Interactive, StartOpts{KeepRC: true})
			if got := s.TypeOf("mw"); got != "function" {
				t.Errorf("TypeOf(mw) = %q, want function (rc:\n%s\ntranscript:\n%s)", got, rc, s.Transcript())
			}
		})
	}
}

// hookBackups lists the backup folders of the home's state directory.
func hookBackups(t *testing.T, h *Home) []string {
	t.Helper()
	dirs, err := filepath.Glob(h.Path(".local/state/my-workspace/backups/*"))
	if err != nil {
		t.Fatal(err)
	}
	return dirs
}

// TestHookBackup (MIG-05, D-16): before an rc file is changed it is copied to
// <state>/backups/<timestamp>/rc/<shell>/<file name>, the command prints that
// folder, an install with nothing to change makes no new folder, and no lock or
// temporary file is left beside the rc file.
func TestHookBackup(t *testing.T) {
	RequireContainer(t)
	h := NewHome(t)
	h.WriteConfig("schema: 1\n")
	const orig = "export A=1\n# hand-written\nalias ll='ls -l'\n"
	h.WriteFile(".bashrc", orig)

	r := runCore(t, h, nil, "hook", "install", "bash", "--yes")
	if r.RC != 0 {
		t.Fatalf("hook install rc = %d\n%s", r.RC, r.Stderr)
	}
	copies, err := filepath.Glob(h.Path(".local/state/my-workspace/backups/*/rc/bash/.bashrc"))
	if err != nil || len(copies) != 1 {
		t.Fatalf("backup copies = %v, %v; want exactly one", copies, err)
	}
	if got := readFile(t, copies[0]); got != orig {
		t.Errorf("backup = %q, want the original %q", got, orig)
	}
	folder := filepath.Dir(filepath.Dir(filepath.Dir(copies[0])))
	if !strings.Contains(r.Stderr, "hook: backup in "+folder+"\n") {
		t.Errorf("stderr does not name the backup folder %s:\n%s", folder, r.Stderr)
	}
	if got := readFile(t, h.Path(".bashrc")); !strings.HasPrefix(got, orig+"\n"+rchook.BeginMarker+"\n") {
		t.Errorf(".bashrc = %q: the original lines must come first, unchanged", got)
	}
	for _, name := range dirNames(t, h.Dir) {
		if strings.Contains(name, ".lock") || strings.Contains(name, ".tmp") {
			t.Errorf("%s was left beside the rc file", name)
		}
	}
	installed := readFile(t, h.Path(".bashrc"))

	r = runCore(t, h, nil, "hook", "install", "bash", "--yes")
	if r.RC != 0 || !strings.Contains(r.Stderr, "already up to date") {
		t.Fatalf("second install rc = %d\n%s", r.RC, r.Stderr)
	}
	if got := hookBackups(t, h); len(got) != 1 {
		t.Errorf("backup folders after the second install = %v, want still one", got)
	}
	if got := readFile(t, h.Path(".bashrc")); got != installed {
		t.Errorf("the second install changed the file")
	}
	if _, err := os.Stat(h.Path(".bash_profile")); err == nil {
		t.Errorf(".bash_profile was created")
	}
}

// TestHookExitCodes (D-14.1, D-14.4): without --yes and without a terminal the
// preview is printed, nothing is written and the status is 75; a damaged block
// is status 1 and the file stays as it was.
func TestHookExitCodes(t *testing.T) {
	RequireContainer(t)
	h := NewHome(t)
	h.WriteConfig("schema: 1\n")
	h.WriteFile(".bashrc", "export A=1\n")

	r := runCore(t, h, nil, "hook", "install", "bash")
	if r.RC != 75 {
		t.Errorf("no terminal, no --yes: rc = %d, want 75\n%s", r.RC, r.Stderr)
	}
	if !strings.Contains(r.Stderr, "+ "+rchook.BeginMarker) || !strings.Contains(r.Stderr, "run again with --yes") {
		t.Errorf("stderr lacks the preview or the hint:\n%s", r.Stderr)
	}
	if got := readFile(t, h.Path(".bashrc")); got != "export A=1\n" {
		t.Errorf(".bashrc changed: %q", got)
	}
	if got := hookBackups(t, h); len(got) != 0 {
		t.Errorf("backup folders = %v, want none", got)
	}

	h.WriteFile(".bashrc", rchook.BeginMarker+"\n")
	r = runCore(t, h, nil, "hook", "install", "bash", "--yes")
	if r.RC != 1 || !strings.Contains(r.Stderr, "unterminated my-workspace block in "+h.Path(".bashrc")+"; not touching it") {
		t.Errorf("unterminated block: rc = %d\n%s", r.RC, r.Stderr)
	}
}

// hostileCore installs a stand-in core at a path holding a space and a single
// quote, under the test home, and returns that path. The stand-in prints, for
// `init <shell>`, the one line that exports MW_PROBE=ok in that shell. The file
// must exist: fish 3.1's --no-execute reports status 127 for a quoted command that
// is not there, which is not a quoting problem.
func hostileCore(t *testing.T, h *Home) string {
	t.Helper()
	h.WriteFile("x y'z/my-workspace", "#!/bin/sh\ncase \"$2\" in\n  fish) echo 'set -gx MW_PROBE ok' ;;\n  *) echo 'export MW_PROBE=ok' ;;\nesac\n")
	if err := os.Chmod(h.Path("x y'z/my-workspace"), 0o755); err != nil {
		t.Fatal(err)
	}
	return h.Path("x y'z/my-workspace")
}

// TestHookSyntax (T-03-22, RESEARCH Pitfalls 5, 6, 16): the rendered block passes
// the shell's own syntax gate (bash -n, zsh -n, fish --no-execute) in every lane,
// for the bare name and for an absolute core path holding a space and a single
// quote.
func TestHookSyntax(t *testing.T) {
	RequireContainer(t)
	for _, sh := range []Shell{Bash, Zsh, Fish} {
		t.Run(string(sh), func(t *testing.T) {
			h := NewHome(t)
			noPath := func(string) string { return "" }
			hostile, err := rchook.CoreRef(dialect.Shell(sh), hostileCore(t, h), noPath)
			if err != nil {
				t.Fatal(err)
			}
			for name, ref := range map[string]string{"bare": "my-workspace", "hostile": hostile} {
				block := rchook.Block(dialect.Shell(sh), ref)
				file := "blk/" + name + ".rc"
				h.WriteFile(file, block)
				if rc, stderr := runSyntaxGate(t, h, sh, h.Path(file)); rc != 0 {
					t.Errorf("%s block (%s) failed the %s syntax gate, rc %d:\n%s\nblock:\n%s", name, ref, sh, rc, stderr, block)
				}
			}
		})
	}
}

// TestHookHostilePath (T-03-22): beyond the syntax gate, a block that calls the
// core by an absolute path with a space and a single quote really runs that file
// when the rc is read by a live shell of each kind.
func TestHookHostilePath(t *testing.T) {
	RequireContainer(t)
	for _, c := range hookShellCases {
		t.Run(string(c.sh), func(t *testing.T) {
			h := NewHome(t)
			ref, err := rchook.CoreRef(dialect.Shell(c.sh), hostileCore(t, h), func(string) string { return "" })
			if err != nil {
				t.Fatal(err)
			}
			h.WriteFile(c.rc, rchook.Block(dialect.Shell(c.sh), ref))
			s := Start(t, h, c.sh, Interactive, StartOpts{KeepRC: true})
			if got, ok := s.Getenv("MW_PROBE"); !ok || got != "ok" {
				t.Errorf("MW_PROBE = %q, %v after reading an rc that calls %s\ntranscript:\n%s", got, ok, ref, s.Transcript())
			}
		})
	}
}

// TestHookConfirm (D-14.1, D-14.4): on a terminal the exact change is shown and
// the user decides. The shell under test is zsh (the harness owns z/.zshrc), the
// file the command targets is ~/.bashrc, so the confirmation is what stands
// between the command and the file.
func TestHookConfirm(t *testing.T) {
	RequireContainer(t)

	t.Run("y-applies", func(t *testing.T) {
		h := NewHome(t)
		h.WriteConfig("schema: 1\n")
		const orig = "export A=1\n"
		h.WriteFile(".bashrc", orig)
		s := Start(t, h, Zsh, Interactive, StartOpts{})
		r := s.RunKeys("my-workspace hook install bash", Key{"Apply these changes?", "y\r"})
		if r.RC != 0 {
			t.Fatalf("rc = %d\ntranscript:\n%s", r.RC, s.Transcript())
		}
		tr := s.Transcript()
		for _, want := range []string{"--- ~/.bashrc", "+ " + rchook.BeginMarker, "Apply these changes? [y/N] ", "hook: installed in " + h.Path(".bashrc")} {
			if !strings.Contains(tr, want) {
				t.Errorf("transcript lacks %q:\n%s", want, tr)
			}
		}
		got := readFile(t, h.Path(".bashrc"))
		if !strings.HasPrefix(got, orig+"\n"+rchook.BeginMarker+"\n") || strings.Count(got, rchook.BeginMarker) != 1 {
			t.Errorf(".bashrc = %q", got)
		}
		if got := hookBackups(t, h); len(got) != 1 {
			t.Errorf("backup folders = %v, want one", got)
		}
	})

	t.Run("n-changes-nothing", func(t *testing.T) {
		h := NewHome(t)
		h.WriteConfig("schema: 1\n")
		stale := "export A=1\n" + rchook.BeginMarker + "\n" + rchook.ManagedComment + "\n" +
			"eval \"$(/old/place/my-workspace init bash)\"\n" + rchook.EndMarker + "\nexport B=2\n"
		h.WriteFile(".bashrc", stale)
		s := Start(t, h, Zsh, Interactive, StartOpts{})
		r := s.RunKeys("my-workspace hook install bash", Key{"Apply these changes?", "n\r"})
		if r.RC != 1 {
			t.Fatalf("rc = %d, want 1\ntranscript:\n%s", r.RC, s.Transcript())
		}
		tr := s.Transcript()
		for _, want := range []string{"--- ~/.bashrc", "- eval \"$(/old/place/my-workspace init bash)\"", "+ eval \"$(my-workspace init bash)\"", "nothing was changed"} {
			if !strings.Contains(tr, want) {
				t.Errorf("transcript lacks %q:\n%s", want, tr)
			}
		}
		if got := readFile(t, h.Path(".bashrc")); got != stale {
			t.Errorf(".bashrc changed after n: %q", got)
		}
		if got := hookBackups(t, h); len(got) != 0 {
			t.Errorf("backup folders = %v, want none", got)
		}
	})
}
