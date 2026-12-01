package shelltest

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// kubeGuardHome is kubeHome with the session's own copy of the kube add-on
// (MW_ADDON_DIR), so a case can remove it. It returns the home, the add-on
// path, the fake kubectl's log and the session environment.
func kubeGuardHome(t *testing.T) (*Home, string, string, []string) {
	t.Helper()
	h, kc := kubeHome(t, true)
	if err := os.MkdirAll(h.Path("addons"), 0o755); err != nil {
		t.Fatal(err)
	}
	exe := h.Path("addons/my-workspace-kube")
	copyFile(t, "/opt/mw/addons/my-workspace-kube", exe)
	logPath := h.Path("fake.log")
	env := []string{fakePATH, "MW_FAKE_LOG=" + logPath, "KUBECONFIG=" + kc, "MW_ADDON_DIR=" + h.Path("addons")}
	return h, exe, logPath, env
}

// wantGuardWrapper checks that kubectl is the guarding wrapper: a function
// whose read-only call goes through the core and the guard to the fake
// kubectl with the words typed.
func wantGuardWrapper(t *testing.T, s *Session, logPath string) {
	t.Helper()
	if got := s.TypeOf("kubectl"); got != "function" {
		t.Fatalf("type of kubectl = %q, want function (the guard)\ntranscript:\n%s", got, s.Transcript())
	}
	_ = os.Remove(logPath)
	mark := len(s.Transcript())
	if r := s.Run("kubectl get pods"); r.RC != 0 {
		t.Fatalf("kubectl get pods rc = %d, want 0\ntranscript:\n%s", r.RC, s.Transcript()[mark:])
	}
	if got, want := fakeLog(t, logPath), "kubectl\x00get\x00pods\x00\n"; got != want {
		t.Errorf("kubectl get pods reached the fake as %q, want %q", got, want)
	}
	_ = os.Remove(logPath)
}

// wantRefusingStub checks that kubectl is the refusing stub: it returns 1,
// says it refuses, never runs kubectl, and kubectl-ordinary still reaches the
// real one.
func wantRefusingStub(t *testing.T, s *Session, logPath string) {
	t.Helper()
	if got := s.TypeOf("kubectl"); got != "function" {
		t.Fatalf("type of kubectl = %q, want function (the refusing stub)\ntranscript:\n%s", got, s.Transcript())
	}
	_ = os.Remove(logPath)
	mark := len(s.Transcript())
	if r := s.Run("kubectl get pods"); r.RC != 1 {
		t.Errorf("kubectl get pods rc = %d, want 1\ntranscript:\n%s", r.RC, s.Transcript()[mark:])
	}
	out := s.Transcript()[mark:]
	if !strings.Contains(out, "refusing to run kubectl") {
		t.Errorf("the refusal lacks %q\ntranscript:\n%s", "refusing to run kubectl", out)
	}
	wantNotCalled(t, logPath, "the refusing stub", out)
	wantHatch(t, s, logPath)
}

// wantHatch checks that kubectl-ordinary reaches the fake kubectl directly.
func wantHatch(t *testing.T, s *Session, logPath string) {
	t.Helper()
	_ = os.Remove(logPath)
	mark := len(s.Transcript())
	if r := s.Run("kubectl-ordinary get pods"); r.RC != 0 {
		t.Fatalf("kubectl-ordinary get pods rc = %d, want 0\ntranscript:\n%s", r.RC, s.Transcript()[mark:])
	}
	if got, want := fakeLog(t, logPath), "kubectl\x00get\x00pods\x00\n"; got != want {
		t.Errorf("kubectl-ordinary get pods reached the fake as %q, want %q", got, want)
	}
	_ = os.Remove(logPath)
}

// goodStart starts and closes one shell in which kube loads, so the
// fail-closed record and the last-good snapshot exist.
func goodStart(t *testing.T, h *Home, sh Shell, env []string) {
	t.Helper()
	s := Start(t, h, sh, Interactive, StartOpts{ExtraEnv: env})
	if got := s.TypeOf("kubectl"); got != "function" {
		t.Fatalf("good start: type of kubectl = %q, want function\ntranscript:\n%s", got, s.Transcript())
	}
	s.Close()
}

// TestKubeInitGuard (C-CR-01..03, D-25, WRAP-04): while kube is enabled, no
// shell start in bash, zsh or fish leaves plain kubectl to the real binary.
// Whatever goes wrong at shell start, kubectl is the guarding wrapper or the
// refusing stub, and kubectl-ordinary still reaches the real kubectl.
func TestKubeInitGuard(t *testing.T) {
	ForEachShellModeIn(t, []Mode{Interactive}, func(t *testing.T, sh Shell, mode Mode) {
		// C-CR-01: config-level problems must not drop the wrapper.
		t.Run("unknown wrap mode", func(t *testing.T) {
			h, _, logPath, env := kubeGuardHome(t)
			h.WriteConfig("schema: 1\naddons:\n  kube:\n    enabled: true\n    wraps:\n      kubectl:\n        mode: overide\n")
			s := Start(t, h, sh, mode, StartOpts{ExtraEnv: env})
			wantGuardWrapper(t, s, logPath)
			wantHatch(t, s, logPath)
		})
		t.Run("entry name is kubectl", func(t *testing.T) {
			h, _, logPath, env := kubeGuardHome(t)
			h.WriteConfig("schema: 1\ncore:\n  entry_name: kubectl\naddons:\n  kube:\n    enabled: true\n")
			s := Start(t, h, sh, mode, StartOpts{ExtraEnv: env})
			if !strings.Contains(s.Transcript(), "stays with add-on kube (it fails closed)") {
				t.Errorf("init did not say kube keeps kubectl\ntranscript:\n%s", s.Transcript())
			}
			wantGuardWrapper(t, s, logPath)
		})
		t.Run("escape hatch named kubectl", func(t *testing.T) {
			h, _, logPath, env := kubeGuardHome(t)
			h.WriteConfig("schema: 1\naddons:\n  kube:\n    enabled: true\n    wraps:\n      kubectl:\n        original: kubectl\n")
			s := Start(t, h, sh, mode, StartOpts{ExtraEnv: env})
			wantGuardWrapper(t, s, logPath)
		})
	})
}

// lastGoodSnapshots removes every init-last-good-<shell>.json of the home.
func lastGoodSnapshots(t *testing.T, h *Home) {
	t.Helper()
	ms, _ := filepath.Glob(h.Path(".cache/my-workspace/init-last-good-*.json"))
	for _, m := range ms {
		if err := os.Remove(m); err != nil {
			t.Fatal(err)
		}
	}
}
