package shelltest

import (
	"os"
	"strings"
	"testing"
)

// TestKubeInitStub (WRAP-04, D-25, T-05-11): the shell-start half of fail
// closed. A first shell start with the kube add-on loading records its
// fail-closed wrap in <state>/failclosed-wraps.json (0600). With the add-on's
// binary then gone, the next shell start still defines kubectl, as a function
// that refuses: it says the add-on did not load, points to doctor, returns 1
// and never runs kubectl, while kubectl-ordinary still reaches the real one and
// init warned once that kubectl refuses until the add-on loads; mw_kube_prompt
// is still defined and shows a red [k8s:?]. Disabling the
// add-on is a choice, not a failure: the next shell has plain kubectl again.
func TestKubeInitStub(t *testing.T) {
	ForEachShellModeIn(t, []Mode{Interactive}, func(t *testing.T, sh Shell, mode Mode) {
		h, kc := kubeHome(t, true)
		if err := os.MkdirAll(h.Path("addons"), 0o755); err != nil {
			t.Fatal(err)
		}
		addonExe := h.Path("addons/my-workspace-kube")
		copyFile(t, "/opt/mw/addons/my-workspace-kube", addonExe)
		logPath := h.Path("fake.log")
		env := []string{fakePATH, "MW_FAKE_LOG=" + logPath, "KUBECONFIG=" + kc, "MW_ADDON_DIR=" + h.Path("addons")}

		// 1. The add-on loads: the guard is defined and the record names kubectl.
		s := Start(t, h, sh, mode, StartOpts{ExtraEnv: env})
		if got := s.TypeOf("kubectl"); got != "function" {
			t.Fatalf("first shell: type of kubectl = %q, want function\ntranscript:\n%s", got, s.Transcript())
		}
		s.Close()
		rec := h.Path(".local/state/my-workspace/failclosed-wraps.json")
		fi, err := os.Stat(rec)
		if err != nil {
			t.Fatalf("no fail-closed record after a good shell start: %v", err)
		}
		if perm := fi.Mode().Perm(); perm != 0o600 {
			t.Errorf("%s mode = %o, want 600", rec, perm)
		}
		if data, _ := os.ReadFile(rec); !strings.Contains(string(data), `"kubectl"`) {
			t.Errorf("the record does not name kubectl:\n%s", data)
		}

		// 2. The add-on is gone at the next shell start: kubectl refuses.
		if err := os.Remove(addonExe); err != nil {
			t.Fatal(err)
		}
		s = Start(t, h, sh, mode, StartOpts{ExtraEnv: env})
		if !strings.Contains(s.Transcript(), "refuses until it loads") {
			t.Errorf("init did not warn that kubectl refuses until the add-on loads\ntranscript:\n%s", s.Transcript())
		}
		if got := s.TypeOf("kubectl"); got != "function" {
			t.Fatalf("second shell: type of kubectl = %q, want function (the refusing stub)\ntranscript:\n%s", got, s.Transcript())
		}
		mark := len(s.Transcript())
		if r := s.Run("kubectl get pods"); r.RC != 1 {
			t.Errorf("kubectl get pods rc = %d, want 1\ntranscript:\n%s", r.RC, s.Transcript()[mark:])
		}
		out := s.Transcript()[mark:]
		for _, want := range []string{"did not load", "refusing to run kubectl", "my-workspace doctor", "kubectl-ordinary"} {
			if !strings.Contains(out, want) {
				t.Errorf("the refusal lacks %q\ntranscript:\n%s", want, out)
			}
		}
		wantNotCalled(t, logPath, "the refusing stub", out)

		// The prompt function stays defined, as the stub: a PS1 that calls it
		// shows a red unknown cluster instead of "command not found" (D-25 with
		// KUBE-09), and it runs no program.
		if got := s.TypeOf("mw_kube_prompt"); got != "function" {
			t.Errorf("second shell: type of mw_kube_prompt = %q, want function (the stub)\ntranscript:\n%s", got, s.Transcript())
		}
		_ = os.Remove(h.Path("out/p"))
		promptLine := `mw_kube_prompt > "$MW_OUT/p"`
		if sh == Fish {
			promptLine = `begin; set -lx TERM xterm-256color; mw_kube_prompt > "$MW_OUT/p"; end`
		}
		mark = len(s.Transcript())
		if r := s.Run(promptLine); r.RC != 0 {
			t.Errorf("mw_kube_prompt rc = %d, want 0\ntranscript:\n%s", r.RC, s.Transcript()[mark:])
		}
		got, _ := os.ReadFile(h.Path("out/p"))
		if !strings.Contains(string(got), "[k8s:?]") || !strings.Contains(string(got), "\x1b[31m") {
			t.Errorf("the stub prompt printed %q, want a red [k8s:?]", got)
		}
		wantNotCalled(t, logPath, "the stub prompt", s.Transcript()[mark:])

		mark = len(s.Transcript())
		if r := s.Run("kubectl-ordinary get pods"); r.RC != 0 {
			t.Fatalf("kubectl-ordinary get pods rc = %d, want 0\ntranscript:\n%s", r.RC, s.Transcript()[mark:])
		}
		if got, want := fakeLog(t, logPath), "kubectl\x00get\x00pods\x00\n"; got != want {
			t.Errorf("kubectl-ordinary get pods reached the fake as %q, want %q", got, want)
		}
		s.Close()

		// 3. Disabling the add-on is the user's choice: no stub, plain kubectl.
		h.WriteConfig("schema: 1\naddons:\n  kube:\n    enabled: false\n")
		s = Start(t, h, sh, mode, StartOpts{ExtraEnv: env})
		if got := s.TypeOf("kubectl"); got != "file" {
			t.Errorf("third shell (kube disabled): type of kubectl = %q, want file\ntranscript:\n%s", got, s.Transcript())
		}
		if strings.Contains(s.Transcript(), "refuses until it loads") {
			t.Errorf("a disabled add-on still warned about a refusing stub\ntranscript:\n%s", s.Transcript())
		}
	})
}
