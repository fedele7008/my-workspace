package shelltest

import (
	"os"
	"strings"
	"testing"
)

// policyHome is kubeHome plus the user policy of KUBE-06 / D-12: kube.yaml's
// global policy warns on scale; prod-eu (production) blocks delete and allows
// rollout restart; prod-us (production) has no overrides; dev (production:
// false) blocks delete, which never matters because dev is not guarded. It
// returns the home and the kubeconfig path of each cluster.
func policyHome(t *testing.T) (*Home, map[string]string) {
	t.Helper()
	h, _ := kubeHome(t, true)
	kc := map[string]string{}
	for _, name := range []string{"prod-eu", "prod-us", "dev"} {
		kc[name] = h.Path("kc/" + name + ".yaml")
		h.WriteFile("kc/"+name+".yaml", "apiVersion: v1\nkind: Config\ncurrent-context: "+name+
			"\nclusters:\n- name: "+name+"\n  cluster:\n    server: https://api."+name+".example.test\n"+
			"contexts:\n- name: "+name+"\n  context:\n    cluster: "+name+"\n    user: "+name+
			"\nusers:\n- name: "+name+"\n  user:\n    token: fake-token-for-tests\n")
	}
	h.WriteFile(".config/my-workspace/kube.yaml", `schema: 1
policy:
  scale: warn
clusters:
- name: prod-eu
  kubeconfig: `+kc["prod-eu"]+`
  context: prod-eu
  production: true
  policy:
    delete: block
    "rollout restart": allow
- name: prod-us
  kubeconfig: `+kc["prod-us"]+`
  context: prod-us
- name: dev
  kubeconfig: `+kc["dev"]+`
  context: dev
  server: https://api.dev.example.test
  production: false
  policy:
    delete: block
`)
	return h, kc
}

// TestKubePolicy (KUBE-06, D-12, ROADMAP SC3): the user policy through the
// live wrapper in an interactive bash. On prod-eu a delete is blocked by the
// cluster's own policy with status 1 and never reaches kubectl; a scale warns
// (global policy) and runs; a rollout restart is allowed without a prompt; a
// delete with --dry-run=server stays read-only. On prod-us, with no overrides,
// a delete asks for the cluster name and Enter cancels. On dev, which is not
// production, a delete reaches kubectl with no prompt despite its policy.
func TestKubePolicy(t *testing.T) {
	RequireContainer(t)
	h, kc := policyHome(t)
	logPath := h.Path("fake.log")
	s := Start(t, h, Bash, Interactive, StartOpts{ExtraEnv: []string{fakePATH, "MW_FAKE_LOG=" + logPath}})
	if got := s.TypeOf("kubectl"); got != "function" {
		t.Fatalf("type of kubectl = %q, want function\ntranscript:\n%s", got, s.Transcript())
	}
	called := func(t *testing.T) string {
		t.Helper()
		if _, err := os.Stat(logPath); os.IsNotExist(err) {
			return ""
		}
		return fakeLog(t, logPath)
	}
	for _, c := range []struct {
		name, cluster, cmd, ahead string
		rc                        int
		calls                     string // the fake's log, "" for never called
		want, never               []string
	}{
		{name: "block", cluster: "prod-eu", cmd: "kubectl delete pod x", rc: 1,
			want: []string{"blocked: delete is blocked on prod-eu by policy"}, never: []string{"PRODUCTION"}},
		{name: "warn", cluster: "prod-eu", cmd: "kubectl scale deploy x --replicas=2", rc: 0,
			calls: "kubectl\x00scale\x00deploy\x00x\x00--replicas=2\x00\n",
			want:  []string{"warning: scale on production prod-eu (policy warn)"}, never: []string{"PRODUCTION"}},
		{name: "allow", cluster: "prod-eu", cmd: "kubectl rollout restart deploy/x", rc: 0,
			calls: "kubectl\x00rollout\x00restart\x00deploy/x\x00\n", never: []string{"PRODUCTION", "warning", "blocked"}},
		{name: "dry-run server", cluster: "prod-eu", cmd: "kubectl delete pod x --dry-run=server", rc: 0,
			calls: "kubectl\x00delete\x00pod\x00x\x00--dry-run=server\x00\n", never: []string{"PRODUCTION", "blocked"}},
		{name: "confirm", cluster: "prod-us", cmd: "kubectl delete pod x", ahead: "\n", rc: 1,
			want: []string{"PRODUCTION", "prod-us", "Type the cluster name", "cancelled"}},
		{name: "not production", cluster: "dev", cmd: "kubectl delete pod x", rc: 0,
			calls: "kubectl\x00delete\x00pod\x00x\x00\n", never: []string{"PRODUCTION", "blocked", "warning"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			if r := s.Run("export KUBECONFIG=" + kc[c.cluster]); r.RC != 0 {
				t.Fatalf("export rc = %d\ntranscript:\n%s", r.RC, s.Transcript())
			}
			_ = os.Remove(logPath)
			mark := len(s.Transcript())
			var r Result
			if c.ahead != "" {
				r = s.RunKeys(c.cmd, Key{WaitFor: confirmAsk, Send: c.ahead})
			} else {
				r = s.Run(c.cmd)
			}
			out := s.Transcript()[mark:]
			if r.RC != c.rc {
				t.Errorf("%s on %s rc = %d, want %d\ntranscript:\n%s", c.cmd, c.cluster, r.RC, c.rc, out)
			}
			if got := called(t); got != c.calls {
				t.Errorf("%s on %s reached the fake as %q, want %q\ntranscript:\n%s", c.cmd, c.cluster, got, c.calls, out)
			}
			for _, w := range c.want {
				if !strings.Contains(out, w) {
					t.Errorf("%s on %s: transcript lacks %q\ntranscript:\n%s", c.cmd, c.cluster, w, out)
				}
			}
			for _, w := range c.never {
				if strings.Contains(out, w) {
					t.Errorf("%s on %s: transcript has %q\ntranscript:\n%s", c.cmd, c.cluster, w, out)
				}
			}
		})
	}
}
