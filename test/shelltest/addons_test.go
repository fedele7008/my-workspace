package shelltest

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// hangAddonScript never answers __manifest: it starts a background sleep that
// inherits the core's stdout pipe and then sleeps itself. A runner that only
// kills the add-on's own pid would keep waiting for that grandchild. The sleep
// time is 31 s so a leftover cannot be mistaken for another test's sleep 30.
const hangAddonScript = "#!/bin/sh\nsleep 31 &\nsleep 31\n"

// writeAddonExe writes an executable add-on (or any script) at rel inside the
// home.
func writeAddonExe(t *testing.T, h *Home, rel, content string) {
	t.Helper()
	h.WriteFile(rel, content)
	if err := os.Chmod(h.Path(rel), 0o755); err != nil {
		t.Fatal(err)
	}
}

// sleepersOwnedByUs returns the pids of live processes with argv `sleep <secs>`
// owned by the current uid, read from /proc. Zombies have an empty cmdline and
// never match.
func sleepersOwnedByUs(t *testing.T, secs string) []int {
	t.Helper()
	ents, err := os.ReadDir("/proc")
	if err != nil {
		t.Fatalf("read /proc: %v", err)
	}
	want := "sleep\x00" + secs + "\x00"
	var pids []int
	for _, e := range ents {
		pid, err := strconv.Atoi(e.Name())
		if err != nil {
			continue
		}
		fi, err := os.Stat(filepath.Join("/proc", e.Name()))
		if err != nil {
			continue
		}
		if st, ok := fi.Sys().(*syscall.Stat_t); !ok || int(st.Uid) != os.Getuid() {
			continue
		}
		b, err := os.ReadFile(filepath.Join("/proc", e.Name(), "cmdline"))
		if err != nil {
			continue
		}
		if string(b) == want {
			pids = append(pids, pid)
		}
	}
	return pids
}

// TestAddonHang (D-12, SC4, ADDON-04): an enabled add-on that hangs, with a
// background grandchild that keeps the core's stdout pipe open, costs a new
// shell at most core.addon_timeout plus slack. The shell starts, warns naming
// addons.hang and the timeout, every other function works, and no process of the
// hung add-on survives.
func TestAddonHang(t *testing.T) {
	ForEachShellModeIn(t, []Mode{Interactive}, func(t *testing.T, sh Shell, mode Mode) {
		h := NewHome(t)
		writeAddonExe(t, h, "bin/my-workspace-hang", hangAddonScript)
		h.WriteConfig("schema: 1\ncore:\n  addon_timeout: 500ms\naddons:\n  hang:\n    enabled: true\n  example:\n    enabled: true\n")
		h.WriteFile(".config/my-workspace/example.yaml", "schema: 1\nbookmarks:\n  work: "+h.Path("work")+"\n")

		begin := time.Now()
		s := Start(t, h, sh, mode, StartOpts{ExtraEnv: []string{
			"PATH=" + h.Path("bin") + ":/opt/mw/bin:/usr/local/bin:/usr/bin:/bin",
		}})
		took := time.Since(begin)
		t.Logf("shell ready after %s with a hung add-on and addon_timeout 500ms", took)
		if took > 2500*time.Millisecond {
			t.Fatalf("shell took %s to start, want under 2.5 s\ntranscript:\n%s", took, s.Transcript())
		}

		tr := s.Transcript()
		if !strings.Contains(tr, "addons.hang") || !strings.Contains(tr, "timed out") {
			t.Fatalf("no warning naming addons.hang and the timeout\ntranscript:\n%s", tr)
		}
		if got := s.TypeOf("hang"); got == "function" {
			t.Errorf("the hung add-on registered a function")
		}
		assertJump(t, h, s, "bm")

		s.Close()
		deadline := time.Now().Add(2 * time.Second)
		for {
			left := sleepersOwnedByUs(t, "31")
			if len(left) == 0 {
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("hung add-on left sleep processes behind: %v", left)
			}
			time.Sleep(20 * time.Millisecond)
		}
	})
}

// manifestFor is a protocol-1 manifest for add-on name with one command whose
// default function name is <name>-cmd.
func manifestFor(name string) string {
	return `{"protocol":1,"name":"` + name + `","version":"1.0","commands":[{"id":"main","default_name":"` + name + `-cmd"}]}`
}

// writeLoggedAddon writes a POSIX sh add-on my-workspace-<name> into dir (a
// path relative to the home) that appends its argv to $HOME/invocations-<name>
// on every invocation and answers __manifest with manifest. comment makes two
// versions of the same add-on differ in size. It returns the invocation log's
// path and the executable's path.
func writeLoggedAddon(t *testing.T, h *Home, dir, name, manifest, comment string) (logPath, exe string) {
	t.Helper()
	logPath = h.Path("invocations-" + name)
	rel := dir + "/my-workspace-" + name
	writeAddonExe(t, h, rel, "#!/bin/sh\n# "+comment+"\necho \"$@\" >> '"+logPath+"'\n"+
		"if [ \"$1\" = __manifest ]; then\n  printf '%s\\n' '"+manifest+"'\nfi\n")
	return logPath, h.Path(rel)
}

// invocations is the number of times the logged add-on ran (lines in its log).
func invocations(t *testing.T, log string) int {
	t.Helper()
	b, err := os.ReadFile(log)
	if os.IsNotExist(err) {
		return 0
	}
	if err != nil {
		t.Fatal(err)
	}
	return strings.Count(string(b), "\n")
}

// listAddonsOutput runs `mw addons` in the live shell and returns what it printed.
func listAddonsOutput(t *testing.T, h *Home, s *Session) string {
	t.Helper()
	_ = os.Remove(h.Path("out/addons.txt"))
	if r := s.Run(`mw addons > "$MW_OUT/addons.txt" 2>&1`); r.RC != 0 {
		t.Fatalf("mw addons rc = %d\ntranscript:\n%s", r.RC, s.Transcript())
	}
	return readFile(t, h.Path("out/addons.txt"))
}

func writeExampleBookmarks(h *Home) {
	h.WriteFile(".config/my-workspace/example.yaml", "schema: 1\nbookmarks:\n  work: "+h.Path("work")+"\n")
}

// TestAddonGating (ADDON-01, ADDON-02, T-01-24): only add-ons config.yaml
// enables ever run. Every add-on logs its invocations, so an absent log proves
// it never executed.
func TestAddonGating(t *testing.T) {
	ForEachShellModeIn(t, []Mode{Interactive}, func(t *testing.T, sh Shell, mode Mode) {
		basePath := "/opt/mw/bin:/usr/local/bin:/usr/bin:/bin"

		t.Run("planted and disabled add-ons never run", func(t *testing.T) {
			h := NewHome(t)
			copyExampleAddon(t, h)
			writeExampleBookmarks(h)
			strayLog, _ := writeLoggedAddon(t, h, "addons", "stray", manifestFor("stray"), "a: in the add-on dir, not in config")
			pathyLog, _ := writeLoggedAddon(t, h, "pathbin", "pathy", manifestFor("pathy"), "b: on PATH, not in config")
			offLog, _ := writeLoggedAddon(t, h, "addons", "off", manifestFor("off"), "c: in config with enabled false")
			dottyLog, _ := writeLoggedAddon(t, h, "cwd", "dotty", manifestFor("dotty"), "d: only in the cwd, PATH has a . element")
			h.WriteConfig("schema: 1\naddons:\n  example:\n    enabled: true\n  off:\n    enabled: false\n")

			s := Start(t, h, sh, mode, StartOpts{
				RCPrelude: `cd "$HOME/cwd"`,
				ExtraEnv: []string{
					"MW_ADDON_DIR=" + h.Path("addons"),
					"PATH=.:" + h.Path("pathbin") + ":" + basePath,
				},
			})
			out := listAddonsOutput(t, h, s)

			for name, log := range map[string]string{"stray": strayLog, "pathy": pathyLog, "off": offLog, "dotty": dottyLog} {
				if _, err := os.Stat(log); err == nil {
					t.Errorf("add-on %s was executed:\n%s", name, readFile(t, log))
				}
				if got := s.TypeOf(name + "-cmd"); got == "function" {
					t.Errorf("%s-cmd is a function though %s is not enabled", name, name)
				}
			}
			assertJump(t, h, s, "bm")

			for _, want := range []string{
				"stray", "not configured", "pathy", "off", "disabled",
				"enable with: addons.off.enabled: true in " + h.Path(".config/my-workspace/config.yaml"),
				"enable with: addons.stray.enabled: true in ",
				"enable with: addons.pathy.enabled: true in ",
			} {
				if !strings.Contains(out, want) {
					t.Errorf("mw addons output lacks %q:\n%s", want, out)
				}
			}
			if strings.Contains(out, "dotty") {
				t.Errorf("mw addons lists an add-on found only through a relative PATH element:\n%s", out)
			}
			// Listing must not have executed anything either.
			for name, log := range map[string]string{"stray": strayLog, "pathy": pathyLog, "off": offLog, "dotty": dottyLog} {
				if _, err := os.Stat(log); err == nil {
					t.Errorf("mw addons executed %s:\n%s", name, readFile(t, log))
				}
			}
		})

		t.Run("an enabled add-on reachable only through a relative PATH element is not run", func(t *testing.T) {
			h := NewHome(t)
			writeExampleBookmarks(h)
			copyExampleAddon(t, h)
			dottyLog, _ := writeLoggedAddon(t, h, "cwd", "dotty", manifestFor("dotty"), "enabled but only reachable through .")
			h.WriteConfig("schema: 1\naddons:\n  example:\n    enabled: true\n  dotty:\n    enabled: true\n")
			s := Start(t, h, sh, mode, StartOpts{
				RCPrelude: `cd "$HOME/cwd"`,
				ExtraEnv:  []string{"MW_ADDON_DIR=" + h.Path("addons"), "PATH=.::" + basePath},
			})
			if _, err := os.Stat(dottyLog); err == nil {
				t.Fatalf("dotty was executed through a relative PATH element:\n%s", readFile(t, dottyLog))
			}
			if tr := s.Transcript(); !strings.Contains(tr, "addons.dotty") || !strings.Contains(tr, "not found") {
				t.Errorf("no warning that dotty was not found\ntranscript:\n%s", tr)
			}
			if got := s.TypeOf("dotty-cmd"); got == "function" {
				t.Errorf("dotty-cmd is a function")
			}
			assertJump(t, h, s, "bm")
		})

		t.Run("disabling takes effect in new shells and refuses stale functions", func(t *testing.T) {
			h := NewHome(t)
			writeExampleBookmarks(h)
			copyExampleAddon(t, h)
			extra := []string{"MW_ADDON_DIR=" + h.Path("addons")}
			h.WriteConfig("schema: 1\naddons:\n  example:\n    enabled: true\n")
			s := Start(t, h, sh, mode, StartOpts{ExtraEnv: extra})
			if got := s.TypeOf("bm"); got != "function" {
				t.Fatalf("type of bm = %q, want function", got)
			}

			h.WriteConfig("schema: 1\naddons:\n  example:\n    enabled: false\n")
			r := s.Run("bm go work")
			if r.RC != 127 {
				t.Fatalf("stale bm rc = %d, want 127\ntranscript:\n%s", r.RC, s.Transcript())
			}
			if !strings.Contains(s.Transcript(), "is not enabled") {
				t.Errorf("no 'is not enabled' message\ntranscript:\n%s", s.Transcript())
			}
			if r.PWD != h.Dir {
				t.Errorf("PWD = %q after a refused call, want %q", r.PWD, h.Dir)
			}
			s.Close()

			s2 := Start(t, h, sh, mode, StartOpts{ExtraEnv: extra})
			if got := s2.TypeOf("bm"); got == "function" {
				t.Errorf("bm is still a function in a new shell after the add-on was disabled")
			}
			if got := s2.TypeOf("mw"); got != "function" {
				t.Errorf("type of mw = %q, want function", got)
			}
		})

		t.Run("empty addons map registers only the entry function", func(t *testing.T) {
			h := NewHome(t)
			writeExampleBookmarks(h)
			copyExampleAddon(t, h)
			strayLog, _ := writeLoggedAddon(t, h, "addons", "stray", manifestFor("stray"), "empty map")
			h.WriteConfig("schema: 1\naddons: {}\n")
			s := Start(t, h, sh, mode, StartOpts{ExtraEnv: []string{"MW_ADDON_DIR=" + h.Path("addons")}})
			if got := s.TypeOf("mw"); got != "function" {
				t.Errorf("type of mw = %q, want function", got)
			}
			for _, name := range []string{"bm", "stray-cmd"} {
				if got := s.TypeOf(name); got == "function" {
					t.Errorf("%s is a function with an empty addons map", name)
				}
			}
			if _, err := os.Stat(strayLog); err == nil {
				t.Errorf("an add-on ran with an empty addons map")
			}
		})

		t.Run("a missing add-on dir registers only the entry function", func(t *testing.T) {
			h := NewHome(t)
			writeExampleBookmarks(h)
			h.WriteConfig("schema: 1\n")
			s := Start(t, h, sh, mode, StartOpts{ExtraEnv: []string{"MW_ADDON_DIR=/nonexistent/addons"}})
			if got := s.TypeOf("mw"); got != "function" {
				t.Errorf("type of mw = %q, want function", got)
			}
			if got := s.TypeOf("bm"); got == "function" {
				t.Errorf("bm is a function with no add-ons")
			}
			if out := listAddonsOutput(t, h, s); !strings.Contains(out, "no add-ons configured or discovered") {
				t.Errorf("mw addons output = %q", out)
			}
		})
	})
}

// TestManifestCache (D-12, T-01-27): a manifest is read from the add-on once and
// then from the cache; replacing the executable invalidates the entry.
func TestManifestCache(t *testing.T) {
	ForEachShellModeIn(t, []Mode{Interactive}, func(t *testing.T, sh Shell, mode Mode) {
		h := NewHome(t)
		log, _ := writeLoggedAddon(t, h, "addons", "logged", manifestFor("logged"), "v1")
		h.WriteConfig("schema: 1\naddons:\n  logged:\n    enabled: true\n")
		extra := []string{"MW_ADDON_DIR=" + h.Path("addons")}

		s1 := Start(t, h, sh, mode, StartOpts{ExtraEnv: extra})
		if got := s1.TypeOf("logged-cmd"); got != "function" {
			t.Fatalf("type of logged-cmd = %q, want function\ntranscript:\n%s", got, s1.Transcript())
		}
		if n := invocations(t, log); n != 1 {
			t.Fatalf("after shell 1 the add-on ran %d times, want 1", n)
		}
		if _, err := os.Stat(h.Path(".cache/my-workspace/manifests/logged.json")); err != nil {
			t.Fatalf("no cache entry after shell 1: %v", err)
		}
		s1.Close()

		s2 := Start(t, h, sh, mode, StartOpts{ExtraEnv: extra})
		if got := s2.TypeOf("logged-cmd"); got != "function" {
			t.Fatalf("shell 2: type of logged-cmd = %q, want function", got)
		}
		if n := invocations(t, log); n != 1 {
			t.Fatalf("after shell 2 the add-on ran %d times, want 1 (a cache hit)", n)
		}
		s2.Close()

		writeLoggedAddon(t, h, "addons", "logged", manifestFor("logged"), "v2, a different build of the same add-on")
		s3 := Start(t, h, sh, mode, StartOpts{ExtraEnv: extra})
		if got := s3.TypeOf("logged-cmd"); got != "function" {
			t.Fatalf("shell 3: type of logged-cmd = %q, want function", got)
		}
		if n := invocations(t, log); n != 2 {
			t.Fatalf("after replacing the executable the add-on ran %d times, want 2", n)
		}
	})
}

// TestAddonProtocolMismatch (ADDON-03, SC4): an add-on that speaks protocol 2 is
// skipped with a warning, registers nothing and does not disturb the rest.
func TestAddonProtocolMismatch(t *testing.T) {
	ForEachShellModeIn(t, []Mode{Interactive}, func(t *testing.T, sh Shell, mode Mode) {
		h := NewHome(t)
		writeExampleBookmarks(h)
		copyExampleAddon(t, h)
		v2 := `{"protocol":2,"name":"future","version":"9","commands":[{"id":"main","default_name":"future-cmd"}]}`
		writeLoggedAddon(t, h, "addons", "future", v2, "speaks protocol 2")
		h.WriteConfig("schema: 1\naddons:\n  example:\n    enabled: true\n  future:\n    enabled: true\n")
		s := Start(t, h, sh, mode, StartOpts{ExtraEnv: []string{"MW_ADDON_DIR=" + h.Path("addons")}})

		tr := s.Transcript()
		if !strings.Contains(tr, "addons.future") || !strings.Contains(tr, "protocol 2 not supported") {
			t.Fatalf("no warning naming addons.future and protocol 2\ntranscript:\n%s", tr)
		}
		if got := s.TypeOf("future-cmd"); got == "function" {
			t.Errorf("future-cmd is a function though the add-on speaks protocol 2")
		}
		assertJump(t, h, s, "bm")
	})
}

// initLine is the documented init line of sh, as a user would re-source it.
func initLine(sh Shell) string {
	switch sh {
	case Fish:
		return "my-workspace init fish | source"
	case Zsh:
		return `eval "$(my-workspace init zsh)"`
	}
	return `eval "$(my-workspace init bash)"`
}

// writeInitExample enables the example add-on with a bookmark work, bin_dirs
// [$HOME/bm-bin] (the directory is created), an optional init_mode and an
// optional core block for config.yaml.
func writeInitExample(h *Home, initMode, core string) {
	if err := os.MkdirAll(h.Path("bm-bin"), 0o700); err != nil {
		h.t.Fatal(err)
	}
	h.WriteConfig("schema: 1\n" + core + "addons:\n  example:\n    enabled: true\n")
	yaml := "schema: 1\nbookmarks:\n  work: " + h.Path("work") + "\nbin_dirs:\n  - " + h.Path("bm-bin") + "\n"
	if initMode != "" {
		yaml += "init_mode: " + initMode + "\n"
	}
	h.WriteFile(".config/my-workspace/example.yaml", yaml)
}

// TestInitDirectives (D-21, ADDON-03, SC2, SHELL-07): an enabled add-on shapes
// every new shell's environment at init. The example add-on's manifest exports
// MW_EXAMPLE_READY=1 and its __init puts each bin_dirs entry on PATH. Sourcing
// the init line again leaves exactly one PATH entry and working functions.
func TestInitDirectives(t *testing.T) {
	ForEachShellModeIn(t, []Mode{Interactive}, func(t *testing.T, sh Shell, mode Mode) {
		h := NewHome(t)
		writeInitExample(h, "", "")
		bin := h.Path("bm-bin")
		s := Start(t, h, sh, mode, StartOpts{})
		if v, ok := s.Getenv("MW_EXAMPLE_READY"); !ok || v != "1" {
			t.Fatalf("MW_EXAMPLE_READY = %q (set %v), want 1\ntranscript:\n%s", v, ok, s.Transcript())
		}
		if n := countOnPath(t, s, h, sh, bin); n != 1 {
			t.Fatalf("PATH holds %s %d times in a new shell, want 1\ntranscript:\n%s", bin, n, s.Transcript())
		}
		assertJump(t, h, s, "bm")

		for i := 1; i <= 2; i++ {
			if r := s.Run(initLine(sh)); r.RC != 0 {
				t.Fatalf("re-sourcing init (#%d) rc = %d\ntranscript:\n%s", i, r.RC, s.Transcript())
			}
		}
		if n := countOnPath(t, s, h, sh, bin); n != 1 {
			t.Fatalf("PATH holds %s %d times after re-sourcing init twice, want 1\ntranscript:\n%s", bin, n, s.Transcript())
		}
		if v, ok := s.Getenv("MW_EXAMPLE_READY"); !ok || v != "1" {
			t.Errorf("MW_EXAMPLE_READY = %q (set %v) after re-sourcing, want 1", v, ok)
		}
		assertJump(t, h, s, "bm")
	})
}

// TestInitFailures (D-21, SC4, T-01-28, T-01-42): an __init that hangs, fails,
// prints garbage or returns a forbidden directive is skipped with a warning
// that names __init. The shell still starts, the add-on's functions register
// and its manifest directives still apply; only the dynamic PATH entry is
// missing. A hang costs at most core.addon_timeout.
func TestInitFailures(t *testing.T) {
	ForEachShellModeIn(t, []Mode{Interactive}, func(t *testing.T, sh Shell, mode Mode) {
		for _, initMode := range []string{"hang", "garbage", "fail", "cd"} {
			t.Run(initMode, func(t *testing.T) {
				h := NewHome(t)
				writeInitExample(h, initMode, "core:\n  addon_timeout: 500ms\n")
				begin := time.Now()
				s := Start(t, h, sh, mode, StartOpts{})
				if took := time.Since(begin); took > 2500*time.Millisecond {
					t.Fatalf("shell took %s to start with init_mode %s, want under 2.5 s\ntranscript:\n%s", took, initMode, s.Transcript())
				}
				if tr := s.Transcript(); !strings.Contains(tr, "__init") || !strings.Contains(tr, "addons.example") {
					t.Fatalf("no warning naming addons.example and __init\ntranscript:\n%s", tr)
				}
				if got := s.TypeOf("bm"); got != "function" {
					t.Fatalf("type of bm = %q, want function\ntranscript:\n%s", got, s.Transcript())
				}
				if v, ok := s.Getenv("MW_EXAMPLE_READY"); !ok || v != "1" {
					t.Errorf("MW_EXAMPLE_READY = %q (set %v), want 1 (manifest directives still apply)", v, ok)
				}
				if n := countOnPath(t, s, h, sh, h.Path("bm-bin")); n != 0 {
					t.Errorf("PATH holds bm-bin %d times though __init %s was skipped", n, initMode)
				}
			})
		}
	})
}
