package shelltest

import (
	"os"
	"strings"
	"testing"
)

// kubeSwitchVars are the three variables a per-terminal switch owns (D-14).
var kubeSwitchVars = []string{"KUBECONFIG", "MW_KUBE_CLUSTER", "MW_KUBE_PROD"}

// TestKubeSwitchTerminal (KUBE-01, KUBE-02, D-06, D-14, D-28): in a live bash,
// zsh and fish, `kube add` registers a kubeconfig the user points at and `kc
// NAME` switches only the terminal it runs in. A new entry is production, so
// MW_KUBE_PROD is 1. A second terminal of the same home, started before the
// switch, keeps KUBECONFIG unset. `kc --unset` removes all three variables. With
// the kubeconfig file gone, `kc NAME` refuses with the re-add hint and leaves
// the terminal's KUBECONFIG as it was.
func TestKubeSwitchTerminal(t *testing.T) {
	for _, sh := range pickerShells {
		t.Run(string(sh), func(t *testing.T) {
			RequireContainer(t)
			h := NewHome(t)
			h.WriteConfig("schema: 1\naddons:\n  kube:\n    enabled: true\n")
			kc := h.Path("kc/dev-us.yaml")
			h.WriteFile("kc/dev-us.yaml", `apiVersion: v1
kind: Config
current-context: dev-us
clusters:
- name: dev-us
  cluster:
    server: https://api.dev-us.example.test
contexts:
- name: dev-us
  context:
    cluster: dev-us
    user: dev-us
users:
- name: dev-us
  user:
    token: fake-token-for-tests
`)
			a := Start(t, h, sh, Interactive, StartOpts{})
			b := Start(t, h, sh, Interactive, StartOpts{})
			for _, s := range []*Session{a, b} {
				for _, fn := range []string{"kube", "kc"} {
					if got := s.TypeOf(fn); got != "function" {
						t.Fatalf("type of %s = %q, want function\ntranscript:\n%s", fn, got, s.Transcript())
					}
				}
			}

			if r := a.Run("kube add dev-us $HOME/kc/dev-us.yaml"); r.RC != 0 {
				t.Fatalf("kube add rc = %d\ntranscript:\n%s", r.RC, a.Transcript())
			}
			if !strings.Contains(a.Transcript(), "production") {
				t.Errorf("kube add did not say the new entry is production\ntranscript:\n%s", a.Transcript())
			}
			if r := a.Run("kc dev-us"); r.RC != 0 {
				t.Fatalf("kc dev-us rc = %d\ntranscript:\n%s", r.RC, a.Transcript())
			}
			want := map[string]string{"KUBECONFIG": kc, "MW_KUBE_CLUSTER": "dev-us", "MW_KUBE_PROD": "1"}
			for _, name := range kubeSwitchVars {
				if v, ok := a.Getenv(name); !ok || v != want[name] {
					t.Errorf("after kc dev-us: %s = %q (set %v), want %q\ntranscript:\n%s", name, v, ok, want[name], a.Transcript())
				}
			}
			if !strings.Contains(a.Transcript(), "dev-us (PROD)") {
				t.Errorf("kc dev-us did not say where it went\ntranscript:\n%s", a.Transcript())
			}

			for _, name := range kubeSwitchVars {
				if v, ok := b.Getenv(name); ok {
					t.Errorf("second terminal has %s = %q, want unset\ntranscript:\n%s", name, v, b.Transcript())
				}
			}

			if r := a.Run("kc --unset"); r.RC != 0 {
				t.Fatalf("kc --unset rc = %d\ntranscript:\n%s", r.RC, a.Transcript())
			}
			for _, name := range kubeSwitchVars {
				if v, ok := a.Getenv(name); ok {
					t.Errorf("after kc --unset: %s = %q, want unset\ntranscript:\n%s", name, v, a.Transcript())
				}
			}

			if r := a.Run("kc dev-us"); r.RC != 0 {
				t.Fatalf("second kc dev-us rc = %d\ntranscript:\n%s", r.RC, a.Transcript())
			}
			if err := os.Remove(kc); err != nil {
				t.Fatal(err)
			}
			mark := len(a.Transcript())
			if r := a.Run("kc dev-us"); r.RC != 1 {
				t.Errorf("kc dev-us with the file gone rc = %d, want 1\ntranscript:\n%s", r.RC, a.Transcript()[mark:])
			}
			if !strings.Contains(a.Transcript()[mark:], "add dev-us") {
				t.Errorf("the refusal lacks the re-add hint\ntranscript:\n%s", a.Transcript()[mark:])
			}
			if v, ok := a.Getenv("KUBECONFIG"); !ok || v != kc {
				t.Errorf("a refused switch changed KUBECONFIG to %q (set %v), want %q", v, ok, kc)
			}
		})
	}
}
