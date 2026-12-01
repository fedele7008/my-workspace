package cli

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"my-workspace/internal/dialect"
	"my-workspace/internal/embedded"
	"my-workspace/internal/formrun"
	"my-workspace/internal/install"
	"my-workspace/internal/paths"
)

// fakeAddon is one add-on of a fake release payload.
type fakeAddon struct {
	name, version string
	wraps         []string
	body, sha     string
}

// fakeAddonBody is a script add-on answering __manifest for name at version
// with one command (id <name>-jump, default name <name>j) and the given wraps.
func fakeAddonBody(name, version string, wraps []string) string {
	return fakeAddonBodyCmd(name, version, name, wraps)
}

// fakeAddonBodyCmd is fakeAddonBody with a command id other than the add-on's
// name (kube's wrapper command is kubectl).
func fakeAddonBodyCmd(name, version, cmdID string, wraps []string) string {
	ws := make([]string, 0, len(wraps))
	for _, w := range wraps {
		ws = append(ws, fmt.Sprintf(`{"command":"%s","summary":"wraps %s"}`, w, w))
	}
	m := fmt.Sprintf(`{"protocol":1,"name":"%s","version":"%s","summary":"%s things",`+
		`"commands":[{"id":"%s","default_name":"%sj","summary":"jump"}],"wraps":[%s]}`,
		name, version, name, cmdID, cmdID, strings.Join(ws, ","))
	return "#!/bin/sh\nif [ \"$1\" = __manifest ]; then\n  printf '%s\\n' '" + m + "'\nfi\n"
}

func newFakeAddon(name, version string, wraps ...string) fakeAddon {
	return newFakeAddonCmd(name, version, name, wraps...)
}

// newFakeAddonCmd is newFakeAddon whose one command has the id cmdID.
func newFakeAddonCmd(name, version, cmdID string, wraps ...string) fakeAddon {
	body := fakeAddonBodyCmd(name, version, cmdID, wraps)
	sum := sha256.Sum256([]byte(body))
	return fakeAddon{name: name, version: version, wraps: wraps, body: body, sha: hex.EncodeToString(sum[:])}
}

// stubEmbedded makes install see a release payload holding adds: the index
// seam lists them and the obtain seam hands out their bytes as the embedded
// copy. With no adds it plays a dev build (no payload at all).
func stubEmbedded(t *testing.T, adds ...fakeAddon) {
	t.Helper()
	oldIndex, oldObtain := embeddedIndex, obtainAddon
	t.Cleanup(func() { embeddedIndex, obtainAddon = oldIndex, oldObtain })
	byName := map[string]fakeAddon{}
	var entries []embedded.Entry
	for _, a := range adds {
		byName[a.name] = a
		entries = append(entries, embedded.Entry{
			Name: a.name, Version: a.version, Summary: a.name + " things", Protocol: 1,
			Wraps: a.wraps, SHA256: a.sha, Size: int64(len(a.body)), File: "my-workspace-" + a.name + ".gz",
		})
	}
	embeddedIndex = func() ([]embedded.Entry, string, bool) {
		if len(adds) == 0 {
			return nil, "", false
		}
		return entries, Version, true
	}
	obtainAddon = func(r install.ObtainRequest) (install.Origin, error) {
		a, ok := byName[r.Name]
		if !ok {
			return install.Origin{}, fmt.Errorf("this source has no add-on %s", r.Name)
		}
		body := a.body
		return install.Origin{
			Open:     func() (io.ReadCloser, error) { return io.NopCloser(strings.NewReader(body)), nil },
			SHA256:   a.sha,
			Version:  a.version,
			Source:   install.SourceEmbedded,
			Protocol: 1,
		}, nil
	}
}

// setVersion plays a core of version v.
func setVersion(t *testing.T, v string) {
	t.Helper()
	old := Version
	Version = v
	t.Cleanup(func() { Version = old })
}

// playUser pins a non-root euid (the Docker build stage runs tests as root).
func playUser(t *testing.T) {
	t.Helper()
	old := geteuid
	geteuid = func() int { return 1000 }
	t.Cleanup(func() { geteuid = old })
}

// installHome is a temp home for install runs: isolated dirs, a plain user,
// no shell named, PATH holding only an empty folder.
func installHome(t *testing.T) string {
	t.Helper()
	home := isolateInstallEnv(t)
	playUser(t)
	for _, v := range []string{"SHELL", "MW_SHELL", "ZDOTDIR"} {
		t.Setenv(v, "")
	}
	t.Setenv("PATH", t.TempDir())
	return home
}

func stateDir(t *testing.T) string {
	t.Helper()
	dirs, _, err := paths.Resolve(os.Getenv)
	if err != nil {
		t.Fatal(err)
	}
	return dirs.State
}

func corePathIn(home string) string { return filepath.Join(home, ".local", "bin", "my-workspace") }

func TestPlanHooksUsesGivenCorePath(t *testing.T) {
	home := hookHome(t)
	t.Setenv("PATH", t.TempDir())
	var errb strings.Builder
	plans, failed := planHooks(&errb, []dialect.Shell{dialect.Bash}, "/x/bin/my-workspace", false)
	if failed || len(plans) != 1 {
		t.Fatalf("planHooks = %d plans, failed %v; stderr %q", len(plans), failed, errb.String())
	}
	p := plans[0]
	if p.Path != filepath.Join(home, ".bashrc") {
		t.Errorf("plan path %s", p.Path)
	}
	if !strings.Contains(string(p.New), "'/x/bin/my-workspace' init bash") {
		t.Errorf("block does not call the given core:\n%s", p.New)
	}
	exe, _ := os.Executable()
	if strings.Contains(string(p.New), exe) {
		t.Errorf("block names the running binary:\n%s", p.New)
	}

	// PATH finding the given core: the bare name.
	bin := t.TempDir()
	core := writeExe(t, bin, "my-workspace", "#!/bin/sh\n")
	t.Setenv("PATH", bin)
	plans, failed = planHooks(&errb, []dialect.Shell{dialect.Bash}, core, false)
	if failed || len(plans) != 1 || !strings.Contains(string(plans[0].New), "eval \"$(my-workspace init bash)\"") {
		t.Fatalf("bare name: %v %+v", failed, plans)
	}

	// A damaged rc file is reported and skipped; the other shell still plans.
	if err := os.WriteFile(filepath.Join(home, ".zshrc"), []byte("# >>> my-workspace >>>\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	errb.Reset()
	plans, failed = planHooks(&errb, []dialect.Shell{dialect.Zsh, dialect.Bash}, core, false)
	if !failed || len(plans) != 1 || plans[0].Shell != dialect.Bash ||
		!strings.Contains(errb.String(), "unterminated my-workspace block") {
		t.Errorf("damaged zshrc: failed %v, %d plans, stderr %q", failed, len(plans), errb.String())
	}
}

func TestApplyHooksBacksUp(t *testing.T) {
	home := hookHome(t)
	rc := filepath.Join(home, ".bashrc")
	if err := os.WriteFile(rc, []byte("export A=1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	var errb strings.Builder
	plans, _ := planHooks(&errb, []dialect.Shell{dialect.Bash}, "/x/bin/my-workspace", false)
	if err := applyHooks(&errb, filepath.Join(home, "state"), plans, false); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(errb.String(), "hook: installed in "+rc) || !strings.Contains(errb.String(), "hook: backup in ") {
		t.Errorf("stderr %q", errb.String())
	}
	plans, _ = planHooks(&errb, []dialect.Shell{dialect.Bash}, "", true)
	errb.Reset()
	if err := applyHooks(&errb, filepath.Join(home, "state"), plans, true); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(rc); string(b) != "export A=1\n" || !strings.Contains(errb.String(), "hook: removed from "+rc) {
		t.Errorf("after remove %q, stderr %q", b, errb.String())
	}
}

// TestInstallAddonChoice: which add-ons an install takes (truth 2, adopted
// open question 1).
func TestInstallAddonChoice(t *testing.T) {
	repo, rbt := newFakeAddon("repo", "9.9.9-test"), newFakeAddon("rbt", "9.9.9-test", "rbt")
	kube := newFakeAddonCmd("kube", "9.9.9-test", "kubectl", "kubectl")
	cases := []struct {
		name     string
		opts     installOpts
		recorded []string
		tty      bool
		want     []string
		hint     bool
	}{
		{name: "flag one", opts: installOpts{addons: "repo", addonsGiven: true}, want: []string{"repo"}},
		{name: "flag all", opts: installOpts{addons: "all", addonsGiven: true}, want: []string{"repo", "rbt", "kube"}},
		{name: "flag none", opts: installOpts{addons: "none", addonsGiven: true}, want: nil},
		{name: "kept", recorded: []string{"repo"}, tty: true, want: []string{"repo"}},
		{name: "terminal", tty: true, want: []string{"rbt"}},
		{name: "no terminal", want: nil, hint: true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			installHome(t)
			setVersion(t, "9.9.9-test")
			stubEmbedded(t, repo, rbt, kube)
			rec := install.Record{Schema: 1}
			if c.recorded != nil {
				rec.Core = &install.Component{Version: "9.9.9-test"}
				rec.Addons = map[string]install.Component{}
				for _, n := range c.recorded {
					rec.Addons[n] = install.Component{Version: "9.9.9-test"}
				}
			}
			oldTTY, oldChoose := openInstallTTY, chooseAddons
			t.Cleanup(func() { openInstallTTY, chooseAddons = oldTTY, oldChoose })
			asked := false
			if c.tty {
				openInstallTTY = func() (*os.File, error) { return os.Open(os.DevNull) }
			}
			chooseAddons = func(_ *os.File, entries []embedded.Entry, pre map[string]bool) ([]string, error) {
				asked = true
				if len(entries) != 3 {
					t.Errorf("form offered %d add-ons", len(entries))
				}
				// rbt and kube wrap rbt and kubectl, which are not on PATH:
				// not preselected.
				if !pre["repo"] || pre["rbt"] || pre["kube"] {
					t.Errorf("preselect = %v", pre)
				}
				return []string{"rbt"}, nil
			}
			cmd, errb := installCmd()
			e, err := openInstallEnv(cmd, "")
			if err != nil {
				t.Fatal(err)
			}
			got, err := e.addonSet(c.opts, rec)
			if err != nil {
				t.Fatalf("addonSet: %v", err)
			}
			if !slices.Equal(got, c.want) {
				t.Errorf("set = %v, want %v", got, c.want)
			}
			if asked != (c.name == "terminal") {
				t.Errorf("form asked = %v", asked)
			}
			hint := "add add-ons with: my-workspace addons install <name> (available: repo, rbt, kube)"
			if strings.Contains(errb.String(), hint) != c.hint {
				t.Errorf("hint shown = %v, stderr %q", !c.hint, errb.String())
			}
		})
	}

	t.Run("all needs a payload", func(t *testing.T) {
		installHome(t)
		stubEmbedded(t)
		cmd, errb := installCmd()
		e, err := openInstallEnv(cmd, "")
		if err != nil {
			t.Fatal(err)
		}
		_, err = e.addonSet(installOpts{addons: "all", addonsGiven: true}, install.Record{Schema: 1})
		var xe *exitError
		if !errors.As(err, &xe) || xe.code != 1 || !strings.Contains(errb.String(), "no embedded add-ons") {
			t.Errorf("err %v, stderr %q", err, errb.String())
		}
	})
	t.Run("bad name", func(t *testing.T) {
		installHome(t)
		stubEmbedded(t, repo)
		cmd, _ := installCmd()
		e, err := openInstallEnv(cmd, "")
		if err != nil {
			t.Fatal(err)
		}
		var ue *usageError
		if _, err := e.addonSet(installOpts{addons: "Repo", addonsGiven: true}, install.Record{Schema: 1}); !errors.As(err, &ue) {
			t.Errorf("err %v, want a usage error", err)
		}
	})
	t.Run("form cancelled", func(t *testing.T) {
		installHome(t)
		stubEmbedded(t, repo, rbt)
		oldTTY, oldChoose := openInstallTTY, chooseAddons
		t.Cleanup(func() { openInstallTTY, chooseAddons = oldTTY, oldChoose })
		openInstallTTY = func() (*os.File, error) { return os.Open(os.DevNull) }
		chooseAddons = func(*os.File, []embedded.Entry, map[string]bool) ([]string, error) {
			return nil, formrun.ErrFormCancelled
		}
		cmd, errb := installCmd()
		e, err := openInstallEnv(cmd, "")
		if err != nil {
			t.Fatal(err)
		}
		_, err = e.addonSet(installOpts{}, install.Record{Schema: 1})
		var xe *exitError
		if !errors.As(err, &xe) || xe.code != 1 || !strings.Contains(errb.String(), "nothing was installed") {
			t.Errorf("err %v, stderr %q", err, errb.String())
		}
	})
}

// runInstallCLI runs `my-workspace install args...` through Run.
func runInstallCLI(t *testing.T, args ...string) (int, string) {
	t.Helper()
	rc, out, errs := runCLI(append([]string{"install"}, args...)...)
	if out != "" {
		t.Errorf("install wrote to stdout: %q", out)
	}
	return rc, errs
}

// recordCore writes a record whose core is version v at the default path.
func recordCore(t *testing.T, home, v string) {
	t.Helper()
	if err := install.UpdateRecord(stateDir(t), func(r *install.Record) error {
		r.Core = &install.Component{Version: v, Path: corePathIn(home), Source: install.SourceSelf}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func readOrEmpty(t *testing.T, p string) string {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	return string(b)
}

// TestInstallVersionGate: repair, upgrade, downgrade and replace, with the
// downgrade question (D-07, D-16 style).
func TestInstallVersionGate(t *testing.T) {
	cases := []struct {
		name, core, recorded, existing string
		args                           []string
		tty, answer                    bool
		code                           int
		line                           string
		changed                        bool
	}{
		{name: "repair", core: "9.9.9-test", recorded: "9.9.9-test", code: 0,
			line: "core 9.9.9-test -> 9.9.9-test (repair) at ~/.local/bin/my-workspace", changed: true},
		{name: "upgrade", core: "9.9.9-test", recorded: "9.9.8-test", code: 0,
			line: "core 9.9.8-test -> 9.9.9-test (upgrade) at ~/.local/bin/my-workspace", changed: true},
		{name: "downgrade no terminal", core: "9.9.8-test", recorded: "9.9.9-test", code: 2,
			line: "needs --yes"},
		{name: "downgrade yes", core: "9.9.8-test", recorded: "9.9.9-test", args: []string{"--yes"}, code: 0,
			line: "core 9.9.9-test -> 9.9.8-test (downgrade) at ~/.local/bin/my-workspace", changed: true},
		{name: "downgrade declined", core: "9.9.8-test", recorded: "9.9.9-test", tty: true, answer: false, code: 1,
			line: "nothing was changed"},
		{name: "downgrade accepted", core: "9.9.8-test", recorded: "9.9.9-test", tty: true, answer: true, code: 0,
			line: "(downgrade)", changed: true},
		{name: "hand install", core: "9.9.9-test", existing: "9.9.8-test", code: 0,
			line: "core 9.9.8-test -> 9.9.9-test (upgrade) at ~/.local/bin/my-workspace", changed: true},
		{name: "dev core", core: "dev", recorded: "9.9.9-test", code: 0,
			line: "core 9.9.9-test -> dev (replace) at ~/.local/bin/my-workspace", changed: true},
		{name: "dev record", core: "9.9.9-test", recorded: "dev", code: 0,
			line: "core dev -> 9.9.9-test (replace) at ~/.local/bin/my-workspace", changed: true},
		{name: "first", core: "9.9.9-test", code: 0,
			line: "core 9.9.9-test (new) at ~/.local/bin/my-workspace", changed: true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			home := installHome(t)
			setVersion(t, c.core)
			stubEmbedded(t)
			if c.recorded != "" {
				recordCore(t, home, c.recorded)
			}
			if c.existing != "" {
				writeExe(t, filepath.Dir(corePathIn(home)), "my-workspace",
					"#!/bin/sh\necho 'my-workspace "+c.existing+" (protocol 1)'\n")
			}
			beforeRec := readOrEmpty(t, install.RecordPath(stateDir(t)))
			beforeCore := readOrEmpty(t, corePathIn(home))
			old := confirmApply
			t.Cleanup(func() { confirmApply = old })
			asked := ""
			confirmApply = func(p string) (bool, bool) { asked = p; return c.answer, c.tty }
			code, stderr := runInstallCLI(t, append([]string{"--no-hook", "--addons", "none"}, c.args...)...)
			if code != c.code || !strings.Contains(stderr, c.line) {
				t.Fatalf("rc = %d (want %d), stderr lacks %q:\n%s", code, c.code, c.line, stderr)
			}
			if c.tty && !strings.Contains(asked, "older") {
				t.Errorf("downgrade prompt %q", asked)
			}
			afterRec := readOrEmpty(t, install.RecordPath(stateDir(t)))
			afterCore := readOrEmpty(t, corePathIn(home))
			if changed := afterRec != beforeRec || afterCore != beforeCore; changed != c.changed {
				t.Errorf("files changed = %v, want %v", changed, c.changed)
			}
			if !c.changed {
				return
			}
			rec, err := install.LoadRecord(stateDir(t))
			if err != nil || rec.Core == nil || rec.Core.Version != c.core {
				t.Errorf("record core %+v, %v", rec.Core, err)
			}
		})
	}
}

// TestInstallRecordWritten: the core and the add-on land in installed.yaml
// with their sources; a given install source is recorded without its
// credentials.
func TestInstallRecordWritten(t *testing.T) {
	home := installHome(t)
	setVersion(t, "9.9.9-test")
	stubEmbedded(t, newFakeAddon("repo", "9.9.9-test"))
	code, stderr := runInstallCLI(t, "--addons", "repo", "--yes", "--no-hook")
	if code != 0 {
		t.Fatalf("rc = %d\n%s", code, stderr)
	}
	addonPath := filepath.Join(os.Getenv("MW_ADDON_DIR"), "my-workspace-repo")
	if !strings.Contains(stderr, "add-on repo 9.9.9-test (new) at ~/addons/my-workspace-repo") {
		t.Errorf("stderr lacks the add-on line:\n%s", stderr)
	}
	rec, err := install.LoadRecord(stateDir(t))
	if err != nil {
		t.Fatal(err)
	}
	if rec.Core == nil || rec.Core.Source != install.SourceSelf || rec.Core.Path != corePathIn(home) || rec.Core.Version != "9.9.9-test" {
		t.Errorf("core %+v", rec.Core)
	}
	if a, ok := rec.Addons["repo"]; !ok || a.Source != install.SourceEmbedded || a.Path != addonPath || a.Version != "9.9.9-test" {
		t.Errorf("repo %+v", a)
	}
	if fi, err := os.Stat(install.RecordPath(stateDir(t))); err != nil || fi.Mode().Perm() != 0o600 {
		t.Errorf("record mode %v %v", fi, err)
	}

	t.Setenv(install.EnvInstallSource, "https://u:p@m.example/r")
	if code, stderr := runInstallCLI(t, "--yes", "--no-hook"); code != 0 {
		t.Fatalf("again: rc = %d\n%s", code, stderr)
	}
	rec, err = install.LoadRecord(stateDir(t))
	if err != nil {
		t.Fatal(err)
	}
	if rec.Core.Source != "https://m.example/r" {
		t.Errorf("core source %q", rec.Core.Source)
	}
	if _, ok := rec.Addons["repo"]; !ok {
		t.Error("the kept add-on left the record")
	}
	if strings.Contains(readOrEmpty(t, install.RecordPath(stateDir(t))), "u:p") {
		t.Error("credentials in the record")
	}
}

// TestInstallRoot: under euid 0 only files under the prefix are written.
func TestInstallRoot(t *testing.T) {
	home := installHome(t)
	geteuid = func() int { return 0 }
	setVersion(t, "9.9.9-test")
	stubEmbedded(t, newFakeAddon("repo", "9.9.9-test"))
	prefix := filepath.Join(t.TempDir(), "usr", "local")
	t.Setenv("MW_ADDON_DIR", "")
	t.Setenv("SHELL", "/bin/bash")
	code, stderr := runInstallCLI(t, "--prefix", prefix, "--addons", "repo", "--yes")
	if code != 0 {
		t.Fatalf("rc = %d\n%s", code, stderr)
	}
	for _, p := range []string{
		filepath.Join(prefix, "bin", "my-workspace"),
		filepath.Join(prefix, "lib", "my-workspace", "addons", "my-workspace-repo"),
	} {
		if _, err := os.Stat(p); err != nil {
			t.Errorf("not placed: %v", err)
		}
	}
	for _, p := range []string{
		install.RecordPath(stateDir(t)),
		filepath.Join(os.Getenv("MW_CONFIG_DIR"), "config.yaml"),
		filepath.Join(home, ".bashrc"),
	} {
		if _, err := os.Stat(p); err == nil {
			t.Errorf("written under root: %s", p)
		}
	}
	for _, want := range []string{"running as root", "my-workspace addons enable repo", "my-workspace hook install"} {
		if !strings.Contains(stderr, want) {
			t.Errorf("stderr lacks %q:\n%s", want, stderr)
		}
	}
}

// TestInstallEnableRefusedExit1: an add-on whose wrapped command is missing
// stays installed, the enable command is printed and install exits 1 (A8).
func TestInstallEnableRefusedExit1(t *testing.T) {
	installHome(t)
	setVersion(t, "9.9.9-test")
	stubEmbedded(t, newFakeAddon("rbt", "9.9.9-test", "rbt"))
	code, stderr := runInstallCLI(t, "--addons", "rbt", "--yes", "--no-hook")
	if code != 1 || !strings.Contains(stderr, "my-workspace addons enable rbt") {
		t.Fatalf("rc = %d\n%s", code, stderr)
	}
	if _, err := os.Stat(filepath.Join(os.Getenv("MW_ADDON_DIR"), "my-workspace-rbt")); err != nil {
		t.Errorf("rbt not installed: %v", err)
	}
	rec, err := install.LoadRecord(stateDir(t))
	if err != nil || rec.Addons["rbt"].Version != "9.9.9-test" {
		t.Errorf("record %+v, %v", rec.Addons, err)
	}
}

// TestInstallShadowFlagRouted: --allow-shadow reaches only the add-on that has
// a command with that id.
func TestInstallShadowFlagRouted(t *testing.T) {
	installHome(t)
	setVersion(t, "9.9.9-test")
	stubEmbedded(t, newFakeAddon("repo", "9.9.9-test"), newFakeAddon("rbt", "9.9.9-test"),
		newFakeAddonCmd("kube", "9.9.9-test", "kubectl"))
	old := installEnable
	t.Cleanup(func() { installEnable = old })
	got := map[string][]string{}
	installEnable = func(e *installEnv, name string, yes bool, shadows []string) (bool, error) {
		if !yes {
			t.Errorf("%s enabled without yes", name)
		}
		got[name] = shadows
		return true, nil
	}
	code, stderr := runInstallCLI(t, "--addons", "all", "--yes", "--no-hook",
		"--allow-shadow", "rbt", "--allow-shadow", "kubectl")
	if code != 0 {
		t.Fatalf("rc = %d\n%s", code, stderr)
	}
	if len(got) != 3 || len(got["repo"]) != 0 || !slices.Equal(got["rbt"], []string{"rbt"}) ||
		!slices.Equal(got["kube"], []string{"kubectl"}) {
		t.Errorf("shadows routed %v", got)
	}

	// An id no installed add-on has is reported.
	got = map[string][]string{}
	code, stderr = runInstallCLI(t, "--addons", "repo", "--yes", "--no-hook", "--allow-shadow", "nope")
	if code != 0 || !strings.Contains(stderr, "--allow-shadow nope matches no installed add-on") {
		t.Errorf("rc = %d\n%s", code, stderr)
	}
}

func TestInstallHookShells(t *testing.T) {
	home := installHome(t)
	env := os.Getenv
	t.Setenv("SHELL", "/bin/zsh")
	if err := os.WriteFile(filepath.Join(home, ".bashrc"), []byte("# mine\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := installHookShells(nil, env); !slices.Equal(got, []dialect.Shell{dialect.Bash, dialect.Zsh}) {
		t.Errorf("default shells %v", got)
	}
	if got := installHookShells([]dialect.Shell{dialect.Fish}, env); !slices.Equal(got, []dialect.Shell{dialect.Fish}) {
		t.Errorf("--shell fish: %v", got)
	}
	// --no-hook: no rc file is planned or touched.
	setVersion(t, "9.9.9-test")
	stubEmbedded(t)
	if code, stderr := runInstallCLI(t, "--addons", "none", "--no-hook", "--yes"); code != 0 || strings.Contains(stderr, "hook") {
		t.Errorf("--no-hook: rc = %d\n%s", code, stderr)
	}
	if readOrEmpty(t, filepath.Join(home, ".bashrc")) != "# mine\n" {
		t.Error(".bashrc changed with --no-hook")
	}
	if _, err := os.Stat(filepath.Join(home, ".zshrc")); err == nil {
		t.Error(".zshrc written with --no-hook")
	}
}

// TestInstallHookNoTTY: without a terminal and --yes only the line is shown;
// the exit status stays 0 (unlike `hook install`).
func TestInstallHookNoTTY(t *testing.T) {
	home := installHome(t)
	setVersion(t, "9.9.9-test")
	stubEmbedded(t)
	t.Setenv("SHELL", "/bin/bash")
	rc := filepath.Join(home, ".bashrc")
	if err := os.WriteFile(rc, []byte("# mine\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	code, stderr := runInstallCLI(t, "--addons", "none")
	if code != 0 {
		t.Fatalf("rc = %d\n%s", code, stderr)
	}
	want := "add this line to ~/.bashrc:\n  eval \"$('" + corePathIn(home) + "' init bash)\"\n"
	if !strings.Contains(stderr, want) {
		t.Errorf("stderr lacks %q:\n%s", want, stderr)
	}
	if readOrEmpty(t, rc) != "# mine\n" {
		t.Error("rc file changed without a terminal or --yes")
	}
	exe, _ := os.Executable()
	if strings.Contains(stderr, exe+"' init") {
		t.Error("the line names the running binary")
	}
}

// TestInstallHookYes: --yes writes the block calling the installed core.
func TestInstallHookYes(t *testing.T) {
	home := installHome(t)
	setVersion(t, "9.9.9-test")
	stubEmbedded(t)
	t.Setenv("SHELL", "/bin/bash")
	rc := filepath.Join(home, ".bashrc")
	if err := os.WriteFile(rc, []byte("# mine\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	code, stderr := runInstallCLI(t, "--addons", "none", "--yes")
	if code != 0 || !strings.Contains(stderr, "hook: installed in "+rc) || !strings.Contains(stderr, "hook: backup in ") {
		t.Fatalf("rc = %d\n%s", code, stderr)
	}
	if got := readOrEmpty(t, rc); !strings.Contains(got, "eval \"$('"+corePathIn(home)+"' init bash)\"") {
		t.Errorf("rc = %q", got)
	}
	// With the installed core first on PATH the block uses the bare name.
	t.Setenv("PATH", filepath.Dir(corePathIn(home)))
	code, stderr = runInstallCLI(t, "--yes")
	if code != 0 || !strings.Contains(readOrEmpty(t, rc), "eval \"$(my-workspace init bash)\"") {
		t.Errorf("bare name: rc = %d\n%s\n%s", code, stderr, readOrEmpty(t, rc))
	}
	// Nothing left to change.
	code, stderr = runInstallCLI(t, "--yes")
	if code != 0 || !strings.Contains(stderr, "hook: already installed") {
		t.Errorf("again: rc = %d\n%s", code, stderr)
	}
}

// TestInstallHookTerminal: on a terminal the preview and one y/N.
func TestInstallHookTerminal(t *testing.T) {
	home := installHome(t)
	setVersion(t, "9.9.9-test")
	stubEmbedded(t)
	t.Setenv("SHELL", "/bin/bash")
	oldTTY, oldConfirm := openInstallTTY, confirmApply
	t.Cleanup(func() { openInstallTTY, confirmApply = oldTTY, oldConfirm })
	openInstallTTY = func() (*os.File, error) { return os.Open(os.DevNull) }
	asked := ""
	confirmApply = func(p string) (bool, bool) { asked = p; return false, true }
	code, stderr := runInstallCLI(t, "--addons", "none")
	if code != 0 || !strings.Contains(stderr, "--- ~/.bashrc") || asked != "Add the my-workspace hook to these files? [y/N] " {
		t.Fatalf("declined: rc = %d asked %q\n%s", code, asked, stderr)
	}
	if _, err := os.Stat(filepath.Join(home, ".bashrc")); err == nil {
		t.Error(".bashrc written after n")
	}
	confirmApply = func(string) (bool, bool) { return true, true }
	if code, stderr := runInstallCLI(t); code != 0 || !strings.Contains(stderr, "hook: installed in") {
		t.Errorf("accepted: rc = %d\n%s", code, stderr)
	}
}

func TestInstallPathAdvice(t *testing.T) {
	for _, c := range []struct{ shell, want string }{
		{"/bin/bash", "export PATH=\"$HOME/.local/bin:$PATH\""},
		{"/usr/bin/fish", "set -gx PATH $HOME/.local/bin $PATH"},
	} {
		home := installHome(t)
		setVersion(t, "9.9.9-test")
		stubEmbedded(t)
		t.Setenv("SHELL", c.shell)
		code, stderr := runInstallCLI(t, "--addons", "none", "--no-hook")
		if code != 0 || !strings.Contains(stderr, "~/.local/bin is not on PATH") || !strings.Contains(stderr, "\n  "+c.want+"\n") {
			t.Errorf("%s: rc = %d\n%s", c.shell, code, stderr)
		}
		t.Setenv("PATH", filepath.Join(home, ".local", "bin")+":"+os.Getenv("PATH"))
		if code, stderr := runInstallCLI(t, "--addons", "none", "--no-hook"); code != 0 || strings.Contains(stderr, "not on PATH") {
			t.Errorf("%s on PATH: rc = %d\n%s", c.shell, code, stderr)
		}
	}
}

func TestInstallFinalLine(t *testing.T) {
	installHome(t)
	setVersion(t, "9.9.9-test")
	stubEmbedded(t, newFakeAddon("repo", "9.9.9-test"))
	t.Setenv("SHELL", "/bin/bash")
	code, stderr := runInstallCLI(t, "--addons", "repo", "--yes")
	if code != 0 || !strings.HasSuffix(stderr, "\nopen a new terminal (or run exec $SHELL) to get the new functions\n") {
		t.Errorf("rc = %d\n%s", code, stderr)
	}
	for _, l := range strings.Split(strings.TrimRight(stderr, "\n"), "\n") {
		if len([]rune(l)) > 80 && !strings.Contains(l, "/") {
			t.Errorf("line longer than 80 columns: %q", l)
		}
	}
}

// TestInstallKeepsUnrecordedAddons (B-WR-03): with no install record (root
// installs write none; a hand install has none) the add-ons already in the
// add-on dir are the installed set, so a re-install upgrades them instead of
// treating the run as a first install.
func TestInstallKeepsUnrecordedAddons(t *testing.T) {
	repo, rbt := newFakeAddon("repo", "9.9.9-test"), newFakeAddon("rbt", "9.9.9-test", "rbt")
	withForm := func(t *testing.T) *bool {
		oldTTY, oldChoose := openInstallTTY, chooseAddons
		t.Cleanup(func() { openInstallTTY, chooseAddons = oldTTY, oldChoose })
		openInstallTTY = func() (*os.File, error) { return os.Open(os.DevNull) }
		asked := new(bool)
		chooseAddons = func(*os.File, []embedded.Entry, map[string]bool) ([]string, error) {
			*asked = true
			return []string{"rbt"}, nil
		}
		return asked
	}
	set := func(t *testing.T) ([]string, error) {
		cmd, _ := installCmd()
		e, err := openInstallEnv(cmd, "")
		if err != nil {
			t.Fatal(err)
		}
		return e.addonSet(installOpts{}, install.Record{Schema: 1})
	}

	t.Run("an add-on in the dir is kept", func(t *testing.T) {
		installHome(t)
		setVersion(t, "9.9.9-test")
		stubEmbedded(t, repo, rbt)
		asked := withForm(t)
		writeExe(t, os.Getenv("MW_ADDON_DIR"), "my-workspace-repo", "#!/bin/sh\n# old\n")
		got, err := set(t)
		if err != nil || !slices.Equal(got, []string{"repo"}) || *asked {
			t.Errorf("set = %v, err %v, form asked %v", got, err, *asked)
		}
	})
	t.Run("a core already there is a re-install", func(t *testing.T) {
		home := installHome(t)
		setVersion(t, "9.9.9-test")
		stubEmbedded(t, repo, rbt)
		asked := withForm(t)
		writeExe(t, filepath.Dir(corePathIn(home)), "my-workspace", "#!/bin/sh\n")
		got, err := set(t)
		if err != nil || len(got) != 0 || *asked {
			t.Errorf("set = %v, err %v, form asked %v", got, err, *asked)
		}
	})
	t.Run("a symlink is not ours to replace", func(t *testing.T) {
		home := installHome(t)
		setVersion(t, "9.9.9-test")
		stubEmbedded(t, repo, rbt)
		asked := withForm(t)
		dev := writeExe(t, filepath.Join(home, "dev"), "my-workspace-repo", "#!/bin/sh\n")
		if err := os.MkdirAll(os.Getenv("MW_ADDON_DIR"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(dev, filepath.Join(os.Getenv("MW_ADDON_DIR"), "my-workspace-repo")); err != nil {
			t.Fatal(err)
		}
		got, err := set(t)
		if err != nil || slices.Contains(got, "repo") {
			t.Errorf("set = %v, err %v, form asked %v", got, err, *asked)
		}
	})
	t.Run("root upgrades what is there", func(t *testing.T) {
		installHome(t)
		geteuid = func() int { return 0 }
		setVersion(t, "9.9.9-test")
		stubEmbedded(t, repo, rbt)
		prefix := filepath.Join(t.TempDir(), "usr", "local")
		t.Setenv("MW_ADDON_DIR", "")
		old := writeExe(t, filepath.Join(prefix, "lib", "my-workspace", "addons"), "my-workspace-repo", "#!/bin/sh\n# 9.9.8\n")
		code, stderr := runInstallCLI(t, "--prefix", prefix, "--yes")
		if code != 0 {
			t.Fatalf("rc = %d\n%s", code, stderr)
		}
		if b, _ := os.ReadFile(old); string(b) != repo.body {
			t.Errorf("the installed add-on was not upgraded:\n%s", b)
		}
		if exists(filepath.Join(filepath.Dir(old), "my-workspace-rbt")) {
			t.Error("an add-on that was never installed appeared")
		}
		if strings.Contains(stderr, "add add-ons with") {
			t.Errorf("the first-install hint was printed:\n%s", stderr)
		}
	})
}

// TestInstallYesSkipsForm (B-WR-04): --yes answers the add-on question with the
// form's own defaults (the add-ons whose wrapped commands are on PATH) instead
// of opening a form; without a terminal nothing changes (core only, hint).
func TestInstallYesSkipsForm(t *testing.T) {
	repo, rbt := newFakeAddon("repo", "9.9.9-test"), newFakeAddon("rbt", "9.9.9-test", "rbt")
	run := func(t *testing.T, tty bool) ([]string, string, bool) {
		installHome(t)
		setVersion(t, "9.9.9-test")
		stubEmbedded(t, repo, rbt)
		oldTTY, oldChoose := openInstallTTY, chooseAddons
		t.Cleanup(func() { openInstallTTY, chooseAddons = oldTTY, oldChoose })
		if tty {
			openInstallTTY = func() (*os.File, error) { return os.Open(os.DevNull) }
		}
		asked := false
		chooseAddons = func(*os.File, []embedded.Entry, map[string]bool) ([]string, error) {
			asked = true
			return nil, errors.New("the form must not open with --yes")
		}
		cmd, errb := installCmd()
		e, err := openInstallEnv(cmd, "")
		if err != nil {
			t.Fatal(err)
		}
		got, err := e.addonSet(installOpts{yes: true}, install.Record{Schema: 1})
		if err != nil {
			t.Fatalf("addonSet: %v", err)
		}
		return got, errb.String(), asked
	}

	t.Run("terminal", func(t *testing.T) {
		got, stderr, asked := run(t, true)
		// rbt wraps rbt, which is not on PATH: not in the default set.
		if asked || !slices.Equal(got, []string{"repo"}) || !strings.Contains(stderr, "add-ons chosen by --yes: repo") {
			t.Errorf("set = %v, form asked %v, stderr %q", got, asked, stderr)
		}
	})
	t.Run("no terminal", func(t *testing.T) {
		got, stderr, asked := run(t, false)
		if asked || len(got) != 0 || !strings.Contains(stderr, "add add-ons with: my-workspace addons install <name>") {
			t.Errorf("set = %v, form asked %v, stderr %q", got, asked, stderr)
		}
	})
}

// useRootHome points the passwd lookup of root's home at a temp file naming
// home.
func useRootHome(t *testing.T, home string) {
	t.Helper()
	f := filepath.Join(t.TempDir(), "passwd")
	if err := os.WriteFile(f, []byte("daemon:x:1:1::/usr/sbin:/bin/false\nroot:x:0:0:root:"+home+":/bin/sh\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	old := passwdFile
	passwdFile = f
	t.Cleanup(func() { passwdFile = old })
}

// TestInstallRootNeedsPrefix (B-WR-06): `sudo my-workspace install` that keeps
// the invoking user's HOME would write root-owned files under that user's
// ~/.local. It is refused (exit 2, nothing written) unless HOME is root's own
// home; --prefix is always fine.
func TestInstallRootNeedsPrefix(t *testing.T) {
	setup := func(t *testing.T) string {
		home := installHome(t)
		geteuid = func() int { return 0 }
		setVersion(t, "9.9.9-test")
		stubEmbedded(t, newFakeAddon("repo", "9.9.9-test"))
		t.Setenv("MW_ADDON_DIR", "")
		return home
	}
	t.Run("another user's home is refused", func(t *testing.T) {
		home := setup(t)
		useRootHome(t, "/root")
		before := treeOf(t, home)
		code, stderr := runInstallCLI(t, "--addons", "repo", "--yes", "--no-hook")
		if code != 2 {
			t.Fatalf("rc = %d\n%s", code, stderr)
		}
		for _, l := range strings.Split(stderr, "\n") {
			if len([]rune(l)) > 80 {
				t.Errorf("line over 80 columns: %q", l)
			}
		}
		for _, w := range []string{"as root, without --prefix", "--prefix /usr/local", "nothing was changed"} {
			if !strings.Contains(stderr, w) {
				t.Errorf("stderr lacks %q:\n%s", w, stderr)
			}
		}
		sameTree(t, "home", before, treeOf(t, home))
	})
	t.Run("root's own home is fine", func(t *testing.T) {
		home := setup(t)
		useRootHome(t, home)
		code, stderr := runInstallCLI(t, "--addons", "repo", "--yes", "--no-hook")
		if code != 0 {
			t.Fatalf("rc = %d\n%s", code, stderr)
		}
		if !exists(corePathIn(home)) {
			t.Error("core not installed")
		}
	})
	t.Run("--prefix is fine", func(t *testing.T) {
		setup(t)
		useRootHome(t, "/root")
		prefix := filepath.Join(t.TempDir(), "usr", "local")
		if code, stderr := runInstallCLI(t, "--prefix", prefix, "--addons", "repo", "--yes"); code != 0 {
			t.Fatalf("rc = %d\n%s", code, stderr)
		}
	})
	t.Run("addons install needs MW_ADDON_DIR", func(t *testing.T) {
		home := setup(t)
		useRootHome(t, "/root")
		before := treeOf(t, home)
		rc, _, errOut := addonsRun(t, "addons", "install", "repo", "--yes")
		if rc != 2 || !strings.Contains(errOut, "MW_ADDON_DIR") || !strings.Contains(errOut, "nothing was changed") {
			t.Errorf("rc = %d\n%s", rc, errOut)
		}
		sameTree(t, "home", before, treeOf(t, home))
	})
}

func TestRootHome(t *testing.T) {
	f := filepath.Join(t.TempDir(), "passwd")
	old := passwdFile
	t.Cleanup(func() { passwdFile = old })
	passwdFile = f
	for body, want := range map[string]string{
		"root:x:0:0:root:/var/root:/bin/sh\n":    "/var/root",
		"daemon:x:1:1::/x:/bin/false\n":          "/root",
		"toor:x:0:0::/home/toor/:/bin/sh\n":      "/home/toor",
		"root:x:0:0:root::/bin/sh\nroot2:x:0:0":  "/root",
		"bad line\nroot:x:0:0:root:/r:/bin/sh\n": "/r",
	} {
		if err := os.WriteFile(f, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		if got := rootHome(); got != want {
			t.Errorf("rootHome(%q) = %q, want %q", body, got, want)
		}
	}
	passwdFile = filepath.Join(t.TempDir(), "missing")
	if got := rootHome(); got != "/root" {
		t.Errorf("missing passwd: %q", got)
	}
}

// TestInstallNamedAddonsSource (B-WR-07): explicit add-on names on a build that
// embeds nothing are installed from --from (the help text and Long promise it);
// without any source they are refused with the hint that names --from. A name
// this build does not carry is fetched from the built-in source, and the
// command says so before it touches the network.
func TestInstallNamedAddonsSource(t *testing.T) {
	repo := newFakeAddon("repo", "9.9.9-test")
	open := func(t *testing.T) *installEnv {
		cmd, _ := installCmd()
		e, err := openInstallEnv(cmd, "")
		if err != nil {
			t.Fatal(err)
		}
		return e
	}
	noPayload := func(t *testing.T) {
		stubEmbedded(t, repo) // keeps the obtain seam serving repo
		embeddedIndex = func() ([]embedded.Entry, string, bool) { return nil, "", false }
	}

	t.Run("a dev core is refused before anything is written", func(t *testing.T) {
		installHome(t)
		setVersion(t, "dev")
		noPayload(t)
		cmd, errb := installCmd()
		e, err := openInstallEnv(cmd, "")
		if err != nil {
			t.Fatal(err)
		}
		_, err = e.addonSet(installOpts{addons: "repo", addonsGiven: true, from: t.TempDir()}, install.Record{Schema: 1})
		var xe *exitError
		if !errors.As(err, &xe) || !strings.Contains(errb.String(), noEmbeddedMsg) || !strings.Contains(errb.String(), "release binary") {
			t.Errorf("err %v, stderr %q", err, errb.String())
		}
	})
	t.Run("a release version without a payload takes --from", func(t *testing.T) {
		installHome(t)
		setVersion(t, "9.9.9-test")
		noPayload(t)
		got, err := open(t).addonSet(installOpts{addons: "repo", addonsGiven: true, from: t.TempDir()}, install.Record{Schema: 1})
		if err != nil || !slices.Equal(got, []string{"repo"}) {
			t.Errorf("set = %v, err %v", got, err)
		}
	})
	t.Run("a release version installs end to end", func(t *testing.T) {
		installHome(t)
		setVersion(t, "9.9.9-test")
		noPayload(t)
		code, stderr := runInstallCLI(t, "--addons", "repo", "--from", t.TempDir(), "--yes", "--no-hook")
		if code != 0 || !exists(filepath.Join(os.Getenv("MW_ADDON_DIR"), "my-workspace-repo")) {
			t.Errorf("rc = %d\n%s", code, stderr)
		}
	})
	t.Run("no payload and no source", func(t *testing.T) {
		installHome(t)
		setVersion(t, "9.9.9-test")
		noPayload(t)
		cmd, errb := installCmd()
		e, err := openInstallEnv(cmd, "")
		if err != nil {
			t.Fatal(err)
		}
		_, err = e.addonSet(installOpts{addons: "repo", addonsGiven: true}, install.Record{Schema: 1})
		var xe *exitError
		if !errors.As(err, &xe) || xe.code != 1 || !strings.Contains(errb.String(), noEmbeddedMsg) || !strings.Contains(errb.String(), "pass --from SRC") {
			t.Errorf("err %v, stderr %q", err, errb.String())
		}
	})
	t.Run("not carried, built-in source", func(t *testing.T) {
		installHome(t)
		stubEmbedded(t, repo)
		old := install.DefaultSource
		install.DefaultSource = "https://example.invalid/releases/{version}"
		t.Cleanup(func() { install.DefaultSource = old })
		cmd, errb := installCmd()
		e, err := openInstallEnv(cmd, "")
		if err != nil {
			t.Fatal(err)
		}
		got, err := e.addonSet(installOpts{addons: "repo,rbt", addonsGiven: true}, install.Record{Schema: 1})
		if err != nil || !slices.Equal(got, []string{"repo", "rbt"}) {
			t.Fatalf("set = %v, err %v", got, err)
		}
		if !strings.Contains(errb.String(), "add-on rbt is not in this build") || !strings.Contains(errb.String(), "built-in source") ||
			strings.Contains(errb.String(), "add-on repo") {
			t.Errorf("stderr %q", errb.String())
		}
		for _, l := range strings.Split(errb.String(), "\n") {
			if len([]rune(l)) > 80 {
				t.Errorf("line over 80 columns: %q", l)
			}
		}
	})
	t.Run("not carried, no source", func(t *testing.T) {
		installHome(t)
		stubEmbedded(t, repo)
		cmd, errb := installCmd()
		e, err := openInstallEnv(cmd, "")
		if err != nil {
			t.Fatal(err)
		}
		_, err = e.addonSet(installOpts{addons: "rbt", addonsGiven: true}, install.Record{Schema: 1})
		var xe *exitError
		if !errors.As(err, &xe) || !strings.Contains(errb.String(), "add-on rbt is not embedded in this build; pass --from") {
			t.Errorf("err %v, stderr %q", err, errb.String())
		}
	})
}

// interruptingObtain wraps the obtain seam: for the add-on named stopAt it
// sends sig to this very process (the command has installed its own handler)
// and waits for the request's context to end, as a download cut short would.
// It records the add-ons it was asked for.
func interruptingObtain(t *testing.T, stopAt string, sig syscall.Signal) *[]string {
	t.Helper()
	inner := obtainAddon
	t.Cleanup(func() { obtainAddon = inner })
	var asked []string
	obtainAddon = func(r install.ObtainRequest) (install.Origin, error) {
		asked = append(asked, r.Name)
		if r.Ctx == nil {
			t.Errorf("Obtain for %s got no context: signals are not wired", r.Name)
			return inner(r)
		}
		if r.Name != stopAt {
			return inner(r)
		}
		if err := syscall.Kill(os.Getpid(), sig); err != nil {
			t.Fatal(err)
		}
		select {
		case <-r.Ctx.Done():
			return install.Origin{}, r.Ctx.Err()
		case <-time.After(5 * time.Second):
			t.Error("the signal did not cancel the context")
			return inner(r)
		}
	}
	return &asked
}

// TestInstallInterrupted (A-WR-01): SIGINT, SIGTERM or SIGHUP during an install
// stops it between steps: what was placed is recorded, nothing later is
// started, and the exit is 130 with a short line.
func TestInstallInterrupted(t *testing.T) {
	for name, sig := range map[string]syscall.Signal{"SIGINT": syscall.SIGINT, "SIGTERM": syscall.SIGTERM, "SIGHUP": syscall.SIGHUP} {
		t.Run(name, func(t *testing.T) {
			installHome(t)
			setVersion(t, "9.9.9-test")
			stubEmbedded(t, newFakeAddon("repo", "9.9.9-test"), newFakeAddon("notes", "9.9.9-test"), newFakeAddon("todo", "9.9.9-test"))
			asked := interruptingObtain(t, "notes", sig)
			code, stderr := runInstallCLI(t, "--addons", "repo,notes,todo", "--yes", "--no-hook")
			if code != 130 {
				t.Fatalf("rc = %d\n%s", code, stderr)
			}
			if !slices.Equal(*asked, []string{"repo", "notes"}) {
				t.Errorf("obtain asked for %v; nothing after the interrupt may start", *asked)
			}
			if !strings.Contains(stderr, "interrupted; run the command again to finish") {
				t.Errorf("stderr lacks the interrupt line:\n%s", stderr)
			}
			if strings.Contains(stderr, "open a new terminal") {
				t.Errorf("went on after the interrupt:\n%s", stderr)
			}
			rec := readRecord(t)
			if _, ok := rec.Addons["repo"]; !ok || rec.Core == nil || len(rec.Addons) != 1 {
				t.Errorf("record %+v core %+v: must describe exactly what was placed", rec.Addons, rec.Core)
			}
			if !exists(filepath.Join(os.Getenv("MW_ADDON_DIR"), "my-workspace-repo")) || exists(filepath.Join(os.Getenv("MW_ADDON_DIR"), "my-workspace-notes")) {
				t.Error("the add-on dir does not match the record")
			}
			if ents, _ := filepath.Glob(filepath.Join(os.Getenv("MW_ADDON_DIR"), ".mw-stage-*")); len(ents) != 0 {
				t.Errorf("staging debris: %v", ents)
			}
		})
	}
}

// TestAddonsInstallInterrupted (A-WR-01): the same for `addons install`.
func TestAddonsInstallInterrupted(t *testing.T) {
	addonsInstallHome(t)
	stubEmbedded(t, newFakeAddon("repo", "9.9.9-test"), newFakeAddon("notes", "9.9.9-test"), newFakeAddon("todo", "9.9.9-test"))
	asked := interruptingObtain(t, "notes", syscall.SIGINT)
	rc, out, errOut := addonsRun(t, "addons", "install", "repo", "notes", "todo", "--yes")
	if rc != 130 || out != "" {
		t.Fatalf("rc = %d, stdout %q\n%s", rc, out, errOut)
	}
	if !slices.Equal(*asked, []string{"repo", "notes"}) {
		t.Errorf("obtain asked for %v", *asked)
	}
	if !strings.Contains(errOut, "interrupted; run the command again to finish") {
		t.Errorf("stderr lacks the interrupt line:\n%s", errOut)
	}
	if _, ok := readRecord(t).Addons["repo"]; !ok {
		t.Error("the add-on that was placed is not recorded")
	}
	if strings.Contains(errOut, "installed but not enabled") {
		t.Errorf("enable ran after the interrupt:\n%s", errOut)
	}
}
