package rchook

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"syscall"
	"testing"
	"time"

	"my-workspace/internal/backup"
	"my-workspace/internal/dialect"
)

const bashBlock = BeginMarker + "\n" + ManagedComment + "\n" + `eval "$(my-workspace init bash)"` + "\n" + EndMarker + "\n"

// staleBash is a block whose init line is not the current one.
const staleBash = BeginMarker + "\n" + ManagedComment + "\n" + `eval "$(/old/my-workspace init bash)"` + "\n" + EndMarker + "\n"

func crlf(s string) string { return strings.ReplaceAll(s, "\n", "\r\n") }

func TestBlock(t *testing.T) {
	if got := Block(dialect.Bash, "my-workspace"); got != bashBlock {
		t.Errorf("bash block = %q, want %q", got, bashBlock)
	}
	if got := Block(dialect.Zsh, "'/a b/my-workspace'"); !strings.Contains(got, `eval "$('/a b/my-workspace' init zsh)"`+"\n") {
		t.Errorf("zsh block = %q", got)
	}
	fish := Block(dialect.Fish, "my-workspace")
	if !strings.Contains(fish, "\nmy-workspace init fish | source\n") || !strings.HasSuffix(fish, EndMarker+"\n") {
		t.Errorf("fish block = %q", fish)
	}
}

// TestCompute pins the install transform (MIG-05, D-14.2, D-14.3).
func TestCompute(t *testing.T) {
	cases := []struct {
		name string
		old  string
		want string
		act  Action
		line int
		err  error
	}{
		{"empty", "", bashBlock, Insert, 0, nil},
		{"one-line-no-newline", "a\nb", "a\nb\n\n" + bashBlock, Insert, 0, nil},
		{"ends-with-newline", "a\nb\n", "a\nb\n\n" + bashBlock, Insert, 0, nil},
		{"ends-with-blank-line", "a\n\n", "a\n\n" + bashBlock, Insert, 0, nil},
		{"only-a-blank-line", "\n", "\n" + bashBlock, Insert, 0, nil},
		{"crlf-file-insert", crlf("a\nb\n"), crlf("a\nb\n\n" + bashBlock), Insert, 0, nil},
		{"identical", "a\n\n" + bashBlock + "z\n", "a\n\n" + bashBlock + "z\n", Unchanged, 3, nil},
		{"crlf-identical", crlf("a\n\n" + bashBlock + "z\n"), crlf("a\n\n" + bashBlock + "z\n"), Unchanged, 3, nil},
		{"stale-replaced-in-place", "a\nb\n" + staleBash + "y\nz", "a\nb\n" + bashBlock + "y\nz", Replace, 3, nil},
		{"crlf-stale", crlf("a\n" + staleBash + "z\n"), crlf("a\n" + bashBlock + "z\n"), Replace, 2, nil},
		{"two-blocks-become-one", "a\n" + staleBash + "m\n" + bashBlock + "z\n", "a\n" + bashBlock + "m\nz\n", Replace, 2, nil},
		{"begin-without-end", "a\n" + BeginMarker + "\nb\n", "a\n" + BeginMarker + "\nb\n", Conflict, 2, ErrUnterminated},
		{"end-without-begin", "a\n" + EndMarker + "\n", "a\n" + EndMarker + "\n", Conflict, 2, ErrUnterminated},
		{"nested-begin", BeginMarker + "\n" + BeginMarker + "\n" + EndMarker + "\n" + EndMarker + "\n",
			BeginMarker + "\n" + BeginMarker + "\n" + EndMarker + "\n" + EndMarker + "\n", Conflict, 2, ErrUnterminated},
		{"hand-written-line", "a\n  eval \"$(my-workspace init bash)\"\nb\n", "a\n  eval \"$(my-workspace init bash)\"\nb\n", Unmanaged, 2, nil},
		{"hand-written-absolute-quoted", "eval \"$('/opt/my ws/my-workspace' init zsh)\"\n", "eval \"$('/opt/my ws/my-workspace' init zsh)\"\n", Unmanaged, 1, nil},
		{"hand-written-fish", "my-workspace init fish | source\n", "my-workspace init fish | source\n", Unmanaged, 1, nil},
		{"commented-out-line-does-not-count", "# eval \"$(my-workspace init bash)\"\n", "# eval \"$(my-workspace init bash)\"\n\n" + bashBlock, Insert, 0, nil},
		{"marker-lookalike-is-not-a-marker", "x # >>> my-workspace >>>\n", "x # >>> my-workspace >>>\n\n" + bashBlock, Insert, 0, nil},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			old := []byte(c.old)
			got, act, line, err := Compute(old, bashBlock)
			if !errors.Is(err, c.err) || (c.err == nil && err != nil) {
				t.Fatalf("err = %v, want %v", err, c.err)
			}
			if act != c.act || line != c.line {
				t.Errorf("action, line = %v, %d; want %v, %d", act, line, c.act, c.line)
			}
			if string(got) != c.want {
				t.Errorf("new content = %q\nwant         %q", got, c.want)
			}
			if string(old) != c.old {
				t.Errorf("Compute changed its input")
			}
		})
	}
}

// TestComputeRemove pins the remove transform: it undoes Compute and nothing else.
func TestComputeRemove(t *testing.T) {
	t.Run("round-trip", func(t *testing.T) {
		for _, x := range []string{
			"",
			"a\n",
			"a\nb\n",
			"# one\n\n# two\nexport A=1\n",
			crlf("a\nb\n"),
			"no blank line at the end\n  \tindented\n",
		} {
			next, act, _, err := Compute([]byte(x), bashBlock)
			if err != nil {
				t.Fatal(err)
			}
			if act != Insert {
				t.Fatalf("%q: install action %v", x, act)
			}
			back, bact, err := ComputeRemove(next)
			if err != nil || bact != Remove {
				t.Fatalf("%q: remove = %v, %v", x, bact, err)
			}
			if string(back) != x {
				t.Errorf("remove(install(%q)) = %q", x, back)
			}
		}
	})
	t.Run("the-one-limit", func(t *testing.T) {
		// A file that ended in a blank line got no second separator, so remove takes
		// that blank line away with the block (documented on ComputeRemove).
		next, _, _, _ := Compute([]byte("a\n\n"), bashBlock)
		back, _, _ := ComputeRemove(next)
		if string(back) != "a\n" {
			t.Errorf("remove(install(%q)) = %q, want %q", "a\n\n", back, "a\n")
		}
	})
	t.Run("middle-block-keeps-neighbours", func(t *testing.T) {
		old := "a\nb\n\n" + bashBlock + "y\nz\n"
		got, act, err := ComputeRemove([]byte(old))
		if err != nil || act != Remove || string(got) != "a\nb\ny\nz\n" {
			t.Errorf("got %q, %v, %v", got, act, err)
		}
	})
	t.Run("every-block", func(t *testing.T) {
		got, act, err := ComputeRemove([]byte("a\n" + staleBash + "m\n" + bashBlock))
		if err != nil || act != Remove || string(got) != "a\nm\n" {
			t.Errorf("got %q, %v, %v", got, act, err)
		}
	})
	t.Run("block-only-file-becomes-empty", func(t *testing.T) {
		got, act, err := ComputeRemove([]byte(bashBlock))
		if err != nil || act != Remove || len(got) != 0 {
			t.Errorf("got %q, %v, %v", got, act, err)
		}
	})
	t.Run("absent", func(t *testing.T) {
		for _, x := range []string{"", "a\nb\n", "eval \"$(my-workspace init bash)\"\n"} {
			got, act, err := ComputeRemove([]byte(x))
			if err != nil || act != Absent || string(got) != x {
				t.Errorf("%q: got %q, %v, %v", x, got, act, err)
			}
		}
	})
	t.Run("unterminated", func(t *testing.T) {
		x := "a\n" + BeginMarker + "\nb\n"
		got, act, err := ComputeRemove([]byte(x))
		if !errors.Is(err, ErrUnterminated) || act != Conflict || string(got) != x {
			t.Errorf("got %q, %v, %v", got, act, err)
		}
	})
}

func env(m map[string]string) func(string) string { return func(k string) string { return m[k] } }

func TestTargetFor(t *testing.T) {
	cases := []struct {
		name string
		sh   dialect.Shell
		env  map[string]string
		want string
	}{
		{"bash", dialect.Bash, map[string]string{"HOME": "/h"}, "/h/.bashrc"},
		{"zsh-home", dialect.Zsh, map[string]string{"HOME": "/h"}, "/h/.zshrc"},
		{"zsh-zdotdir", dialect.Zsh, map[string]string{"HOME": "/h", "ZDOTDIR": "/z"}, "/z/.zshrc"},
		{"zsh-relative-zdotdir", dialect.Zsh, map[string]string{"HOME": "/h", "ZDOTDIR": "z"}, "/h/.zshrc"},
		{"fish-home", dialect.Fish, map[string]string{"HOME": "/h"}, "/h/.config/fish/config.fish"},
		{"fish-xdg", dialect.Fish, map[string]string{"HOME": "/h", "XDG_CONFIG_HOME": "/x"}, "/x/fish/config.fish"},
		{"fish-relative-xdg", dialect.Fish, map[string]string{"HOME": "/h", "XDG_CONFIG_HOME": "x"}, "/h/.config/fish/config.fish"},
		{"bash-ignores-zdotdir", dialect.Bash, map[string]string{"HOME": "/h", "ZDOTDIR": "/z"}, "/h/.bashrc"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, err := TargetFor(c.sh, env(c.env))
			if err != nil || got != c.want {
				t.Errorf("TargetFor = %q, %v; want %q", got, err, c.want)
			}
		})
	}
	for _, home := range []string{"", "rel/home"} {
		if got, err := TargetFor(dialect.Bash, env(map[string]string{"HOME": home})); err == nil {
			t.Errorf("HOME=%q: TargetFor = %q, want an error", home, got)
		}
	}
}

// writeExe writes an executable regular file and returns its path.
func writeExe(t *testing.T, dir, name string) string {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestCoreRef(t *testing.T) {
	root := t.TempDir()
	root, _ = filepath.EvalSymlinks(root)
	bin := filepath.Join(root, "bin")
	core := writeExe(t, bin, "my-workspace")
	other := writeExe(t, filepath.Join(root, "other"), "my-workspace")
	odd := writeExe(t, filepath.Join(root, "x y'z"), "my-workspace")
	link := filepath.Join(root, "linkbin")
	if err := os.MkdirAll(link, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(core, filepath.Join(link, "my-workspace")); err != nil {
		t.Fatal(err)
	}
	path := func(entries ...string) func(string) string {
		return env(map[string]string{"PATH": strings.Join(entries, ":")})
	}

	for _, sh := range []dialect.Shell{dialect.Bash, dialect.Zsh, dialect.Fish} {
		t.Run(string(sh), func(t *testing.T) {
			quoted := func(p string) string {
				q, err := sh.Quote(p)
				if err != nil {
					t.Fatal(err)
				}
				return q
			}
			cases := []struct {
				name, core string
				getenv     func(string) string
				want       string
			}{
				{"on-path", core, path(bin), "my-workspace"},
				{"relative-and-empty-entries-skipped", core, path("", "bin", ".", bin), "my-workspace"},
				{"symlink-to-the-core", core, path(link), "my-workspace"},
				{"core-given-through-a-link", filepath.Join(link, "my-workspace"), path(bin), "my-workspace"},
				{"another-binary-first", core, path(filepath.Join(root, "other"), bin), quoted(core)},
				{"path-without-the-core", other, path(bin), quoted(other)},
				{"not-on-path-at-all", core, path(filepath.Join(root, "nowhere")), quoted(core)},
				{"empty-path", core, path(), quoted(core)},
				{"space-and-single-quote", odd, path(bin), quoted(odd)},
			}
			for _, c := range cases {
				got, err := CoreRef(sh, c.core, c.getenv)
				if err != nil || got != c.want {
					t.Errorf("%s: CoreRef = %q, %v; want %q", c.name, got, err, c.want)
				}
			}
			if got, _ := CoreRef(sh, odd, path(bin)); !strings.Contains(got, "x y") {
				t.Errorf("quoted path lost its space: %q", got)
			}
		})
	}
	if _, err := CoreRef(dialect.Bash, "relative/my-workspace", path(bin)); err == nil {
		t.Error("a relative core path was accepted")
	}
}

func readBytes(t *testing.T, p string) []byte {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func listing(t *testing.T, dir string) []string {
	t.Helper()
	es, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range es {
		names = append(names, e.Name())
	}
	sort.Strings(names)
	return names
}

// applyEnv is a home under a temp dir with a my-workspace on PATH.
type applyEnv struct {
	home, state, core string
	getenv            func(string) string
}

func newApplyEnv(t *testing.T) applyEnv {
	t.Helper()
	root, _ := filepath.EvalSymlinks(t.TempDir())
	home := filepath.Join(root, "home")
	if err := os.MkdirAll(home, 0o755); err != nil {
		t.Fatal(err)
	}
	core := writeExe(t, filepath.Join(root, "bin"), "my-workspace")
	return applyEnv{
		home: home, state: filepath.Join(root, "state"), core: core,
		getenv: env(map[string]string{"HOME": home, "PATH": filepath.Dir(core)}),
	}
}

func (e applyEnv) session() *backup.Session {
	return backup.New(e.state, time.Date(2026, 11, 22, 12, 0, 0, 0, time.UTC))
}

// TestApply pins what Apply does to the disk (MIG-05, D-14.3, D-16, T-03-20, T-03-21).
func TestApply(t *testing.T) {
	t.Run("symlinked-rc-is-edited-at-its-target", func(t *testing.T) {
		e := newApplyEnv(t)
		dots := filepath.Join(filepath.Dir(e.home), "dotfiles")
		if err := os.MkdirAll(dots, 0o755); err != nil {
			t.Fatal(err)
		}
		realRC := filepath.Join(dots, "bashrc")
		old := "export A=1\nalias ll='ls -l'\n"
		if err := os.WriteFile(realRC, []byte(old), 0o640); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(realRC, 0o640); err != nil {
			t.Fatal(err)
		}
		link := filepath.Join(e.home, ".bashrc")
		if err := os.Symlink(realRC, link); err != nil {
			t.Fatal(err)
		}
		homeBefore, dotsBefore := listing(t, e.home), listing(t, dots)

		p, err := PlanInstall(dialect.Bash, e.core, e.getenv)
		if err != nil || p.Action != Insert {
			t.Fatalf("plan = %v, %v", p.Action, err)
		}
		if p.Path != link || p.Resolved != realRC {
			t.Errorf("Path, Resolved = %q, %q; want %q, %q", p.Path, p.Resolved, link, realRC)
		}
		s := e.session()
		if err := Apply(p, s); err != nil {
			t.Fatal(err)
		}

		if fi, err := os.Lstat(link); err != nil || fi.Mode()&os.ModeSymlink == 0 {
			t.Errorf("the link was replaced: %v, %v", fi, err)
		}
		if got := readBytes(t, realRC); string(got) != old+"\n"+bashBlock {
			t.Errorf("target = %q", got)
		}
		if fi, _ := os.Stat(realRC); fi.Mode().Perm() != 0o640 {
			t.Errorf("mode = %v, want 0640", fi.Mode().Perm())
		}
		if got := listing(t, e.home); !reflect.DeepEqual(got, homeBefore) {
			t.Errorf("home listing %v, was %v", got, homeBefore)
		}
		if got := listing(t, dots); !reflect.DeepEqual(got, dotsBefore) {
			t.Errorf("dotfiles listing %v, was %v (no lock or temp file may stay)", got, dotsBefore)
		}
		if got := readBytes(t, filepath.Join(s.Dir(), "rc", "bash", ".bashrc")); string(got) != old {
			t.Errorf("backup = %q, want the old bytes %q", got, old)
		}
	})

	t.Run("plain-file-keeps-its-mode-and-leaves-nothing-beside-it", func(t *testing.T) {
		e := newApplyEnv(t)
		rc := filepath.Join(e.home, ".bashrc")
		if err := os.WriteFile(rc, []byte("x\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		before := listing(t, e.home)
		p, err := PlanInstall(dialect.Bash, e.core, e.getenv)
		if err != nil {
			t.Fatal(err)
		}
		if err := Apply(p, e.session()); err != nil {
			t.Fatal(err)
		}
		if fi, _ := os.Stat(rc); fi.Mode().Perm() != 0o600 {
			t.Errorf("mode = %v, want 0600", fi.Mode().Perm())
		}
		if got := listing(t, e.home); !reflect.DeepEqual(got, before) {
			t.Errorf("home listing %v, was %v", got, before)
		}
	})

	t.Run("missing-fish-config-directory-is-created-0755", func(t *testing.T) {
		old := syscall.Umask(0o022)
		defer syscall.Umask(old)
		e := newApplyEnv(t)
		p, err := PlanInstall(dialect.Fish, e.core, e.getenv)
		if err != nil || p.Action != Insert || len(p.Old) != 0 || p.Mode != 0o644 {
			t.Fatalf("plan = %+v, %v", p, err)
		}
		s := e.session()
		if err := Apply(p, s); err != nil {
			t.Fatal(err)
		}
		dir := filepath.Join(e.home, ".config", "fish")
		if fi, err := os.Stat(dir); err != nil || fi.Mode().Perm() != 0o755 {
			t.Errorf("fish dir = %v, %v; want 0755", fi, err)
		}
		if got := string(readBytes(t, filepath.Join(dir, "config.fish"))); got != Block(dialect.Fish, "my-workspace") {
			t.Errorf("config.fish = %q", got)
		}
		if s.Used() {
			t.Errorf("a backup folder was made for a file that did not exist")
		}
	})

	t.Run("install-twice-changes-nothing", func(t *testing.T) {
		e := newApplyEnv(t)
		rc := filepath.Join(e.home, ".bashrc")
		if err := os.WriteFile(rc, []byte("a\nb\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		p, _ := PlanInstall(dialect.Bash, e.core, e.getenv)
		if err := Apply(p, e.session()); err != nil {
			t.Fatal(err)
		}
		first := readBytes(t, rc)
		p2, err := PlanInstall(dialect.Bash, e.core, e.getenv)
		if err != nil || p2.Action != Unchanged {
			t.Fatalf("second plan = %v, %v", p2.Action, err)
		}
		s := backup.New(filepath.Join(e.state, "second"), time.Now())
		if err := Apply(p2, s); err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(readBytes(t, rc), first) || s.Used() {
			t.Errorf("an Unchanged plan wrote or backed up")
		}
	})

	t.Run("remove-restores-the-original", func(t *testing.T) {
		e := newApplyEnv(t)
		rc := filepath.Join(e.home, ".bashrc")
		orig := "export A=1\n\n# tail\n"
		if err := os.WriteFile(rc, []byte(orig), 0o644); err != nil {
			t.Fatal(err)
		}
		p, _ := PlanInstall(dialect.Bash, e.core, e.getenv)
		if err := Apply(p, e.session()); err != nil {
			t.Fatal(err)
		}
		r, err := PlanRemove(dialect.Bash, e.getenv)
		if err != nil || r.Action != Remove {
			t.Fatalf("remove plan = %v, %v", r.Action, err)
		}
		if err := Apply(r, backup.New(filepath.Join(e.state, "rm"), time.Now())); err != nil {
			t.Fatal(err)
		}
		if got := string(readBytes(t, rc)); got != orig {
			t.Errorf("after remove: %q, want %q", got, orig)
		}
	})

	t.Run("a-file-that-changed-since-the-plan-is-not-touched", func(t *testing.T) {
		e := newApplyEnv(t)
		rc := filepath.Join(e.home, ".bashrc")
		if err := os.WriteFile(rc, []byte("a\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		p, _ := PlanInstall(dialect.Bash, e.core, e.getenv)
		if err := os.WriteFile(rc, []byte("a\nb\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := Apply(p, e.session()); err == nil || !strings.Contains(err.Error(), "changed since the preview") {
			t.Errorf("Apply = %v, want the changed-since-preview refusal", err)
		}
		if got := string(readBytes(t, rc)); got != "a\nb\n" {
			t.Errorf("file = %q, want it untouched", got)
		}
	})
}

func TestPlanRefusals(t *testing.T) {
	t.Run("not-a-regular-file", func(t *testing.T) {
		e := newApplyEnv(t)
		if err := os.Mkdir(filepath.Join(e.home, ".bashrc"), 0o755); err != nil {
			t.Fatal(err)
		}
		_, err := PlanInstall(dialect.Bash, e.core, e.getenv)
		want := filepath.Join(e.home, ".bashrc") + " is not a regular file you own; not touching it"
		if err == nil || err.Error() != want {
			t.Errorf("err = %v, want %q", err, want)
		}
	})
	t.Run("unterminated-names-the-file", func(t *testing.T) {
		e := newApplyEnv(t)
		rc := filepath.Join(e.home, ".bashrc")
		if err := os.WriteFile(rc, []byte(BeginMarker+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		for name, f := range map[string]func() error{
			"install": func() error { _, err := PlanInstall(dialect.Bash, e.core, e.getenv); return err },
			"remove":  func() error { _, err := PlanRemove(dialect.Bash, e.getenv); return err },
		} {
			want := "unterminated my-workspace block in " + rc + "; not touching it"
			if err := f(); err == nil || err.Error() != want {
				t.Errorf("%s: err = %v, want %q", name, err, want)
			}
		}
	})
	t.Run("bigger-than-1-MiB", func(t *testing.T) {
		e := newApplyEnv(t)
		if err := os.WriteFile(filepath.Join(e.home, ".bashrc"), bytes.Repeat([]byte("x\n"), 600<<10), 0o644); err != nil {
			t.Fatal(err)
		}
		if _, err := PlanInstall(dialect.Bash, e.core, e.getenv); err == nil {
			t.Error("an rc file over 1 MiB was read")
		}
	})
}

func TestDetect(t *testing.T) {
	e := newApplyEnv(t)
	rc := filepath.Join(e.home, ".bashrc")
	write := func(s string) {
		t.Helper()
		if err := os.WriteFile(rc, []byte(s), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	check := func(name string, want Status) {
		t.Helper()
		want.Shell, want.Path = dialect.Bash, rc
		got, err := Detect(dialect.Bash, e.core, e.getenv)
		if err != nil || got != want {
			t.Errorf("%s: Detect = %+v, %v; want %+v", name, got, err, want)
		}
	}
	check("missing file", Status{})
	write("a\n")
	check("no hook", Status{})
	write("a\n\n" + bashBlock)
	check("current block", Status{Installed: true, Managed: true, Line: 3})
	write(staleBash)
	check("stale block", Status{Installed: true, Managed: true, Stale: true, Line: 1})
	write("x\neval \"$(my-workspace init bash)\"\n")
	check("hand-written line", Status{Installed: true, Line: 2})
	write(BeginMarker + "\n")
	if _, err := Detect(dialect.Bash, e.core, e.getenv); !errors.Is(err, ErrUnterminated) {
		t.Errorf("broken block: err = %v", err)
	}
}

func TestPreview(t *testing.T) {
	e := newApplyEnv(t)
	rc := filepath.Join(e.home, ".bashrc")
	preview := func(old string, remove bool) string {
		t.Helper()
		if err := os.WriteFile(rc, []byte(old), 0o644); err != nil {
			t.Fatal(err)
		}
		var p Plan
		var err error
		if remove {
			p, err = PlanRemove(dialect.Bash, e.getenv)
		} else {
			p, err = PlanInstall(dialect.Bash, e.core, e.getenv)
		}
		if err != nil {
			t.Fatal(err)
		}
		var b bytes.Buffer
		Preview(&b, p, e.home)
		return b.String()
	}
	plus := func(s string) string {
		var out strings.Builder
		for _, l := range strings.Split(strings.TrimSuffix(s, "\n"), "\n") {
			out.WriteString("+ " + l + "\n")
		}
		return out.String()
	}
	minus := func(s string) string { return strings.ReplaceAll(plus(s), "+ ", "- ") }

	if got, want := preview("a\n", false), "--- ~/.bashrc\n+ \n"+plus(bashBlock); got != want {
		t.Errorf("insert preview:\n%s\nwant:\n%s", got, want)
	}
	if got, want := preview("a", false), "--- ~/.bashrc\n+ \n"+plus(bashBlock); got != want {
		t.Errorf("insert (no trailing newline) preview:\n%s\nwant:\n%s", got, want)
	}
	if got, want := preview("a\n"+staleBash+"b\n", false), "--- ~/.bashrc\n"+minus(staleBash)+plus(bashBlock); got != want {
		t.Errorf("replace preview:\n%s\nwant:\n%s", got, want)
	}
	if got, want := preview("a\n\n"+bashBlock, true), "--- ~/.bashrc\n- \n"+minus(bashBlock); got != want {
		t.Errorf("remove preview:\n%s\nwant:\n%s", got, want)
	}
	if got, want := preview("a\n"+bashBlock, false), "~/.bashrc: already up to date\n"; got != want {
		t.Errorf("unchanged preview = %q, want %q", got, want)
	}
	if got, want := preview("x\neval \"$(my-workspace init bash)\"\n", false),
		"already hooked by line 2 of ~/.bashrc (not managed by hook install)\n"; got != want {
		t.Errorf("unmanaged preview = %q, want %q", got, want)
	}
	if got, want := preview("a\n", true), "~/.bashrc: no my-workspace block to remove\n"; got != want {
		t.Errorf("absent preview = %q, want %q", got, want)
	}
}
