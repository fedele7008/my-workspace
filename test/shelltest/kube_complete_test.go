package shelltest

import (
	"strings"
	"testing"
)

// kubeCompleteHome is kubeHome (prod-eu, production) plus dev-us (production:
// false), with the user's own names for the commands: mk for kube and kx for
// switch (D-01). It returns the home and prod-eu's kubeconfig.
func kubeCompleteHome(t *testing.T) (*Home, string) {
	t.Helper()
	h, kc := kubeHome(t, true)
	h.WriteConfig("schema: 1\naddons:\n  kube:\n    enabled: true\n    commands:\n      kube: mk\n      switch: kx\n")
	dev := h.Path("kc/dev-us.yaml")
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
	h.WriteFile(".config/my-workspace/kube.yaml", "schema: 1\nclusters:\n"+
		"- name: prod-eu\n  kubeconfig: "+kc+"\n  context: prod-eu\n"+
		"- name: dev-us\n  kubeconfig: "+dev+"\n  context: dev-us\n  server: https://api.dev-us.example.test\n  production: false\n")
	return h, kc
}

// TestKubeComplete (KUBE-02, KUBE-08, D-01): in a live bash, zsh and fish the
// kube add-on's commands complete under the user's names: `kx <Tab>` lists
// both clusters, `mk rm <Tab>` too, `mk color dev-us <Tab>` lists the colors.
// The guarded kubectl keeps kubectl's own completion: with the real kubectl
// first on PATH and a production KUBECONFIG, `kubectl rol<Tab>` offers
// rollout, and the guard never runs (no PRODUCTION banner).
func TestKubeComplete(t *testing.T) {
	RequireContainer(t)
	t.Run(Lane(), func(t *testing.T) {
		for _, sh := range []Shell{Bash, Zsh, Fish} {
			t.Run(string(sh), func(t *testing.T) {
				h, kc := kubeCompleteHome(t)
				if sh == Zsh {
					zshBare(h)
				}
				s := startComplete(t, h, sh, StartOpts{ExtraEnv: []string{
					"PATH=/opt/mw/fixtures/real:/opt/mw/bin:/usr/local/bin:/usr/bin:/bin",
					"KUBECONFIG=" + kc,
				}})

				for _, c := range []struct {
					typed, waitFor string
					want           []string
				}{
					{"kx ", "prod-eu", []string{"dev-us", "prod-eu"}},
					{"mk rm ", "prod-eu", []string{"dev-us", "prod-eu"}},
					{"mk color dev-us ", "magenta", []string{"blue", "cyan", "green", "magenta", "none", "red", "yellow"}},
				} {
					flat := listCandidates(t, s, sh, c.typed, c.waitFor)
					for _, w := range c.want {
						if !strings.Contains(flat, w) {
							t.Errorf("`%s<Tab><Tab>` lacks %q:\n%s", c.typed, w, flat)
						}
					}
				}

				mark := len(s.Transcript())
				flat := listCandidates(t, s, sh, "kubectl rol", "lout")
				if !strings.Contains(flat, "rollout") {
					t.Errorf("`kubectl rol<Tab>` does not offer rollout:\n%s", flat)
				}
				if tail := s.Transcript()[mark:]; strings.Contains(tail, "PRODUCTION") {
					t.Errorf("completing kubectl went through the guard:\n%s", tail)
				}
			})
		}
	})
}
