package shelltest

import (
	"net/http"
	"os"
	"slices"
	"strings"
	"testing"
)

// kubeSharedHome is a home with the kube add-on enabled and one kubeconfig,
// kc/shared.yaml, holding two contexts: dev and prod (its current-context is
// prod). kube.yaml registers that one file twice: shared-dev pinned to dev
// with production: false, and shared-prod pinned to prod with no production
// key (production). devServer and prodServer are the two clusters' servers.
// It returns the home and the file's absolute path.
func kubeSharedHome(t *testing.T, devServer, prodServer string) (*Home, string) {
	t.Helper()
	h := NewHome(t)
	h.WriteConfig("schema: 1\naddons:\n  kube:\n    enabled: true\n")
	kc := h.Path("kc/shared.yaml")
	h.WriteFile("kc/shared.yaml", sharedKubeconfig(devServer, prodServer))
	h.WriteFile(".config/my-workspace/kube.yaml", "schema: 1\nclusters:\n"+
		"- name: shared-dev\n  kubeconfig: "+kc+"\n  context: dev\n  server: "+devServer+"\n  pinned: true\n  production: false\n"+
		"- name: shared-prod\n  kubeconfig: "+kc+"\n  context: prod\n  pinned: true\n")
	return h, kc
}

// sharedKubeconfig is the two-context kubeconfig of kubeSharedHome.
func sharedKubeconfig(devServer, prodServer string) string {
	return `apiVersion: v1
kind: Config
current-context: prod
clusters:
- name: dev
  cluster:
    server: ` + devServer + `
- name: prod
  cluster:
    server: ` + prodServer + `
contexts:
- name: dev
  context:
    cluster: dev
    user: shared
- name: prod
  context:
    cluster: prod
    user: shared
users:
- name: shared
  user:
    token: fake-token-for-tests
`
}

// TestKubeContext (D-17, D-23, KUBE-04): two contexts of one kubeconfig file are
// two clusters through the kubectl wrapper. In a live bash, after `kc
// shared-dev` the wrapper adds --context=dev to what it runs (at the front, so
// `exec web -- ls` and a `-n --` keep their meaning), and the delete runs with
// no prompt because the final argv's target is the non-production shared-dev;
// the user's own --context prod is left alone and meets the PRODUCTION confirm
// for shared-prod. After `kc shared-prod` the delete asks for shared-prod and
// runs with --context=prod. With the terminal following the global cluster
// (`kc shared-dev --global`, then `kc --unset`) the recorded global entry
// picks the context. A hand-set MW_KUBE_CLUSTER with KUBECONFIG on another file
// injects nothing and relaxes nothing. With the real kubectl and the loopback
// hit server, the injected context is the server kubectl really contacts.
func TestKubeContext(t *testing.T) {
	RequireContainer(t)
	if lane := Lane(); lane != "latest" {
		t.Skipf("runs in lane latest only (this is %q)", lane)
	}

	t.Run("fake kubectl", func(t *testing.T) {
		h, kc := kubeSharedHome(t, "https://api.dev.example.test", "https://api.prod.example.test")
		logPath := h.Path("fake.log")
		s := Start(t, h, Bash, Interactive, StartOpts{ExtraEnv: []string{fakePATH, "MW_FAKE_LOG=" + logPath}})
		if got := s.TypeOf("kubectl"); got != "function" {
			t.Fatalf("type of kubectl = %q, want function\ntranscript:\n%s", got, s.Transcript())
		}
		called := func() string {
			t.Helper()
			if _, err := os.Stat(logPath); os.IsNotExist(err) {
				return ""
			}
			return fakeLog(t, logPath)
		}
		argv := func(words ...string) string { return strings.Join(words, "\x00") + "\x00\n" }
		run := func(cmdline, ahead string, rc int, calls string, want, never []string) {
			t.Helper()
			_ = os.Remove(logPath)
			mark := len(s.Transcript())
			var r Result
			if ahead != "" {
				r = s.RunKeys(cmdline, Key{WaitFor: confirmAsk, Send: ahead})
			} else {
				r = s.Run(cmdline)
			}
			out := s.Transcript()[mark:]
			if r.RC != rc {
				t.Errorf("%s: rc = %d, want %d\ntranscript:\n%s", cmdline, r.RC, rc, out)
			}
			if got := called(); got != calls {
				t.Errorf("%s reached the fake as %q, want %q\ntranscript:\n%s", cmdline, got, calls, out)
			}
			for _, w := range want {
				if !strings.Contains(out, w) {
					t.Errorf("%s: transcript lacks %q\ntranscript:\n%s", cmdline, w, out)
				}
			}
			for _, w := range never {
				if strings.Contains(out, w) {
					t.Errorf("%s: transcript has %q\ntranscript:\n%s", cmdline, w, out)
				}
			}
		}
		mustRun := func(cmdline string) {
			t.Helper()
			if r := s.Run(cmdline); r.RC != 0 {
				t.Fatalf("%s: rc = %d\ntranscript:\n%s", cmdline, r.RC, s.Transcript())
			}
		}

		mustRun("kc shared-dev")
		if v, _ := s.Getenv("KUBECONFIG"); v != kc {
			t.Fatalf("after kc shared-dev KUBECONFIG = %q, want %q", v, kc)
		}
		run("kubectl get pods", "", 0, argv("kubectl", "--context=dev", "get", "pods"), nil, []string{"PRODUCTION"})
		run("kubectl delete pod x", "", 0, argv("kubectl", "--context=dev", "delete", "pod", "x"), nil,
			[]string{"PRODUCTION", "blocked"})
		run("kubectl exec web -- ls", "", 0, argv("kubectl", "--context=dev", "exec", "web", "--", "ls"), nil,
			[]string{"PRODUCTION", "blocked"})
		run("kubectl -n -- delete pod x", "", 0, argv("kubectl", "--context=dev", "-n", "--", "delete", "pod", "x"), nil,
			[]string{"PRODUCTION", "blocked"})
		// Help, local kubeconfig edits and plugins are never touched.
		run("kubectl delete -h", "", 0, argv("kubectl", "delete", "-h"), nil, nil)
		run("kubectl config use-context dev", "", 0, argv("kubectl", "config", "use-context", "dev"), nil, nil)
		// The user's own --context wins and is guarded on its own target.
		run("kubectl --context prod delete pod x", "\n", 1, "",
			[]string{"PRODUCTION", "shared-prod", "kubectl --context prod delete pod x", "cancelled"}, []string{"--context=dev"})

		mustRun("kc shared-prod")
		run("kubectl delete pod x", "shared-prod\n", 0, argv("kubectl", "--context=prod", "delete", "pod", "x"),
			[]string{"PRODUCTION", "shared-prod", "kubectl '--context=prod' delete pod x"}, nil)
		run("kubectl delete pod x", "\n", 1, "", []string{"PRODUCTION", "cancelled"}, nil)

		// Following the global cluster: the recorded global entry picks the context.
		mustRun("kc shared-dev --global")
		mustRun("kc --unset")
		if _, ok := s.Getenv("KUBECONFIG"); ok {
			t.Fatalf("KUBECONFIG is still set after kc --unset")
		}
		run("kubectl get pods", "", 0, argv("kubectl", "--context=dev", "get", "pods"), nil, nil)
		run("kubectl delete pod x", "", 0, argv("kubectl", "--context=dev", "delete", "pod", "x"), nil,
			[]string{"PRODUCTION", "blocked"})

		// A hand-set MW_KUBE_CLUSTER with KUBECONFIG on another file (a copy:
		// same contexts, other inode) injects nothing, and the copy is not
		// registered, so its delete is an unknown target and still confirms.
		h.WriteFile("kc/other.yaml", sharedKubeconfig("https://api.dev.example.test", "https://api.prod.example.test"))
		mustRun("export KUBECONFIG=" + h.Path("kc/other.yaml") + " MW_KUBE_CLUSTER=shared-dev")
		run("kubectl get pods", "", 0, argv("kubectl", "get", "pods"), nil, nil)
		run("kubectl delete pod x", "\n", 1, "", []string{"UNKNOWN TARGET", "cancelled"}, []string{"--context=dev"})
	})

	t.Run("real kubectl", func(t *testing.T) {
		requireRealKubectl(t)
		hs := newHitServer(t)
		h, _ := kubeSharedHome(t, hs.url("dev"), hs.url("prod"))
		s := Start(t, h, Bash, Interactive, StartOpts{ExtraEnv: []string{
			"PATH=/opt/mw/fixtures/real:/opt/mw/bin:/usr/local/bin:/usr/bin:/bin",
		}})
		if got := s.TypeOf("kubectl"); got != "function" {
			t.Fatalf("type of kubectl = %q, want function\ntranscript:\n%s", got, s.Transcript())
		}
		if r := s.Run("kc shared-dev"); r.RC != 0 {
			t.Fatalf("kc shared-dev rc = %d\ntranscript:\n%s", r.RC, s.Transcript())
		}
		for _, c := range []struct {
			cmdline, method, path string
		}{
			{"kubectl get --raw /healthz", http.MethodGet, "/dev/healthz"},
			{"kubectl delete pod x --wait=false", http.MethodDelete, "/dev/api/v1/namespaces/default/pods/x"},
			{"kubectl -n -- delete pod x --wait=false", http.MethodDelete, "/dev/api/v1/namespaces/--/pods/x"},
		} {
			hs.reset()
			mark := len(s.Transcript())
			if r := s.Run(c.cmdline); r.RC != 0 {
				t.Errorf("%s: rc = %d, want 0\ntranscript:\n%s", c.cmdline, r.RC, s.Transcript()[mark:])
			}
			got := hs.seen()
			if !sent(got, c.method, c.path) {
				t.Errorf("%s sent %v, want %s %s\ntranscript:\n%s", c.cmdline, got, c.method, c.path, s.Transcript()[mark:])
			}
			if tg := tags(got); !slices.Equal(tg, []string{"dev"}) {
				t.Errorf("%s contacted %q, want only dev\ntranscript:\n%s", c.cmdline, tg, s.Transcript()[mark:])
			}
			if strings.Contains(s.Transcript()[mark:], "PRODUCTION") {
				t.Errorf("%s met the PRODUCTION banner on shared-dev\ntranscript:\n%s", c.cmdline, s.Transcript()[mark:])
			}
		}

		if r := s.Run("kc shared-prod"); r.RC != 0 {
			t.Fatalf("kc shared-prod rc = %d\ntranscript:\n%s", r.RC, s.Transcript())
		}
		hs.reset()
		mark := len(s.Transcript())
		if r := s.RunKeys("kubectl delete pod x --wait=false", Key{WaitFor: confirmAsk, Send: "\n"}); r.RC != 1 {
			t.Errorf("cancelled delete on shared-prod rc = %d, want 1\ntranscript:\n%s", r.RC, s.Transcript()[mark:])
		}
		if got := hs.seen(); len(got) != 0 {
			t.Errorf("the cancelled delete still sent %v\ntranscript:\n%s", got, s.Transcript()[mark:])
		}
		hs.reset()
		mark = len(s.Transcript())
		if r := s.RunKeys("kubectl delete pod x --wait=false", Key{WaitFor: confirmAsk, Send: "shared-prod\n"}); r.RC != 0 {
			t.Errorf("confirmed delete on shared-prod rc = %d, want 0\ntranscript:\n%s", r.RC, s.Transcript()[mark:])
		}
		got := hs.seen()
		if !sent(got, http.MethodDelete, "/prod/api/v1/namespaces/default/pods/x") {
			t.Errorf("the confirmed delete sent %v, want DELETE /prod/api/v1/namespaces/default/pods/x", got)
		}
		if tg := tags(got); !slices.Equal(tg, []string{"prod"}) {
			t.Errorf("the confirmed delete contacted %q, want only prod", tg)
		}
	})
}
