package shelltest

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"my-workspace/internal/kubeaddon"
)

// reviewfixOracle is the shared fixture of the Phase 05 review-fix oracles: the
// loopback hit server, a HOME whose ~/.kube/config is context ctx-a on tag "a",
// and the environment the real kubectl runs with there.
type reviewfixOracle struct {
	hs   *hitServer
	h    *Home
	home string
	env  []string
}

func newReviewfixOracle(t *testing.T) *reviewfixOracle {
	t.Helper()
	RequireContainer(t)
	requireRealKubectl(t)
	o := &reviewfixOracle{hs: newHitServer(t), h: NewHome(t)}
	o.home = o.h.Path("home-a")
	o.write(t, filepath.Join(o.home, ".kube", "config"),
		oracleKubeconfig(o.hs, "ctx-a", [][2]string{{"ctx-a", "cl-a"}}, [][2]string{{"cl-a", "a"}}))
	o.env = []string{"HOME=" + o.home, "PATH=/usr/bin:/bin"}
	return o
}

func (o *reviewfixOracle) write(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

// contacted runs the real kubectl with args (and extra env) and returns the
// one server tag it contacted ("" for none); several tags fail the test.
func (o *reviewfixOracle) contacted(t *testing.T, extra []string, args []string) string {
	t.Helper()
	o.hs.reset()
	r := runRealKubectl(t, o.home, append(append([]string{}, o.env...), extra...), args)
	got := tags(o.hs.seen())
	switch len(got) {
	case 0:
		return ""
	case 1:
		return got[0]
	}
	t.Fatalf("kubectl %q contacted several servers %v\noutput:\n%s", args, got, r.out)
	return ""
}

// TestKubeKubercOracle (A-CR-03, A-CR-04, D-29): the kuberc shapes the guard
// now reads, proved against the pinned real kubectl. For each kuberc the real
// kubectl contacts the server the kuberc picks (tag x), not the context's
// (tag a), and kubeaddon.Resolve on the same argv and environment flags the
// call as retargeted, so the guard never vouches for the context's cluster.
func TestKubeKubercOracle(t *testing.T) {
	o := newReviewfixOracle(t)
	x := o.hs.url("x")
	raw := []string{"get", "--raw", "/healthz"}
	for _, row := range []struct {
		name, body string
		args       []string
	}{
		{"v1beta1 default", "apiVersion: kubectl.config.k8s.io/v1beta1\nkind: Preference\ndefaults:\n- command: get\n  options:\n  - name: server\n    default: " + x + "\n", raw},
		{"v1alpha1 override", "apiVersion: kubectl.config.k8s.io/v1alpha1\nkind: Preference\noverrides:\n- command: get\n  flags:\n  - name: server\n    default: " + x + "\n", raw},
		{"Preference in the second document", "apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: x\n---\napiVersion: kubectl.config.k8s.io/v1beta1\nkind: Preference\ndefaults:\n- command: get\n  options:\n  - name: server\n    default: " + x + "\n", raw},
		{"alias option", "apiVersion: kubectl.config.k8s.io/v1beta1\nkind: Preference\naliases:\n- name: kg\n  command: get\n  options:\n  - name: server\n    default: " + x + "\n", []string{"kg", "--raw", "/healthz"}},
		{"alias prependArgs", "apiVersion: kubectl.config.k8s.io/v1beta1\nkind: Preference\naliases:\n- name: kg\n  command: get\n  prependArgs:\n  - --server=" + x + "\n", []string{"kg", "--raw", "/healthz"}},
	} {
		t.Run(row.name, func(t *testing.T) {
			kuberc := o.h.Path("kuberc-" + strings.ReplaceAll(row.name, " ", "-"))
			o.write(t, kuberc, row.body)
			extra := []string{"KUBERC=" + kuberc}
			if got := o.contacted(t, extra, row.args); got != "x" {
				t.Fatalf("kubectl %q with the kuberc contacted %q, want x", row.args, got)
			}
			env := append(append([]string{}, o.env...), extra...)
			tg := kubeaddon.Resolve(kubeaddon.Scan(row.args), func(k string) string { return envValue(env, k) }, o.home)
			if !tg.Retarget || tg.Server != "" || !strings.Contains(tg.Why(), "kuberc") {
				t.Errorf("Resolve(%q): retarget=%v server %q why %q; want a kuberc retarget with no server", row.args, tg.Retarget, tg.Server, tg.Why())
			}
		})
	}
}
