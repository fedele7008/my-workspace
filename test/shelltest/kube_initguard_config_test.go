package shelltest

import (
	"strings"
	"testing"
)

// TestKubeInitGuardConfig (C-CR-02): a config.yaml that cannot be used says
// nothing about which add-ons are on, so the fail-closed record decides and
// kubectl refuses. Two ways: a file init will not read (over 1 MiB), and a
// file that does not parse with no last-good snapshot to replay.
func TestKubeInitGuardConfig(t *testing.T) {
	ForEachShellModeIn(t, []Mode{Interactive}, func(t *testing.T, sh Shell, mode Mode) {
		t.Run("config cannot be read", func(t *testing.T) {
			h, _, logPath, env := kubeGuardHome(t)
			goodStart(t, h, sh, env)
			h.WriteConfig("schema: 1\n" + strings.Repeat("# padding\n", 110000))
			s := Start(t, h, sh, mode, StartOpts{ExtraEnv: env})
			wantRefusingStub(t, s, logPath)
		})
		t.Run("broken config, no snapshot", func(t *testing.T) {
			h, _, logPath, env := kubeGuardHome(t)
			goodStart(t, h, sh, env)
			lastGoodSnapshots(t, h)
			h.WriteConfig("schema: [\n")
			s := Start(t, h, sh, mode, StartOpts{ExtraEnv: env})
			wantRefusingStub(t, s, logPath)
		})
	})
}
