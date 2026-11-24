package portable

import (
	"bytes"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"testing"
	"time"

	"my-workspace/internal/bundle"
)

// programBundle writes a bundle whose manifest records programs for this machine:
// progs maps an entry path (bin/my-workspace-g) to its bytes. The config is cfg and
// every named add-on has one data file. It returns the bundle's path.
func programBundle(t *testing.T, cfg string, progs map[string]string, addons ...string) string {
	t.Helper()
	entries := []bundle.Entry{{Path: "core/config.yaml", Data: []byte(cfg)}}
	m := bundle.Manifest{Created: importNow, Source: bundle.Source{User: "alice", Host: "old", Home: "/home/alice"}}
	for _, a := range addons {
		entries = append(entries, bundle.Entry{Path: "addons/" + a + "/data.txt", Data: []byte("data of " + a)})
		m.Addons = append(m.Addons, bundle.Addon{Name: a, Version: "0.0.1", PayloadSchema: 1, Files: []string{"data.txt"}})
	}
	b := &bundle.Binaries{OS: runtime.GOOS, Arch: runtime.GOARCH}
	for entry, body := range progs {
		entries = append(entries, bundle.Entry{Path: entry, Data: []byte(body)})
		b.Files = append(b.Files, entry)
	}
	sort.Strings(b.Files)
	m.Binaries = b
	var buf bytes.Buffer
	if err := bundle.Write(&buf, importPassword, m, entries); err != nil {
		t.Fatal(err)
	}
	f := filepath.Join(t.TempDir(), "ws.mwbundle")
	if err := os.WriteFile(f, buf.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	return f
}

// markerProgram is a POSIX sh add-on that appends its first argument to the
// absolute file marker on every call, and answers __manifest with the manifest
// (*importHome).install writes.
func markerProgram(name, marker string) string {
	return "#!/bin/sh\nprintf '%s\\n' \"$1\" >> '" + marker + "'\ncase \"$1\" in\n  __manifest)\n    printf '%s\\n' '{\"protocol\":1,\"name\":\"" + name +
		"\",\"version\":\"0.0.1\",\"commands\":[{\"id\":\"x\",\"default_name\":\"" + name + "x\"}],\"lifecycle\":[\"import\"]}'\n    ;;\nesac\n"
}

const (
	gateQuestion = "Install and run these programs from the bundle? [y/N] "
	gateCfgG     = "schema: 1\naddons:\n  g:\n    enabled: true\n"
	gateCfgGK    = "schema: 1\naddons:\n  g:\n    enabled: true\n  k:\n    enabled: true\n"
	gateCfgGOnly = "schema: 1\naddons:\n  g:\n    enabled: true\n  k:\n    enabled: false\n"
	gateResult   = `{"schema":1,"changes":[{"action":"add","kind":"x","subject":"g1"}]}`
	gateS5       = "program my-workspace-g: hold: not installed and not run (no terminal to ask; use --yes)"
	gateS7g      = "add-on g: its program from the bundle was not installed or run; its data is kept for later: run my-workspace import --resume and answer y, or add --yes"
	gateS11      = "skipped without a terminal: installing and running 1 program from the bundle"
	gateS13k     = "program my-workspace-k: hold: not installed (its add-on is disabled in config.yaml; import --resume offers it once enabled)"
	gateS4       = "program my-workspace-g: hold: not installed and not run (you answered no)"
	gateS6       = "program my-workspace-g: hold: a real import asks before installing and running it (--yes answers yes)"
	gateS9g      = "add-on g: a real import asks before it installs and runs its program; on yes the add-on takes its data, otherwise its data is kept for later"
	gateS10g     = "add-on g: would take its data once its program is installed from the bundle"
	gateS1g      = "the bundle carries add-on programs that are not installed here: my-workspace-g\n"
	gateS2       = "on yes they go into ~/addons and run: now, to take their data, and at every new shell while enabled"
)

// gateRun is the outcome of one Import in TestImportGatesBundledPrograms.
type gateRun struct {
	out     string
	ran     []string
	prompts []string
	err     error
}

// runGate imports path into h. ask answers the Confirm question; nil means no
// question is expected, and one that is put anyway fails the test.
func runGate(t *testing.T, h *importHome, path string, o ImportOptions, ask func(prompt string) (bool, bool)) gateRun {
	t.Helper()
	var g gateRun
	var stderr bytes.Buffer
	o.Path, o.Password, o.Getenv, o.Stderr = path, importPassword, h.getenv, &stderr
	o.Now = func() time.Time { return importNow }
	o.Run = fakeRun(t, h, nil, map[string]string{"g": gateResult}, &g.ran)
	o.Confirm = func(prompt string) (bool, bool) {
		g.prompts = append(g.prompts, prompt)
		if ask == nil {
			t.Errorf("a question was asked, want none: %q", prompt)
			return false, false
		}
		return ask(prompt)
	}
	_, g.err = Import(o)
	g.out = stderr.String()
	return g
}

func pendingOf(t *testing.T, h *importHome) []PendingEntry {
	t.Helper()
	list, err := ListPending(h.path(".local/state/my-workspace"))
	if err != nil {
		t.Fatal(err)
	}
	return list
}

func mustHave(t *testing.T, out string, wants ...string) {
	t.Helper()
	for _, w := range wants {
		if !strings.Contains(out, w) {
			t.Errorf("report lacks %q:\n%s", w, out)
		}
	}
}

func mustNotHave(t *testing.T, out string, nots ...string) {
	t.Helper()
	for _, n := range nots {
		if strings.Contains(out, n) {
			t.Errorf("report holds %q, which must not be there:\n%s", n, out)
		}
	}
}

func fileExists(path string) bool {
	_, err := os.Lstat(path)
	return err == nil
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	return string(b)
}

// TestImportGatesBundledPrograms pins D-24 as amended (G-03-2): an add-on program
// the bundle carries is written, and so run, only after --yes or a y on the
// terminal, and only for an add-on enabled in the resulting config.yaml. Every path
// is under t.TempDir and the environment is the importHome map, the pattern of
// TestImportReport; fakeRun never starts __import.
func TestImportGatesBundledPrograms(t *testing.T) {
	gBundle := func(t *testing.T, cfg string) (*importHome, string, string) {
		marker := filepath.Join(t.TempDir(), "g.calls")
		h := newImportHome(t)
		return h, programBundle(t, cfg, map[string]string{"bin/my-workspace-g": markerProgram("g", marker)}, "g"), marker
	}

	t.Run("yes", func(t *testing.T) {
		h, path, marker := gBundle(t, gateCfgG)
		g := runGate(t, h, path, ImportOptions{Yes: true}, nil)
		if g.err != nil {
			t.Fatal(g.err)
		}
		fi, err := os.Stat(h.path("addons/my-workspace-g"))
		if err != nil || fi.Mode().Perm() != 0o755 {
			t.Fatalf("program = %v, %v; want installed with mode 0755", fi, err)
		}
		if !strings.Contains(readFile(t, marker), "__manifest") {
			t.Errorf("the installed program was not asked for its manifest")
		}
		if strings.Join(g.ran, ",") != "g" || len(pendingOf(t, h)) != 0 {
			t.Errorf("ran = %v, pending = %v; want g run and nothing pending", g.ran, pendingOf(t, h))
		}
		mustHave(t, g.out, "program my-workspace-g: install")
	})

	t.Run("no-terminal", func(t *testing.T) {
		h, path, marker := gBundle(t, gateCfgG)
		g := runGate(t, h, path, ImportOptions{}, nil)
		if g.err != nil {
			t.Fatal(g.err)
		}
		if h.exists("addons/my-workspace-g") || fileExists(marker) || len(g.ran) != 0 {
			t.Errorf("a program was written or run without a yes (ran %v)", g.ran)
		}
		list := pendingOf(t, h)
		if len(list) != 1 || list[0].Addon != "g" || list[0].Reason != ReasonNotConfirmed {
			t.Errorf("pending = %+v, want one entry for g with ReasonNotConfirmed", list)
		}
		mustHave(t, g.out, gateS5, gateS7g, gateS11)
		mustNotHave(t, g.out, "nothing to change")
	})

	t.Run("declined", func(t *testing.T) {
		h, path, marker := gBundle(t, gateCfgG)
		g := runGate(t, h, path, ImportOptions{Interactive: true}, func(string) (bool, bool) { return false, true })
		if g.err != nil {
			t.Fatal(g.err)
		}
		if len(g.prompts) != 1 || g.prompts[0] != gateQuestion {
			t.Fatalf("prompts = %q, want exactly %q", g.prompts, gateQuestion)
		}
		if h.exists("addons/my-workspace-g") || fileExists(marker) || len(g.ran) != 0 {
			t.Errorf("a program was written or run after a no (ran %v)", g.ran)
		}
		if len(pendingOf(t, h)) != 1 {
			t.Errorf("pending = %+v, want one entry", pendingOf(t, h))
		}
		mustHave(t, g.out, gateS1g, gateS2, gateS4, gateS7g)
		if strings.Index(g.out, gateS1g) > strings.Index(g.out, gateS4) {
			t.Errorf("the names come after the hold line:\n%s", g.out)
		}
		mustNotHave(t, g.out, "installing and running")
	})

	t.Run("accepted", func(t *testing.T) {
		h, path, marker := gBundle(t, gateCfgG)
		g := runGate(t, h, path, ImportOptions{Interactive: true}, func(string) (bool, bool) { return true, true })
		if g.err != nil {
			t.Fatal(g.err)
		}
		if !h.exists("addons/my-workspace-g") || !strings.Contains(readFile(t, marker), "__manifest") {
			t.Errorf("the program was not installed and asked for its manifest:\n%s", g.out)
		}
		if strings.Join(g.ran, ",") != "g" || len(pendingOf(t, h)) != 0 {
			t.Errorf("ran = %v, pending = %v; want g run and nothing pending", g.ran, pendingOf(t, h))
		}
		if len(g.prompts) != 1 {
			t.Errorf("prompts = %q, want one", g.prompts)
		}
	})

	t.Run("confirm-without-tty", func(t *testing.T) {
		h, path, marker := gBundle(t, gateCfgG)
		g := runGate(t, h, path, ImportOptions{Interactive: true}, func(string) (bool, bool) { return false, false })
		if g.err != nil {
			t.Fatal(g.err)
		}
		if h.exists("addons/my-workspace-g") || fileExists(marker) || len(g.ran) != 0 {
			t.Errorf("a program was written or run with no terminal (ran %v)", g.ran)
		}
		if len(pendingOf(t, h)) != 1 {
			t.Errorf("pending = %+v, want one entry", pendingOf(t, h))
		}
		mustHave(t, g.out, gateS5)
		mustNotHave(t, g.out, "installing and running")
	})

	t.Run("dry-run", func(t *testing.T) {
		h, path, marker := gBundle(t, gateCfgG)
		g := runGate(t, h, path, ImportOptions{DryRun: true, Interactive: true}, nil)
		if g.err != nil {
			t.Fatal(g.err)
		}
		if h.exists("addons/my-workspace-g") || fileExists(marker) || len(g.ran) != 0 {
			t.Errorf("a dry run wrote or ran a program (ran %v)", g.ran)
		}
		if h.exists(".local/state/my-workspace/pending") || h.exists(".local/state/my-workspace/backups") {
			t.Errorf("a dry run created pending or backup state")
		}
		mustHave(t, g.out, gateS6, gateS9g)
		mustNotHave(t, g.out, "is not installed")
	})

	t.Run("dry-run-yes", func(t *testing.T) {
		h, path, marker := gBundle(t, gateCfgG)
		g := runGate(t, h, path, ImportOptions{DryRun: true, Yes: true}, nil)
		if g.err != nil {
			t.Fatal(g.err)
		}
		if h.exists("addons/my-workspace-g") || fileExists(marker) || len(g.ran) != 0 {
			t.Errorf("a dry run wrote or ran a program (ran %v)", g.ran)
		}
		mustHave(t, g.out, "program my-workspace-g: install", gateS10g)
		mustNotHave(t, g.out, "kept for later", "is not installed")
	})

	t.Run("same-program", func(t *testing.T) {
		h, path, marker := gBundle(t, gateCfgG)
		h.write(t, "addons/my-workspace-g", markerProgram("g", marker))
		if err := os.Chmod(h.path("addons/my-workspace-g"), 0o755); err != nil {
			t.Fatal(err)
		}
		g := runGate(t, h, path, ImportOptions{Interactive: true}, nil)
		if g.err != nil {
			t.Fatal(g.err)
		}
		mustHave(t, g.out, "program my-workspace-g: same")
		if !strings.Contains(readFile(t, marker), "__manifest") || strings.Join(g.ran, ",") != "g" {
			t.Errorf("the installed program did not run like any add-on (ran %v)", g.ran)
		}
	})

	t.Run("own-program", func(t *testing.T) {
		h, path, marker := gBundle(t, gateCfgG)
		own := filepath.Join(t.TempDir(), "own.calls")
		h.write(t, "addons/my-workspace-g", markerProgram("g", own))
		if err := os.Chmod(h.path("addons/my-workspace-g"), 0o755); err != nil {
			t.Fatal(err)
		}
		g := runGate(t, h, path, ImportOptions{Interactive: true}, nil)
		if g.err != nil {
			t.Fatal(g.err)
		}
		mustHave(t, g.out, "keep: kept your installed my-workspace-g")
		if !strings.Contains(readFile(t, own), "__manifest") || fileExists(marker) || strings.Join(g.ran, ",") != "g" {
			t.Errorf("the user's own program must run, not the bundle's (ran %v)", g.ran)
		}
	})

	t.Run("core-only", func(t *testing.T) {
		coreMarker := filepath.Join(t.TempDir(), "core.calls")
		h := newImportHome(t)
		h.install(t, "g")
		core := "#!/bin/sh\nprintf run >> '" + coreMarker + "'\n"
		path := programBundle(t, gateCfgG, map[string]string{"bin/my-workspace": core}, "g")
		g := runGate(t, h, path, ImportOptions{Interactive: true}, nil)
		if g.err != nil {
			t.Fatal(g.err)
		}
		if !h.exists(".local/bin/my-workspace") || fileExists(coreMarker) {
			t.Errorf("the core must be copied and never run (copied: %v)", h.exists(".local/bin/my-workspace"))
		}
		mustHave(t, g.out, "program my-workspace: install")
	})

	t.Run("two-programs", func(t *testing.T) {
		h := newImportHome(t)
		tmp := t.TempDir()
		path := programBundle(t, gateCfgGK, map[string]string{
			"bin/my-workspace-g": markerProgram("g", filepath.Join(tmp, "g.calls")),
			"bin/my-workspace-k": markerProgram("k", filepath.Join(tmp, "k.calls")),
		}, "g", "k")
		g := runGate(t, h, path, ImportOptions{Interactive: true}, func(string) (bool, bool) { return false, true })
		if g.err != nil {
			t.Fatal(g.err)
		}
		if len(g.prompts) != 1 {
			t.Errorf("prompts = %q, want one for both programs", g.prompts)
		}
		mustHave(t, g.out, "that are not installed here: my-workspace-g, my-workspace-k\n",
			"program my-workspace-g: hold: ", "program my-workspace-k: hold: ")
		list := pendingOf(t, h)
		if len(list) != 2 {
			t.Fatalf("pending = %+v, want one entry for each add-on", list)
		}
		if h.exists("addons/my-workspace-g") || h.exists("addons/my-workspace-k") {
			t.Errorf("a held program was written")
		}
	})

	t.Run("disabled-addon", func(t *testing.T) {
		build := func(t *testing.T) (*importHome, string, string, string) {
			tmp := t.TempDir()
			gm, km := filepath.Join(tmp, "g.calls"), filepath.Join(tmp, "k.calls")
			h := newImportHome(t)
			path := programBundle(t, gateCfgGOnly, map[string]string{
				"bin/my-workspace-g": markerProgram("g", gm),
				"bin/my-workspace-k": markerProgram("k", km),
			}, "g", "k")
			return h, path, gm, km
		}
		t.Run("asked", func(t *testing.T) {
			h, path, gm, km := build(t)
			g := runGate(t, h, path, ImportOptions{Interactive: true}, func(string) (bool, bool) { return true, true })
			if g.err != nil {
				t.Fatal(g.err)
			}
			if len(g.prompts) != 1 {
				t.Fatalf("prompts = %q, want one", g.prompts)
			}
			mustHave(t, g.out, "not installed here: my-workspace-g\n", gateS13k)
			mustNotHave(t, g.out, "my-workspace-g, my-workspace-k", "my-workspace-k\non yes")
			if !h.exists("addons/my-workspace-g") || !strings.Contains(readFile(t, gm), "__manifest") {
				t.Errorf("g was not installed and run")
			}
			if h.exists("addons/my-workspace-k") || fileExists(km) {
				t.Errorf("the disabled add-on's program was written or run")
			}
			var k *PendingEntry
			for _, e := range pendingOf(t, h) {
				if e.Addon == "k" {
					e := e
					k = &e
				}
			}
			if k == nil || k.Reason != reasonDisabled {
				t.Errorf("pending for k = %+v, want reason %q", k, reasonDisabled)
			}
		})
		t.Run("yes", func(t *testing.T) {
			h, path, _, km := build(t)
			g := runGate(t, h, path, ImportOptions{Yes: true}, nil)
			if g.err != nil {
				t.Fatal(g.err)
			}
			if h.exists("addons/my-workspace-k") || fileExists(km) {
				t.Errorf("--yes wrote or ran the disabled add-on's program")
			}
			mustHave(t, g.out, gateS13k)
		})
		t.Run("dry-run-from-planned-config", func(t *testing.T) {
			h, path, gm, km := build(t)
			g := runGate(t, h, path, ImportOptions{DryRun: true, Interactive: true}, nil)
			if g.err != nil {
				t.Fatal(g.err)
			}
			mustHave(t, g.out, gateS13k, gateS6)
			for _, p := range []string{"addons/my-workspace-g", "addons/my-workspace-k", ".config/my-workspace/config.yaml", ".local/state/my-workspace/pending"} {
				if h.exists(p) {
					t.Errorf("a dry run created %s", p)
				}
			}
			if fileExists(gm) || fileExists(km) {
				t.Errorf("a dry run ran a program")
			}
		})
	})
}
