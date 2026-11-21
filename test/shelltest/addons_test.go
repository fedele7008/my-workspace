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
