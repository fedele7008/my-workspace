package shelltest

import (
	"os"
	"strings"
	"testing"
)

// TestKubeInitGuardNeverLoaded (C-CR-03): `addons enable kube` marks kubectl
// fail_closed in config.yaml, so a shell start where kube has never loaded
// (the binary moved right after the enable, a new machine, a wiped state
// dir) still defines the refusing kubectl, with no fail-closed record.
func TestKubeInitGuardNeverLoaded(t *testing.T) {
	ForEachShellModeIn(t, []Mode{Interactive}, func(t *testing.T, sh Shell, mode Mode) {
		h, exe, logPath, env := kubeGuardHome(t)
		h.WriteConfig("schema: 1\n")
		r := runCore(t, h, env, "addons", "enable", "kube", "--yes", "--allow-shadow", "kubectl")
		if r.RC != 0 {
			t.Fatalf("addons enable kube rc = %d\nstderr:\n%s", r.RC, r.Stderr)
		}
		cfg := readFile(t, h.Path(".config/my-workspace/config.yaml"))
		if !strings.Contains(cfg, "fail_closed: true") {
			t.Errorf("addons enable did not mark kubectl fail_closed:\n%s", cfg)
		}
		if err := os.Remove(exe); err != nil {
			t.Fatal(err)
		}
		_ = os.Remove(h.Path(".local/state/my-workspace/failclosed-wraps.json"))
		s := Start(t, h, sh, mode, StartOpts{ExtraEnv: env})
		wantRefusingStub(t, s, logPath)
	})
}
