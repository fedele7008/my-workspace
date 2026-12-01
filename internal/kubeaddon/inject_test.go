package kubeaddon

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// TestInjectContext: the flag goes in front, so it is before the first -- and
// no earlier flag can take it as a value; an argv that already has --context
// before -- comes back unchanged (never twice); the input is never modified.
func TestInjectContext(t *testing.T) {
	for _, c := range []struct {
		args, want []string
	}{
		{nil, []string{"--context=dev"}},
		{[]string{"get", "pods"}, []string{"--context=dev", "get", "pods"}},
		{[]string{"exec", "web", "--", "ls"}, []string{"--context=dev", "exec", "web", "--", "ls"}},
		{[]string{"-n", "--", "delete", "pod", "x"}, []string{"--context=dev", "-n", "--", "delete", "pod", "x"}},
		{[]string{"logs", "web", "-c"}, []string{"--context=dev", "logs", "web", "-c"}},
		{[]string{"exec", "web", "--", "kubectl", "--context=prod"}, []string{"--context=dev", "exec", "web", "--", "kubectl", "--context=prod"}},
		{[]string{"--context=prod", "get", "pods"}, []string{"--context=prod", "get", "pods"}},
		{[]string{"get", "pods", "--context", "prod"}, []string{"get", "pods", "--context", "prod"}},
		{[]string{"--context=dev", "get", "pods"}, []string{"--context=dev", "get", "pods"}},
	} {
		in := slices.Clone(c.args)
		got := injectContext(c.args, "dev")
		if !slices.Equal(got, c.want) {
			t.Errorf("injectContext(%q) = %q, want %q", c.args, got, c.want)
		}
		if !slices.Equal(c.args, in) {
			t.Errorf("injectContext modified its input: %q, was %q", c.args, in)
		}
		if again := injectContext(got, "dev"); !slices.Equal(again, got) {
			t.Errorf("injectContext twice on %q = %q, want it once", c.args, again)
		}
	}
}

// injectEnv is a contextToInject fixture: a temp HOME with kc/shared.yaml (two
// contexts) registered as shared-dev (pinned dev), shared-prod (pinned prod)
// and shared-plain (not pinned), a second file kc/other.yaml registered as
// other (pinned), and the terminal on shared-dev as kc leaves it.
type injectEnv struct {
	home, shared, other string
	reg                 Registry
	env                 map[string]string
	st                  State
}

func newInjectEnv(t *testing.T) *injectEnv {
	t.Helper()
	home := t.TempDir()
	e := &injectEnv{home: home, env: map[string]string{}, st: emptyState()}
	e.shared = filepath.Join(home, "kc", "shared.yaml")
	e.other = filepath.Join(home, "kc", "other.yaml")
	if err := os.MkdirAll(filepath.Dir(e.shared), 0o700); err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{e.shared, e.other} {
		if err := os.WriteFile(f, []byte("current-context: prod\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	e.reg = Registry{Schema: 1, Clusters: []Cluster{
		{Name: "shared-dev", Kubeconfig: e.shared, Context: "dev", Pinned: true},
		{Name: "shared-prod", Kubeconfig: e.shared, Context: "prod", Pinned: true},
		{Name: "shared-plain", Kubeconfig: e.shared, Context: "dev"},
		{Name: "other", Kubeconfig: e.other, Context: "o", Pinned: true},
	}}
	e.env["KUBECONFIG"] = e.shared
	e.env[envCluster] = "shared-dev"
	return e
}

func (e *injectEnv) inject(args ...string) (string, bool) {
	s := Scan(args)
	_, class := Classify(s)
	return contextToInject(e.reg, s, class, func(k string) string { return e.env[k] }, e.home, e.st)
}

// linkGlobal points ~/.kube/config at file, as a global switch does.
func (e *injectEnv) linkGlobal(t *testing.T, file string) {
	t.Helper()
	cfg := filepath.Join(e.home, ".kube", "config")
	if err := os.MkdirAll(filepath.Dir(cfg), 0o700); err != nil {
		t.Fatal(err)
	}
	_ = os.Remove(cfg)
	if err := os.Symlink(file, cfg); err != nil {
		t.Fatal(err)
	}
}

// TestContextToInject (D-23, T-05-58, T-05-59): every rule of when the
// wrapper adds the pinned context, and which one.
func TestContextToInject(t *testing.T) {
	type tc struct {
		name  string
		setup func(t *testing.T, e *injectEnv)
		args  []string
		want  string // "" for nothing added
	}
	none := func(*testing.T, *injectEnv) {}
	for _, c := range []tc{
		{"read-only verb on the pinned cluster", none, []string{"get", "pods"}, "dev"},
		{"write verb on the pinned cluster", none, []string{"delete", "pod", "x"}, "dev"},
		{"allowed verb", none, []string{"port-forward", "web", "8080"}, "dev"},
		{"exec with --", none, []string{"exec", "web", "--", "ls"}, "dev"},
		{"global flag before the verb", none, []string{"-n", "shop", "delete", "pod", "x"}, "dev"},
		{"pinned production cluster", func(_ *testing.T, e *injectEnv) { e.env[envCluster] = "shared-prod" },
			[]string{"delete", "pod", "x"}, "prod"},
		{"KUBECONFIG with an empty entry is one file",
			func(_ *testing.T, e *injectEnv) { e.env["KUBECONFIG"] = e.shared + string(os.PathListSeparator) },
			[]string{"get", "pods"}, "dev"},
		{"KUBECONFIG through a symlink", func(t *testing.T, e *injectEnv) {
			link := filepath.Join(e.home, "link.yaml")
			if err := os.Symlink(e.shared, link); err != nil {
				t.Fatal(err)
			}
			e.env["KUBECONFIG"] = link
		}, []string{"get", "pods"}, "dev"},

		{"user --context", none, []string{"--context", "prod", "delete", "pod", "x"}, ""},
		{"user --context after the verb", none, []string{"delete", "pod", "x", "--context=prod"}, ""},
		{"user --kubeconfig", none, []string{"--kubeconfig", "/tmp/x.yaml", "get", "pods"}, ""},
		{"user --server", none, []string{"--server", "https://elsewhere.example.test", "get", "pods"}, ""},
		{"user --cluster", none, []string{"delete", "pod", "x", "--cluster=prod"}, ""},
		{"target flag that may be a value", none, []string{"delete", "pod", "x", "-l", "--context=prod"}, ""},
		{"plugin word", none, []string{"ns", "dev"}, ""},
		{"unknown flag before the verb", none, []string{"--bogus", "delete", "pod", "x"}, ""},
		{"-- before the verb", none, []string{"--", "delete", "pod", "x"}, ""},
		{"bare kubectl", none, nil, ""},
		{"config set-context --current", none, []string{"config", "set-context", "--current", "--namespace=x"}, ""},
		{"config use-context", none, []string{"config", "use-context", "prod"}, ""},
		{"config view", none, []string{"config", "view"}, ""},
		{"kuberc set", none, []string{"kuberc", "set", "--section=defaults"}, ""},
		{"group word alone", none, []string{"auth"}, ""},
		{"__complete", none, []string{"__complete", "get", ""}, ""},
		{"-h", none, []string{"-h"}, ""},
		{"verb help", none, []string{"delete", "-h"}, ""},
		{"dry-run server", none, []string{"delete", "pod", "x", "--dry-run=server"}, ""},
		{"completion script", none, []string{"completion", "bash"}, ""},

		{"unpinned entry", func(_ *testing.T, e *injectEnv) { e.env[envCluster] = "shared-plain" },
			[]string{"get", "pods"}, ""},
		{"MW_KUBE_CLUSTER on an entry of another file",
			func(_ *testing.T, e *injectEnv) { e.env["KUBECONFIG"] = e.other },
			[]string{"delete", "pod", "x"}, ""},
		{"MW_KUBE_CLUSTER on a copy of the file", func(t *testing.T, e *injectEnv) {
			cp := filepath.Join(e.home, "copy.yaml")
			if err := os.WriteFile(cp, []byte("current-context: prod\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			e.env["KUBECONFIG"] = cp
		}, []string{"delete", "pod", "x"}, ""},
		{"MW_KUBE_CLUSTER names no entry", func(_ *testing.T, e *injectEnv) { e.env[envCluster] = "gone" },
			[]string{"get", "pods"}, ""},
		{"MW_KUBE_CLUSTER unset", func(_ *testing.T, e *injectEnv) { delete(e.env, envCluster) },
			[]string{"get", "pods"}, ""},
		{"KUBECONFIG list", func(_ *testing.T, e *injectEnv) {
			e.env["KUBECONFIG"] = strings.Join([]string{e.shared, e.other}, string(os.PathListSeparator))
		}, []string{"get", "pods"}, ""},
		{"KUBECONFIG of separators only",
			func(_ *testing.T, e *injectEnv) { e.env["KUBECONFIG"] = string(os.PathListSeparator) },
			[]string{"get", "pods"}, ""},
		{"KUBECONFIG file missing", func(_ *testing.T, e *injectEnv) {
			e.env["KUBECONFIG"] = filepath.Join(e.home, "missing.yaml")
		}, []string{"get", "pods"}, ""},

		{"global pinned entry", func(t *testing.T, e *injectEnv) {
			delete(e.env, "KUBECONFIG")
			delete(e.env, envCluster)
			e.linkGlobal(t, e.shared)
			e.st.Global = "shared-dev"
		}, []string{"delete", "pod", "x"}, "dev"},
		{"global ignores MW_KUBE_CLUSTER", func(t *testing.T, e *injectEnv) {
			delete(e.env, "KUBECONFIG")
			e.env[envCluster] = "shared-prod"
			e.linkGlobal(t, e.shared)
			e.st.Global = "shared-dev"
		}, []string{"get", "pods"}, "dev"},
		{"global entry no longer the link target", func(t *testing.T, e *injectEnv) {
			delete(e.env, "KUBECONFIG")
			delete(e.env, envCluster)
			e.linkGlobal(t, e.other)
			e.st.Global = "shared-dev"
		}, []string{"delete", "pod", "x"}, ""},
		{"global with no ~/.kube/config", func(_ *testing.T, e *injectEnv) {
			delete(e.env, "KUBECONFIG")
			e.st.Global = "shared-dev"
		}, []string{"get", "pods"}, ""},
		{"global unpinned entry", func(t *testing.T, e *injectEnv) {
			delete(e.env, "KUBECONFIG")
			e.linkGlobal(t, e.shared)
			e.st.Global = "shared-plain"
		}, []string{"get", "pods"}, ""},
		{"no global recorded", func(t *testing.T, e *injectEnv) {
			delete(e.env, "KUBECONFIG")
			e.linkGlobal(t, e.shared)
		}, []string{"get", "pods"}, ""},
		{"no HOME", func(t *testing.T, e *injectEnv) {
			delete(e.env, "KUBECONFIG")
			e.linkGlobal(t, e.shared)
			e.st.Global = "shared-dev"
			e.home = ""
		}, []string{"get", "pods"}, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := newInjectEnv(t)
			c.setup(t, e)
			got, ok := e.inject(c.args...)
			if ok != (c.want != "") || got != c.want {
				t.Errorf("contextToInject(%q) = %q, %v; want %q", c.args, got, ok, c.want)
			}
		})
	}
}

// TestGuardInjectionDecidesOnFinalArgv (T-05-58): a forged MW_KUBE_CLUSTER can
// only pick a context of the very file KUBECONFIG names, and the guard then
// resolves that argv: naming the non-production entry runs against its
// context (which is where kubectl really goes), naming it with KUBECONFIG on
// another file adds nothing and the production target still confirms.
func TestGuardInjectionDecidesOnFinalArgv(t *testing.T) {
	g, _ := sharedGuardEnv(t)
	other := filepath.Join(g.home, "kc", "other.yaml")
	data, err := os.ReadFile(g.kubeconfig)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(other, data, 0o600); err != nil {
		t.Fatal(err)
	}
	g.env["KUBECONFIG"] = other
	rec := stubKubectl(t)
	conf := stubTypedName(t, false, true)
	if rc := g.app().guard([]string{"delete", "pod", "x"}); rc != 1 {
		t.Errorf("rc = %d, want 1", rc)
	}
	wantNoExec(t, rec)
	if conf.calls != 1 || conf.want != "prod" || strings.Contains(conf.banner, "--context=") {
		t.Errorf("confirm %d time(s) for %q, banner:\n%s\nwant one confirm for context prod, nothing injected",
			conf.calls, conf.want, conf.banner)
	}

	// An unusable kube.yaml adds nothing and still blocks.
	g, _ = sharedGuardEnv(t)
	g.writeRegistry(t, "schema: 1\nclusters: [\n")
	rec = stubKubectl(t)
	stubTypedName(t, true, true)
	if rc := g.app().guard([]string{"delete", "pod", "x"}); rc != 1 {
		t.Errorf("broken kube.yaml: rc = %d, want 1", rc)
	}
	wantNoExec(t, rec)
	rec = stubKubectl(t)
	if rc := g.app().guard([]string{"get", "pods"}); rc != 0 {
		t.Errorf("broken kube.yaml get: rc = %d, want 0", rc)
	}
	wantArgv(t, rec, "get", "pods")
}
