package shelltest

import (
	"os"
	"strings"
	"testing"
)

// faultPath is a session PATH with the home's bin directory first, so an add-on
// planted there is found the way a user's own add-on on PATH would be.
func faultPath(h *Home) string {
	return "PATH=" + h.Path("bin") + ":/opt/mw/bin:/usr/local/bin:/usr/bin:/bin"
}

// needWarning fails unless the transcript names the faulty part.
func needWarning(t *testing.T, s *Session, needles ...string) {
	t.Helper()
	tr := s.Transcript()
	for _, n := range needles {
		if !strings.Contains(tr, n) {
			t.Fatalf("no warning containing %q\ntranscript:\n%s", n, tr)
		}
	}
}

// needEntry fails unless the entry function exists in the started shell.
func needEntry(t *testing.T, s *Session) {
	t.Helper()
	if got := s.TypeOf("mw"); got != "function" {
		t.Fatalf("type of mw = %q, want function: the entry function must survive the fault\ntranscript:\n%s", got, s.Transcript())
	}
}

// needJump fails unless `bm go work` works: status 0, the shell lands in the
// bookmark directory and MW_EXAMPLE_LAST is exported. It reads the state back
// with RunEnv so it also holds in NonInteractive mode.
func needJump(t *testing.T, h *Home, s *Session) {
	t.Helper()
	if got := s.TypeOf("bm"); got != "function" {
		t.Fatalf("type of bm = %q, want function\ntranscript:\n%s", got, s.Transcript())
	}
	r := s.RunEnv("bm go work", "MW_EXAMPLE_LAST")
	if r.RC != 0 || r.PWD != h.Path("work") {
		t.Fatalf("bm go work: rc = %d, PWD = %q, want 0 and %q\ntranscript:\n%s", r.RC, r.PWD, h.Path("work"), s.Transcript())
	}
	wantEnv(t, s, r, "MW_EXAMPLE_LAST", "work")
}

// neverRan fails when an add-on's invocation log exists: it logs every call, so
// an absent log proves it never executed.
func neverRan(t *testing.T, name, log string) {
	t.Helper()
	if _, err := os.Stat(log); err == nil {
		t.Errorf("add-on %s was executed:\n%s", name, readFile(t, log))
	}
}

// TestStartupFaults is the SC4 fault matrix: in every lane, shell and mode each
// fault leaves a shell that starts (Start returned), prints a warning naming the
// faulty part and keeps every other function working. Where example is enabled
// too, `bm go work` must still work. In NonInteractive cells the stderr of init
// lands in the pty transcript as well, so the same assertions hold.
func TestStartupFaults(t *testing.T) {
	ForEachShellMode(t, func(t *testing.T, sh Shell, mode Mode) {
		t.Run("brokencfg", func(t *testing.T) {
			h := NewHome(t)
			h.WriteConfig(brokenYAML)
			s := Start(t, h, sh, mode, StartOpts{})
			needWarning(t, s, "config.yaml line", "only the entry function")
			needEntry(t, s)
		})

		// brokencfg-replay is the D-13 key link: with a last-good snapshot, a broken
		// config.yaml still gives the add-on functions, and `run` uses the same
		// snapshot, so the replayed `bm go work` really changes PWD and the env. It
		// fails if `run` died on the parse error that init degraded past.
		t.Run("brokencfg-replay", func(t *testing.T) {
			h := NewHome(t)
			enableExample(h)
			// Prime the snapshot: one session that runs `mw version`. A NonInteractive
			// session is one Run, which is a whole shell start and so writes it too.
			s1 := Start(t, h, sh, mode, StartOpts{})
			if r := s1.Run("mw version"); r.RC != 0 {
				t.Fatalf("priming: mw version rc = %d\ntranscript:\n%s", r.RC, s1.Transcript())
			}
			s1.Close()

			h.WriteConfig(brokenYAML)
			s2 := Start(t, h, sh, mode, StartOpts{})
			needWarning(t, s2, "config.yaml line", "using last good init")
			needEntry(t, s2)
			needJump(t, h, s2)
			// `run` read the same snapshot, and said so when it did.
			needWarning(t, s2, "using last good config")
		})

		t.Run("missing", func(t *testing.T) {
			h := NewHome(t)
			writeExampleBookmarks(h)
			h.WriteConfig("schema: 1\naddons:\n  ghost:\n    enabled: true\n  example:\n    enabled: true\n")
			s := Start(t, h, sh, mode, StartOpts{})
			needWarning(t, s, "addons.ghost")
			needEntry(t, s)
			needJump(t, h, s)
		})

		t.Run("hang", func(t *testing.T) {
			h := NewHome(t)
			writeAddonExe(t, h, "bin/my-workspace-hang", hangAddonScript)
			writeExampleBookmarks(h)
			h.WriteConfig("schema: 1\ncore:\n  addon_timeout: 500ms\n" +
				"addons:\n  hang:\n    enabled: true\n  example:\n    enabled: true\n")
			s := Start(t, h, sh, mode, StartOpts{ExtraEnv: []string{faultPath(h)}})
			needWarning(t, s, "addons.hang", "timed out")
			needEntry(t, s)
			needJump(t, h, s)
		})

		t.Run("garbage", func(t *testing.T) {
			h := NewHome(t)
			writeAddonExe(t, h, "bin/my-workspace-garbage", "#!/bin/sh\nprintf '%s\\n' '{not json'\n")
			writeExampleBookmarks(h)
			h.WriteConfig("schema: 1\naddons:\n  garbage:\n    enabled: true\n  example:\n    enabled: true\n")
			s := Start(t, h, sh, mode, StartOpts{ExtraEnv: []string{faultPath(h)}})
			needWarning(t, s, "addons.garbage")
			needEntry(t, s)
			needJump(t, h, s)
		})

		t.Run("proto2", func(t *testing.T) {
			h := NewHome(t)
			v2 := `{"protocol":2,"name":"future","version":"9","commands":[{"id":"main","default_name":"future-cmd"}]}`
			writeLoggedAddon(t, h, "bin", "future", v2, "speaks protocol 2")
			writeExampleBookmarks(h)
			h.WriteConfig("schema: 1\naddons:\n  future:\n    enabled: true\n  example:\n    enabled: true\n")
			s := Start(t, h, sh, mode, StartOpts{ExtraEnv: []string{faultPath(h)}})
			needWarning(t, s, "addons.future", "protocol 2 not supported")
			needEntry(t, s)
			wantNotFunction(t, s, "future-cmd")
			needJump(t, h, s)
		})

		// planted: executables named my-workspace-* that config.yaml does not enable,
		// or enables with enabled: false, are never run, even when they sit on PATH
		// and in the add-on directory.
		t.Run("planted", func(t *testing.T) {
			h := NewHome(t)
			copyExampleAddon(t, h)
			writeExampleBookmarks(h)
			evilLog, _ := writeLoggedAddon(t, h, "bin", "evil", manifestFor("evil"), "on PATH, not in config")
			writeLoggedAddon(t, h, "addons", "evil", manifestFor("evil"), "in MW_ADDON_DIR, not in config")
			offLog, _ := writeLoggedAddon(t, h, "bin", "off", manifestFor("off"), "on PATH, enabled false")
			writeLoggedAddon(t, h, "addons", "off", manifestFor("off"), "in MW_ADDON_DIR, enabled false")
			h.WriteConfig("schema: 1\naddons:\n  example:\n    enabled: true\n  off:\n    enabled: false\n")
			s := Start(t, h, sh, mode, StartOpts{ExtraEnv: []string{
				"MW_ADDON_DIR=" + h.Path("addons"),
				faultPath(h),
			}})
			needEntry(t, s)
			needJump(t, h, s)
			wantNotFunction(t, s, "evil-cmd")
			wantNotFunction(t, s, "off-cmd")
			neverRan(t, "evil", evilLog)
			neverRan(t, "off", offLog)
		})

		// kill: MW_DISABLE=1 turns the whole tool off for this shell: no functions
		// and no output of ours at all.
		t.Run("kill", func(t *testing.T) {
			h := NewHome(t)
			enableExample(h)
			s := Start(t, h, sh, mode, StartOpts{ExtraEnv: []string{"MW_DISABLE=1"}})
			for _, name := range []string{"mw", "bm"} {
				wantNotFunction(t, s, name)
			}
			for _, line := range strings.Split(s.Transcript(), "\n") {
				if strings.HasPrefix(strings.TrimRight(line, "\r"), "my-workspace:") {
					t.Fatalf("MW_DISABLE=1 still printed %q\ntranscript:\n%s", line, s.Transcript())
				}
			}
		})
	})
}
