package kubeaddon

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"my-workspace/pkg/addonsdk"
)

// kubectlRec records what the guard would have exec'd.
type kubectlRec struct {
	calls int
	path  string
	argv  []string
	env   []string
}

// stubKubectl replaces the PATH lookup and the exec, so no test touches the
// developer's PATH or replaces the test process.
func stubKubectl(t *testing.T) *kubectlRec {
	t.Helper()
	rec := &kubectlRec{}
	oldLook, oldExec := lookKubectl, execKubectl
	lookKubectl = func() (string, error) { return "/fake/bin/kubectl", nil }
	execKubectl = func(path string, argv, env []string) error {
		rec.calls++
		rec.path, rec.argv, rec.env = path, argv, env
		return nil
	}
	t.Cleanup(func() { lookKubectl, execKubectl = oldLook, oldExec })
	return rec
}

// confirmRec records the typed-name confirm the guard asked for.
type confirmRec struct {
	calls        int
	banner, want string
}

// stubTypedName answers every confirm with ok and haveTTY.
func stubTypedName(t *testing.T, ok, haveTTY bool) *confirmRec {
	t.Helper()
	rec := &confirmRec{}
	old := typedName
	typedName = func(banner, want string) (bool, bool) {
		rec.calls++
		rec.banner, rec.want = banner, want
		return ok, haveTTY
	}
	t.Cleanup(func() { typedName = old })
	return rec
}

// guardEnv is one guard fixture: a temp HOME, the prod-eu kubeconfig and a
// kube.yaml registering it (production key absent unless prodLine sets one).
type guardEnv struct {
	home, kubeconfig, registry string
	env                        map[string]string
	stderr                     bytes.Buffer
}

func newGuardEnv(t *testing.T, prodLine string) *guardEnv {
	t.Helper()
	home := t.TempDir()
	g := &guardEnv{home: home, env: map[string]string{}}
	g.kubeconfig = filepath.Join(home, "kc", "prod-eu.yaml")
	if err := os.MkdirAll(filepath.Dir(g.kubeconfig), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(g.kubeconfig, []byte(`current-context: prod-eu
contexts:
- name: prod-eu
  context:
    cluster: prod-eu
- name: other
  context:
    cluster: prod-eu
clusters:
- name: prod-eu
  cluster:
    server: https://api.prod-eu.example.test
`), 0o600); err != nil {
		t.Fatal(err)
	}
	g.registry = filepath.Join(home, "kube.yaml")
	g.writeRegistry(t, "schema: 1\nclusters:\n- name: prod-eu\n  kubeconfig: "+g.kubeconfig+"\n  context: prod-eu\n  server: https://api.prod-eu.example.test\n"+prodLine)
	g.env["KUBECONFIG"] = g.kubeconfig
	return g
}

func (g *guardEnv) writeRegistry(t *testing.T, body string) {
	t.Helper()
	if err := os.WriteFile(g.registry, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

func (g *guardEnv) app() *App {
	return &App{
		Ctx:    addonsdk.Context{AddonConfig: g.registry, CommandID: "kubectl"},
		Stdout: &bytes.Buffer{}, Stderr: &g.stderr,
		Home: g.home, Getenv: func(k string) string { return g.env[k] },
	}
}

func wantArgv(t *testing.T, rec *kubectlRec, args ...string) {
	t.Helper()
	if rec.calls != 1 {
		t.Fatalf("kubectl exec'd %d time(s), want 1", rec.calls)
	}
	want := append([]string{"kubectl"}, args...)
	if strings.Join(rec.argv, "\x00") != strings.Join(want, "\x00") {
		t.Errorf("exec'd argv %q, want %q", rec.argv, want)
	}
	if rec.path != "/fake/bin/kubectl" {
		t.Errorf("exec'd %q, want the PATH kubectl", rec.path)
	}
}

func wantNoExec(t *testing.T, rec *kubectlRec) {
	t.Helper()
	if rec.calls != 0 {
		t.Errorf("kubectl exec'd as %q, want never", rec.argv)
	}
}

// TestGuardReadOnly (D-10, Pitfall 1): a read-only verb runs kubectl at once
// without looking at the environment or any kubeconfig: here the registry is a
// directory (unreadable as a file, for root too), so no policy can tighten the
// verb, and asking for KUBECONFIG fails the test.
func TestGuardReadOnly(t *testing.T) {
	for _, args := range [][]string{
		{"get", "pods"}, {"describe", "pod", "x"}, {"logs", "-f", "web"}, {},
		{"rollout", "status", "deployment/web"}, {"auth", "can-i", "delete", "pods"},
		{"config", "view"}, {"__complete", "get", ""}, {"--help"}, {"version"},
	} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			g := newGuardEnv(t, "")
			g.registry = t.TempDir()
			a := g.app()
			a.Getenv = func(k string) string {
				t.Errorf("a read-only verb read $%s", k)
				return ""
			}
			rec := stubKubectl(t)
			conf := stubTypedName(t, false, false)
			if rc := a.guard(args); rc != 0 {
				t.Errorf("rc = %d, want 0\nstderr: %s", rc, g.stderr.String())
			}
			wantArgv(t, rec, args...)
			if conf.calls != 0 {
				t.Errorf("a read-only verb asked for confirmation")
			}
		})
	}
}

// TestGuardConfirm (KUBE-01, D-09, D-13): a confirm verb on a registered cluster
// with no production key asks for the typed cluster name with the banner, and
// runs kubectl with the arguments unchanged only when the answer is ok.
func TestGuardConfirm(t *testing.T) {
	args := []string{"delete", "deployment", "web", "-n", "shop"}
	t.Run("cancelled", func(t *testing.T) {
		g := newGuardEnv(t, "")
		rec := stubKubectl(t)
		conf := stubTypedName(t, false, true)
		if rc := g.app().guard(args); rc != 1 {
			t.Errorf("rc = %d, want 1", rc)
		}
		wantNoExec(t, rec)
		if conf.calls != 1 || conf.want != "prod-eu" {
			t.Errorf("confirm asked %d time(s) for %q, want once for prod-eu", conf.calls, conf.want)
		}
		for _, want := range []string{"\x1b[1;31mPRODUCTION\x1b[0m", "prod-eu", "(https://api.prod-eu.example.test)",
			"kubectl delete deployment web -n shop", "Type the cluster name to run it, or press Enter to cancel:"} {
			if !strings.Contains(conf.banner, want) {
				t.Errorf("banner lacks %q:\n%s", want, conf.banner)
			}
		}
		if !strings.Contains(g.stderr.String(), "kubectl: cancelled") {
			t.Errorf("stderr = %q, want the cancel line", g.stderr.String())
		}
	})
	t.Run("confirmed", func(t *testing.T) {
		g := newGuardEnv(t, "  production: true\n")
		rec := stubKubectl(t)
		stubTypedName(t, true, true)
		if rc := g.app().guard(args); rc != 0 {
			t.Errorf("rc = %d, want 0\nstderr: %s", rc, g.stderr.String())
		}
		wantArgv(t, rec, args...)
	})
	t.Run("no terminal", func(t *testing.T) {
		g := newGuardEnv(t, "")
		rec := stubKubectl(t)
		stubTypedName(t, false, false)
		if rc := g.app().guard(args); rc != 1 {
			t.Errorf("rc = %d, want 1", rc)
		}
		wantNoExec(t, rec)
		if !strings.Contains(g.stderr.String(), "blocked: no terminal to confirm on") {
			t.Errorf("stderr = %q", g.stderr.String())
		}
	})
	t.Run("NO_COLOR and hostile words", func(t *testing.T) {
		g := newGuardEnv(t, "")
		g.env["NO_COLOR"] = "1"
		stubKubectl(t)
		conf := stubTypedName(t, false, true)
		g.app().guard([]string{"delete", "pod", "a\x1b[2Jb", "two words"})
		if strings.Contains(conf.banner, "\x1b") {
			t.Errorf("banner has an escape with NO_COLOR set or from an argument:\n%q", conf.banner)
		}
		// An argument with a terminal control cannot be shown as kubectl gets it,
		// so it is marked as such (never a cleaned look-alike); the rest is
		// quoted as one word each.
		if !strings.Contains(conf.banner, "kubectl delete pod <name with unprintable characters> 'two words'") {
			t.Errorf("banner does not show the cleaned command:\n%q", conf.banner)
		}
	})
	t.Run("not production", func(t *testing.T) {
		g := newGuardEnv(t, "  production: false\n")
		rec := stubKubectl(t)
		conf := stubTypedName(t, false, false)
		if rc := g.app().guard(args); rc != 0 {
			t.Errorf("rc = %d, want 0", rc)
		}
		wantArgv(t, rec, args...)
		if conf.calls != 0 {
			t.Error("a non-production cluster asked for confirmation")
		}
	})
	t.Run("unknown verb", func(t *testing.T) {
		g := newGuardEnv(t, "")
		rec := stubKubectl(t)
		conf := stubTypedName(t, false, true)
		for _, a := range [][]string{{"frobnicate"}, {"-n", "shop", "delete", "pod", "x"}, {"rollout", "restart", "x"}} {
			conf.calls = 0
			if rc := g.app().guard(a); rc != 1 || conf.calls != 1 {
				t.Errorf("%q: rc = %d, confirms = %d; want 1 and one confirm", a, rc, conf.calls)
			}
		}
		wantNoExec(t, rec)
	})
	t.Run("allowed verb", func(t *testing.T) {
		g := newGuardEnv(t, "")
		rec := stubKubectl(t)
		conf := stubTypedName(t, false, true)
		if rc := g.app().guard([]string{"port-forward", "svc/web", "8080:80"}); rc != 0 || conf.calls != 0 {
			t.Errorf("port-forward: rc = %d, confirms = %d; want 0 and none", rc, conf.calls)
		}
		wantArgv(t, rec, "port-forward", "svc/web", "8080:80")
	})
	t.Run("policy overrides", func(t *testing.T) {
		g := newGuardEnv(t, "")
		g.writeRegistry(t, "schema: 1\npolicy:\n  scale: allow\nclusters:\n- name: prod-eu\n  kubeconfig: "+g.kubeconfig+"\n  context: prod-eu\n  policy:\n    delete: block\n")
		rec := stubKubectl(t)
		conf := stubTypedName(t, true, true)
		if rc := g.app().guard(args); rc != 1 || conf.calls != 0 {
			t.Errorf("blocked delete: rc = %d, confirms = %d; want 1 and none", rc, conf.calls)
		}
		wantNoExec(t, rec)
		if !strings.Contains(g.stderr.String(), "blocked: delete is blocked on prod-eu by policy") {
			t.Errorf("stderr = %q", g.stderr.String())
		}
		if rc := g.app().guard([]string{"scale", "deploy/web", "--replicas=2"}); rc != 0 || conf.calls != 0 {
			t.Errorf("allowed scale: rc = %d, confirms = %d; want 0 and none", rc, conf.calls)
		}
	})
	t.Run("kubectl not on PATH", func(t *testing.T) {
		g := newGuardEnv(t, "  production: false\n")
		rec := stubKubectl(t)
		lookKubectl = func() (string, error) { return "", errors.New("not found") }
		if rc := g.app().guard(args); rc != 127 {
			t.Errorf("rc = %d, want 127", rc)
		}
		wantNoExec(t, rec)
	})
}

// TestGuardUnknownTarget (KUBE-04, D-22, T-05-02, T-05-26): the guard
// resolves the target like kubectl. A target that cannot be identified at all
// (no context name to type) is blocked without asking; an unknown target with a
// context name asks for that name under the UNKNOWN TARGET banner; and a flag
// that picks a registered (file, context) pair is that registered cluster.
func TestGuardUnknownTarget(t *testing.T) {
	args := []string{"delete", "pod", "x"}
	type setup func(t *testing.T, g *guardEnv) []string
	for _, c := range []struct {
		name  string
		setup setup
	}{
		{"registry unreadable", func(t *testing.T, g *guardEnv) []string { g.registry = t.TempDir(); return args }},
		{"registry bad schema", func(t *testing.T, g *guardEnv) []string { g.writeRegistry(t, "schema: 9\n"); return args }},
		{"kubeconfig missing", func(t *testing.T, g *guardEnv) []string {
			g.env["KUBECONFIG"] = filepath.Join(g.home, "nope.yaml")
			return args
		}},
		{"default kubeconfig absent", func(t *testing.T, g *guardEnv) []string { delete(g.env, "KUBECONFIG"); return args }},
		{"--kubeconfig missing", func(t *testing.T, g *guardEnv) []string {
			return append(args, "--kubeconfig", filepath.Join(g.home, "nope.yaml"))
		}},
		{"ambiguous --context", func(t *testing.T, g *guardEnv) []string { return append(args, "-l", "--context=prod-eu") }},
	} {
		t.Run("blocked/"+c.name, func(t *testing.T) {
			g := newGuardEnv(t, "  production: false\n")
			a := c.setup(t, g)
			rec := stubKubectl(t)
			conf := stubTypedName(t, true, true)
			if rc := g.app().guard(a); rc != 1 {
				t.Errorf("rc = %d, want 1\nstderr: %s", rc, g.stderr.String())
			}
			wantNoExec(t, rec)
			if conf.calls != 0 {
				t.Error("a target with no context name to type asked for confirmation")
			}
			if !strings.Contains(g.stderr.String(), "blocked: the target cannot be identified") {
				t.Errorf("stderr = %q", g.stderr.String())
			}
			wantFits(t, g.stderr.String())
		})
	}
	for _, c := range []struct {
		name, ctx string
		setup     setup
	}{
		{"not registered", "prod-eu", func(t *testing.T, g *guardEnv) []string { g.writeRegistry(t, "schema: 1\nclusters: []\n"); return args }},
		{"other context", "prod-eu", func(t *testing.T, g *guardEnv) []string {
			g.writeRegistry(t, "schema: 1\nclusters:\n- name: prod-eu\n  kubeconfig: "+g.kubeconfig+"\n  context: other\n  production: false\n")
			return args
		}},
		{"several files", "prod-eu", func(t *testing.T, g *guardEnv) []string {
			// Two entries (kubectl de-duplicates a repeated one, A-IN-06).
			g.env["KUBECONFIG"] = g.kubeconfig + string(os.PathListSeparator) + filepath.Join(g.home, "kc", "missing.yaml")
			return args
		}},
		{"--context unregistered", "other", func(t *testing.T, g *guardEnv) []string { return append(args, "--context", "other") }},
		{"-s", "prod-eu", func(t *testing.T, g *guardEnv) []string { return append(args, "-shttps://x.example.test") }},
		{"--context not defined", "nope", func(t *testing.T, g *guardEnv) []string { return append(args, "--context=nope") }},
		{"--cluster", "prod-eu", func(t *testing.T, g *guardEnv) []string { return append(args, "--cluster=prod-eu") }},
	} {
		t.Run("confirm/"+c.name, func(t *testing.T) {
			g := newGuardEnv(t, "  production: false\n")
			a := c.setup(t, g)
			rec := stubKubectl(t)
			conf := stubTypedName(t, false, true)
			if rc := g.app().guard(a); rc != 1 {
				t.Errorf("rc = %d, want 1 (cancelled)\nstderr: %s", rc, g.stderr.String())
			}
			wantNoExec(t, rec)
			if conf.calls != 1 || conf.want != c.ctx {
				t.Fatalf("confirm asked %d time(s) for %q, want once for %q", conf.calls, conf.want, c.ctx)
			}
			for _, want := range []string{"UNKNOWN TARGET (treated as production)", "context " + c.ctx,
				"Type the context name to run it, or press Enter to cancel:"} {
				if !strings.Contains(conf.banner, want) {
					t.Errorf("banner lacks %q:\n%s", want, conf.banner)
				}
			}
			if strings.Contains(conf.banner, "PRODUCTION  ") {
				t.Errorf("an unknown target shows the registered banner:\n%s", conf.banner)
			}
			wantFits(t, g.stderr.String())
		})
	}
	t.Run("confirmed unknown runs kubectl unchanged", func(t *testing.T) {
		g := newGuardEnv(t, "  production: false\n")
		g.env["KUBECONFIG"] = g.kubeconfig + string(os.PathListSeparator) + g.kubeconfig
		rec := stubKubectl(t)
		stubTypedName(t, true, true)
		if rc := g.app().guard(args); rc != 0 {
			t.Errorf("rc = %d, want 0\nstderr: %s", rc, g.stderr.String())
		}
		wantArgv(t, rec, args...)
	})
	for _, c := range []struct {
		name  string
		setup setup
	}{
		{"--context registered", func(t *testing.T, g *guardEnv) []string { return append(args, "--context", "prod-eu") }},
		{"--kubeconfig registered", func(t *testing.T, g *guardEnv) []string {
			g.env["KUBECONFIG"] = filepath.Join(g.home, "nope.yaml")
			return append(args, "--kubeconfig="+g.kubeconfig)
		}},
		{"--context and --kubeconfig", func(t *testing.T, g *guardEnv) []string {
			delete(g.env, "KUBECONFIG")
			return append(args, "--context=prod-eu", "--kubeconfig", g.kubeconfig)
		}},
		{"default kubeconfig is a symlink to it", func(t *testing.T, g *guardEnv) []string {
			delete(g.env, "KUBECONFIG")
			if err := os.MkdirAll(filepath.Join(g.home, ".kube"), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(g.kubeconfig, filepath.Join(g.home, ".kube", "config")); err != nil {
				t.Fatal(err)
			}
			return args
		}},
	} {
		t.Run("registered/"+c.name, func(t *testing.T) {
			g := newGuardEnv(t, "  production: false\n")
			a := c.setup(t, g)
			rec := stubKubectl(t)
			conf := stubTypedName(t, false, true)
			if rc := g.app().guard(a); rc != 0 {
				t.Errorf("rc = %d, want 0\nstderr: %s", rc, g.stderr.String())
			}
			wantArgv(t, rec, a...)
			if conf.calls != 0 {
				t.Error("a registered non-production target asked for confirmation")
			}
		})
	}
	t.Run("after --", func(t *testing.T) {
		g := newGuardEnv(t, "  production: false\n")
		rec := stubKubectl(t)
		if rc := g.app().guard([]string{"exec", "web", "--", "sh", "--context", "x"}); rc != 0 {
			t.Errorf("rc = %d, want 0: flags after -- belong to the remote command\nstderr: %s", rc, g.stderr.String())
		}
		wantArgv(t, rec, "exec", "web", "--", "sh", "--context", "x")
	})
}

// TestGuardPanic (T-05-02): a panic anywhere before the exec ends in status 1
// and kubectl never runs.
func TestGuardPanic(t *testing.T) {
	for _, phase := range []string{"start", "resolved", "confirmed"} {
		t.Run(phase, func(t *testing.T) {
			g := newGuardEnv(t, "")
			rec := stubKubectl(t)
			stubTypedName(t, true, true)
			old := guardFault
			guardFault = func(p string) {
				if p == phase {
					panic("injected fault at " + p)
				}
			}
			t.Cleanup(func() { guardFault = old })
			if rc := g.app().guard([]string{"delete", "pod", "x"}); rc != 1 {
				t.Errorf("rc = %d, want 1", rc)
			}
			wantNoExec(t, rec)
			if !strings.Contains(g.stderr.String(), "internal error; refusing to run kubectl") {
				t.Errorf("stderr = %q", g.stderr.String())
			}
		})
	}
}

// TestGuardRunRefusesSetup (WRAP-04): when the add-on's own setup fails, the
// kubectl command refuses instead of running kubectl unguarded.
func TestGuardRunRefusesSetup(t *testing.T) {
	rec := stubKubectl(t)
	t.Setenv("HOME", "relative/home")
	var out, errb bytes.Buffer
	if rc := run(addonsdk.Context{AddonConfig: "/x/kube.yaml"}, "kubectl", []string{"get", "pods"}, &out, &errb); rc != 1 {
		t.Errorf("rc = %d, want 1", rc)
	}
	wantNoExec(t, rec)
	if !strings.Contains(errb.String(), "refusing to run kubectl") {
		t.Errorf("stderr = %q", errb.String())
	}
}

// wantFits fails the test for any stderr line over 80 columns.
func wantFits(t *testing.T, stderr string) {
	t.Helper()
	for _, line := range strings.Split(strings.TrimRight(stderr, "\n"), "\n") {
		if len([]rune(line)) > 80 {
			t.Errorf("stderr line is %d columns, want at most 80: %q", len([]rune(line)), line)
		}
	}
}

// TestGuardRefusalSetup (WRAP-04): every way newApp can fail for the kubectl id
// refuses with 1 and never runs kubectl.
func TestGuardRefusalSetup(t *testing.T) {
	for _, c := range []struct {
		name string
		home string
		ctx  addonsdk.Context
	}{
		{"HOME unset", "", addonsdk.Context{AddonConfig: "/x/kube.yaml"}},
		{"HOME relative", "relative/home", addonsdk.Context{AddonConfig: "/x/kube.yaml"}},
		{"MW_ADDON_CONFIG unset", "/home/nobody", addonsdk.Context{}},
	} {
		t.Run(c.name, func(t *testing.T) {
			rec := stubKubectl(t)
			t.Setenv("HOME", c.home)
			var out, errb bytes.Buffer
			if rc := run(c.ctx, "kubectl", []string{"delete", "pod", "x"}, &out, &errb); rc != 1 {
				t.Errorf("rc = %d, want 1", rc)
			}
			wantNoExec(t, rec)
			if !strings.Contains(errb.String(), "refusing to run kubectl") {
				t.Errorf("stderr = %q", errb.String())
			}
			wantFits(t, errb.String())
		})
	}
}

// TestGuardRegistryUnusable (T-05-02, fail safe): a kube.yaml that cannot be read
// or does not validate turns every target unknown, whatever the registry says
// about it. A confirm verb is then blocked with a warning that names kube.yaml,
// without asking, and a read-only verb still runs.
func TestGuardRegistryUnusable(t *testing.T) {
	for _, c := range []struct {
		name  string
		setup func(t *testing.T, g *guardEnv)
	}{
		{"unreadable", func(t *testing.T, g *guardEnv) { g.registry = t.TempDir() }},
		{"bad schema", func(t *testing.T, g *guardEnv) { g.writeRegistry(t, "schema: 9\n") }},
		{"not yaml", func(t *testing.T, g *guardEnv) { g.writeRegistry(t, "clusters: [this is: not: valid\n") }},
		{"bad entry", func(t *testing.T, g *guardEnv) {
			g.writeRegistry(t, "schema: 1\nclusters:\n- name: prod-eu\n  kubeconfig: relative.yaml\n  context: prod-eu\n  production: false\n")
		}},
	} {
		for _, prodLine := range []string{"", "  production: false\n"} {
			t.Run(c.name+"/"+strings.TrimSpace(prodLine), func(t *testing.T) {
				g := newGuardEnv(t, prodLine)
				c.setup(t, g)
				rec := stubKubectl(t)
				conf := stubTypedName(t, true, true)
				if rc := g.app().guard([]string{"delete", "pod", "x"}); rc != 1 {
					t.Errorf("delete rc = %d, want 1\nstderr: %s", rc, g.stderr.String())
				}
				wantNoExec(t, rec)
				if conf.calls != 0 {
					t.Error("a target behind an unusable kube.yaml asked for the cluster name; it is unknown")
				}
				for _, want := range []string{"kube.yaml", "blocked"} {
					if !strings.Contains(g.stderr.String(), want) {
						t.Errorf("stderr lacks %q:\n%s", want, g.stderr.String())
					}
				}
				wantFits(t, g.stderr.String())

				g.stderr.Reset()
				if rc := g.app().guard([]string{"get", "pods"}); rc != 0 {
					t.Errorf("get pods rc = %d, want 0\nstderr: %s", rc, g.stderr.String())
				}
				wantArgv(t, rec, "get", "pods")
			})
		}
	}
}

// TestGuardExecFailures: kubectl missing from PATH returns 127 and says so; an
// exec that fails returns 126 with the error. Both on a read-only verb and on
// a confirmed production delete.
func TestGuardExecFailures(t *testing.T) {
	for _, args := range [][]string{{"get", "pods"}, {"delete", "pod", "x"}} {
		t.Run(args[0]+"/not on PATH", func(t *testing.T) {
			g := newGuardEnv(t, "")
			stubTypedName(t, true, true)
			rec := stubKubectl(t)
			lookKubectl = func() (string, error) { return "", errors.New("executable file not found in $PATH") }
			if rc := g.app().guard(args); rc != 127 {
				t.Errorf("rc = %d, want 127", rc)
			}
			wantNoExec(t, rec)
			if !strings.Contains(g.stderr.String(), "kubectl not found on PATH") {
				t.Errorf("stderr = %q", g.stderr.String())
			}
			wantFits(t, g.stderr.String())
		})
		t.Run(args[0]+"/exec fails", func(t *testing.T) {
			g := newGuardEnv(t, "")
			stubTypedName(t, true, true)
			rec := stubKubectl(t)
			execKubectl = func(path string, argv, env []string) error {
				rec.calls++
				return errors.New("permission denied")
			}
			if rc := g.app().guard(args); rc != 126 {
				t.Errorf("rc = %d, want 126", rc)
			}
			if rec.calls != 1 {
				t.Errorf("exec attempted %d time(s), want exactly 1", rec.calls)
			}
			if !strings.Contains(g.stderr.String(), "cannot run kubectl: permission denied") {
				t.Errorf("stderr = %q", g.stderr.String())
			}
			wantFits(t, g.stderr.String())
		})
	}
}

// TestGuardPanicBeforeExec (T-05-02): a panic right before the exec, after
// every decision allowed it, still ends in 1 with nothing exec'd.
func TestGuardPanicBeforeExec(t *testing.T) {
	for _, args := range [][]string{{"get", "pods"}, {"delete", "pod", "x"}} {
		t.Run(args[0], func(t *testing.T) {
			g := newGuardEnv(t, "")
			rec := stubKubectl(t)
			stubTypedName(t, true, true)
			old := guardFault
			guardFault = func(p string) {
				if p == "before" {
					panic("injected fault before the exec")
				}
			}
			t.Cleanup(func() { guardFault = old })
			if rc := g.app().guard(args); rc != 1 {
				t.Errorf("rc = %d, want 1", rc)
			}
			wantNoExec(t, rec)
			if !strings.Contains(g.stderr.String(), "internal error; refusing to run kubectl") {
				t.Errorf("stderr = %q", g.stderr.String())
			}
		})
	}
}

// TestGuardScanned (KUBE-05, D-30): the guard reads the verb the way kubectl
// does. A delete behind a global flag reaches the typed-name confirm on a
// production cluster, and a read-only verb followed by its own flags runs at
// once without reading the environment (no kube.yaml: nothing tightens it).
func TestGuardScanned(t *testing.T) {
	t.Run("delete behind -n", func(t *testing.T) {
		g := newGuardEnv(t, "  production: true\n")
		rec := stubKubectl(t)
		conf := stubTypedName(t, false, true)
		if rc := g.app().guard([]string{"-n", "x", "delete", "pod", "y"}); rc != 1 {
			t.Errorf("rc = %d, want 1 (cancelled)\nstderr: %s", rc, g.stderr.String())
		}
		wantNoExec(t, rec)
		if conf.calls != 1 || conf.want != "prod-eu" {
			t.Errorf("confirm asked %d time(s) for %q, want once for prod-eu", conf.calls, conf.want)
		}
	})
	t.Run("get with its own flags", func(t *testing.T) {
		args := []string{"get", "pods", "-o", "wide", "--chunk-size", "5"}
		g := newGuardEnv(t, "")
		g.registry = filepath.Join(t.TempDir(), "kube.yaml")
		a := g.app()
		a.Getenv = func(k string) string {
			t.Errorf("a read-only verb read $%s", k)
			return ""
		}
		rec := stubKubectl(t)
		conf := stubTypedName(t, false, false)
		if rc := a.guard(args); rc != 0 {
			t.Errorf("rc = %d, want 0\nstderr: %s", rc, g.stderr.String())
		}
		wantArgv(t, rec, args...)
		if conf.calls != 0 || g.stderr.Len() != 0 {
			t.Errorf("confirms = %d, stderr = %q; want none", conf.calls, g.stderr.String())
		}
	})
	t.Run("ambiguous target flag", func(t *testing.T) {
		g := newGuardEnv(t, "  production: false\n")
		rec := stubKubectl(t)
		conf := stubTypedName(t, true, true)
		if rc := g.app().guard([]string{"delete", "pod", "-l", "--context=prod-eu"}); rc != 1 || conf.calls != 0 {
			t.Errorf("rc = %d, confirms = %d; want 1 and none (unknown target)", rc, conf.calls)
		}
		wantNoExec(t, rec)
		wantFits(t, g.stderr.String())
	})
}

// unknownEnv is a guard fixture whose KUBECONFIG is an unregistered file with
// current-context ctx and server srv (a non-production entry for prod-eu stays
// registered).
func unknownEnv(t *testing.T, ctx, srv string) *guardEnv {
	t.Helper()
	g := newGuardEnv(t, "  production: false\n")
	f := filepath.Join(g.home, "kc", "other.yaml")
	body := "current-context: " + ctx + "\ncontexts:\n- name: " + ctx + "\n  context:\n    cluster: c\nclusters:\n- name: c\n  cluster:\n    server: " + srv + "\n"
	if err := os.WriteFile(f, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	g.env["KUBECONFIG"] = f
	return g
}

// TestGuardUnknownConfirm (D-22, D-29, T-05-27, T-05-28): the typed-context
// confirm for an unknown target. The banner names the context and the server
// (cleaned, without URL credentials); a context that cannot be typed safely
// blocks without asking; a retargeting or unreadable kuberc turns a
// registered non-production target into an unknown one with nothing to
// confirm, since kubectl may use another context than the file names
// (A-WR-07): it is blocked; and the guard never switches the user's kuberc
// off for the kubectl it runs.
func TestGuardUnknownConfirm(t *testing.T) {
	args := []string{"delete", "pod", "x"}
	t.Run("banner", func(t *testing.T) {
		g := unknownEnv(t, "arn:aws:eks:eu-west-1:000000000000:cluster/shop", "https://admin:fake-pass-for-tests@api.other.example.test:6443/k")
		g.env["NO_COLOR"] = "1"
		rec := stubKubectl(t)
		conf := stubTypedName(t, false, true)
		if rc := g.app().guard(args); rc != 1 {
			t.Errorf("rc = %d, want 1\nstderr: %s", rc, g.stderr.String())
		}
		wantNoExec(t, rec)
		if conf.calls != 1 || conf.want != "arn:aws:eks:eu-west-1:000000000000:cluster/shop" {
			t.Fatalf("confirm asked %d time(s) for %q", conf.calls, conf.want)
		}
		for _, want := range []string{"UNKNOWN TARGET (treated as production)", "the cluster is not in the kube registry",
			"context arn:aws:eks:eu-west-1:000000000000:cluster/shop", "server  https://api.other.example.test:6443/k",
			"kubectl delete pod x", "Type the context name to run it, or press Enter to cancel:"} {
			if !strings.Contains(conf.banner, want) {
				t.Errorf("banner lacks %q:\n%s", want, conf.banner)
			}
		}
		if strings.Contains(conf.banner, "fake-pass") || strings.Contains(conf.banner, "admin@") {
			t.Errorf("banner shows the URL credentials:\n%s", conf.banner)
		}
		if strings.Contains(conf.banner, "\x1b") {
			t.Errorf("banner has an escape with NO_COLOR set:\n%q", conf.banner)
		}
	})
	t.Run("red unless NO_COLOR", func(t *testing.T) {
		g := unknownEnv(t, "ctx-o", "https://o.example.test")
		stubKubectl(t)
		conf := stubTypedName(t, false, true)
		g.app().guard(args)
		if !strings.Contains(conf.banner, "\x1b[1;31mUNKNOWN TARGET (treated as production)\x1b[0m") {
			t.Errorf("banner:\n%q", conf.banner)
		}
	})
	t.Run("hostile server is cleaned", func(t *testing.T) {
		g := unknownEnv(t, "ctx-o", "\"https://o.example.test/\\e[2J\"")
		stubKubectl(t)
		conf := stubTypedName(t, false, true)
		g.app().guard(args)
		if conf.calls != 1 || strings.Count(conf.banner, "\x1b") != 2 {
			t.Errorf("confirms %d; banner:\n%q", conf.calls, conf.banner)
		}
	})
	for name, ctx := range map[string]string{
		"space":             "\"has space\"",
		"control character": "\"ctx\\a\"",
		"escape":            "\"ctx\\e[2J\"",
		"leading dash":      "\"-ctx\"",
		"non-ASCII":         "\"ctx\u00e9\"",
	} {
		t.Run("not typable/"+name, func(t *testing.T) {
			g := unknownEnv(t, ctx, "https://o.example.test")
			rec := stubKubectl(t)
			conf := stubTypedName(t, true, true)
			if rc := g.app().guard(args); rc != 1 {
				t.Errorf("rc = %d, want 1\nstderr: %s", rc, g.stderr.String())
			}
			wantNoExec(t, rec)
			if conf.calls != 0 {
				t.Errorf("asked to type %q", conf.want)
			}
			if !strings.Contains(g.stderr.String(), "blocked: the target cannot be identified") {
				t.Errorf("stderr = %q", g.stderr.String())
			}
			if strings.Contains(g.stderr.String(), "\x1b") || strings.Contains(g.stderr.String(), "\a") {
				t.Errorf("stderr carries a control character: %q", g.stderr.String())
			}
			wantFits(t, g.stderr.String())
		})
	}
	t.Run("unresolvable without a context", func(t *testing.T) {
		g := newGuardEnv(t, "  production: false\n")
		g.env["KUBECONFIG"] = filepath.Join(g.home, "missing.yaml")
		rec := stubKubectl(t)
		conf := stubTypedName(t, true, true)
		if rc := g.app().guard(args); rc != 1 {
			t.Errorf("rc = %d, want 1", rc)
		}
		wantNoExec(t, rec)
		if conf.calls != 0 {
			t.Error("typedName was asked with no context to type")
		}
		for _, want := range []string{"kubectl: blocked: the target cannot be identified", "kubectl: no kubeconfig file exists",
			"kubectl: an unknown target counts as production"} {
			if !strings.Contains(g.stderr.String(), want) {
				t.Errorf("stderr lacks %q:\n%s", want, g.stderr.String())
			}
		}
		wantFits(t, g.stderr.String())
	})
	writeKuberc := func(t *testing.T, g *guardEnv, path, body string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	t.Run("retargeting kuberc on a registered cluster", func(t *testing.T) {
		g := newGuardEnv(t, "  production: false\n")
		writeKuberc(t, g, filepath.Join(g.home, ".kube", "kuberc"), kubercRetargeting)
		rec := stubKubectl(t)
		conf := stubTypedName(t, true, true)
		if rc := g.app().guard(args); rc != 1 {
			t.Errorf("rc = %d, want 1 (blocked)\nstderr: %s", rc, g.stderr.String())
		}
		wantNoExec(t, rec)
		if conf.calls != 0 {
			t.Fatalf("confirm asked for %q; a kuberc retarget has no context to confirm", conf.want)
		}
		for _, want := range []string{"blocked: the target cannot be identified", "a kuberc default may change the target"} {
			if !strings.Contains(g.stderr.String(), want) {
				t.Errorf("stderr lacks %q:\n%s", want, g.stderr.String())
			}
		}
		wantFits(t, g.stderr.String())
	})
	t.Run("unreadable kuberc on a registered cluster", func(t *testing.T) {
		g := newGuardEnv(t, "  production: false\n")
		writeKuberc(t, g, filepath.Join(g.home, ".kube", "kuberc"), "defaults: [bad: yaml: here\n")
		rec := stubKubectl(t)
		conf := stubTypedName(t, true, true)
		if rc := g.app().guard(args); rc != 1 {
			t.Errorf("rc = %d, want 1 (blocked)", rc)
		}
		wantNoExec(t, rec)
		if conf.calls != 0 || !strings.Contains(g.stderr.String(), "kuberc") {
			t.Errorf("confirms %d, stderr:\n%s", conf.calls, g.stderr.String())
		}
	})
	for name, setup := range map[string]func(t *testing.T, g *guardEnv) []string{
		"clean kuberc": func(t *testing.T, g *guardEnv) []string {
			writeKuberc(t, g, filepath.Join(g.home, ".kube", "kuberc"), kubercClean)
			return args
		},
		"--kuberc to a clean file": func(t *testing.T, g *guardEnv) []string {
			p := filepath.Join(g.home, "k", "clean")
			writeKuberc(t, g, p, kubercClean)
			writeKuberc(t, g, filepath.Join(g.home, ".kube", "kuberc"), kubercRetargeting)
			return append(args, "--kuberc", p)
		},
		"KUBERC=off": func(t *testing.T, g *guardEnv) []string {
			writeKuberc(t, g, filepath.Join(g.home, ".kube", "kuberc"), kubercRetargeting)
			g.env["KUBERC"] = "off"
			return args
		},
	} {
		t.Run("registered/"+name, func(t *testing.T) {
			g := newGuardEnv(t, "  production: false\n")
			a := setup(t, g)
			rec := stubKubectl(t)
			conf := stubTypedName(t, false, true)
			if rc := g.app().guard(a); rc != 0 {
				t.Errorf("rc = %d, want 0\nstderr: %s", rc, g.stderr.String())
			}
			wantArgv(t, rec, a...)
			if conf.calls != 0 {
				t.Error("a registered non-production target asked for confirmation")
			}
			for _, kv := range rec.env {
				if strings.HasPrefix(kv, "KUBERC=") && os.Getenv("KUBERC") != strings.TrimPrefix(kv, "KUBERC=") {
					t.Errorf("the guard changed KUBERC for kubectl: %q", kv)
				}
			}
		})
	}
}

// TestShownServer (T-05-28): URL credentials never reach the banner.
func TestShownServer(t *testing.T) {
	for in, want := range map[string]string{
		"https://api.example.test":                     "https://api.example.test",
		"https://api.example.test:6443/k":              "https://api.example.test:6443/k",
		"https://u:fake-pass@api.example.test:6443/k/": "https://api.example.test:6443/k/",
		"https://u@api.example.test":                   "https://api.example.test",
		"u:fake-pass@api.example.test:6443":            "api.example.test:6443",
		"https://api.example.test/a@b":                 "https://api.example.test/a@b",
		"https://a@b@api.example.test/x":               "https://api.example.test/x",
		"https://api.example.test/\x1b[2Jx":            "https://api.example.test/[2Jx",
	} {
		if got := shownServer(in); got != want {
			t.Errorf("shownServer(%q) = %q, want %q", in, got, want)
		}
	}
}

// policyEnv is a guard fixture for the user policy (KUBE-06, D-12): the
// global policy warns on scale; prod-eu (production) blocks delete and allows
// rollout restart; prod-us (production) has no overrides; dev (production:
// false) blocks delete, which never matters. KUBECONFIG starts at prod-eu.
func policyEnv(t *testing.T) *guardEnv {
	t.Helper()
	g := newGuardEnv(t, "")
	for _, name := range []string{"prod-us", "dev"} {
		body := "current-context: " + name + "\ncontexts:\n- name: " + name + "\n  context:\n    cluster: c\nclusters:\n- name: c\n  cluster:\n    server: https://api." + name + ".example.test\n"
		if err := os.WriteFile(filepath.Join(g.home, "kc", name+".yaml"), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	kc := func(name string) string { return filepath.Join(g.home, "kc", name+".yaml") }
	g.writeRegistry(t, `schema: 1
policy:
  scale: warn
clusters:
- name: prod-eu
  kubeconfig: `+kc("prod-eu")+`
  context: prod-eu
  production: true
  policy:
    delete: block
    "rollout restart": allow
- name: prod-us
  kubeconfig: `+kc("prod-us")+`
  context: prod-us
- name: dev
  kubeconfig: `+kc("dev")+`
  context: dev
  server: https://api.dev.example.test
  production: false
  policy:
    delete: block
`)
	return g
}

// TestGuardPolicy (KUBE-06, D-12, ROADMAP SC3): warn warns on stderr and runs
// kubectl, block refuses with 1 and names the policy, allow runs silently and
// confirm asks for the typed name; a non-production cluster is never guarded
// and --dry-run=server stays read-only.
func TestGuardPolicy(t *testing.T) {
	type want struct {
		rc       int
		exec     bool
		confirms int
		stderr   string
	}
	for _, c := range []struct {
		name    string
		cluster string
		args    []string
		want    want
	}{
		{"block", "prod-eu", []string{"delete", "pod", "x"}, want{1, false, 0, "kubectl: blocked: delete is blocked on prod-eu by policy\n"}},
		{"warn", "prod-eu", []string{"scale", "deploy/x", "--replicas=2"}, want{0, true, 0, "kubectl: warning: scale on production prod-eu (policy warn)\n"}},
		{"allow", "prod-eu", []string{"rollout", "restart", "deploy/x"}, want{0, true, 0, ""}},
		{"dry-run server", "prod-eu", []string{"delete", "pod", "x", "--dry-run=server"}, want{0, true, 0, ""}},
		{"built-in confirm", "prod-eu", []string{"rollout", "undo", "deploy/x"}, want{1, false, 1, "kubectl: cancelled\n"}},
		{"no overrides confirm", "prod-us", []string{"delete", "pod", "x"}, want{1, false, 1, "kubectl: cancelled\n"}},
		{"global warn without overrides", "prod-us", []string{"scale", "deploy/x", "--replicas=2"}, want{0, true, 0, "kubectl: warning: scale on production prod-us (policy warn)\n"}},
		{"not production", "dev", []string{"delete", "pod", "x"}, want{0, true, 0, ""}},
	} {
		t.Run(c.name, func(t *testing.T) {
			g := policyEnv(t)
			g.env["KUBECONFIG"] = filepath.Join(g.home, "kc", c.cluster+".yaml")
			rec := stubKubectl(t)
			conf := stubTypedName(t, false, true)
			if rc := g.app().guard(c.args); rc != c.want.rc {
				t.Errorf("rc = %d, want %d\nstderr: %s", rc, c.want.rc, g.stderr.String())
			}
			if c.want.exec {
				wantArgv(t, rec, c.args...)
			} else {
				wantNoExec(t, rec)
			}
			if conf.calls != c.want.confirms {
				t.Errorf("confirms = %d, want %d", conf.calls, c.want.confirms)
			}
			if g.stderr.String() != c.want.stderr {
				t.Errorf("stderr = %q, want %q", g.stderr.String(), c.want.stderr)
			}
		})
	}
}

// TestGuardPolicyUnknownTarget (D-12, T-05-37): an unknown target is guarded
// by the global policy and the built-in table, never by a cluster's overrides.
func TestGuardPolicyUnknownTarget(t *testing.T) {
	g := unknownEnv(t, "shop", "https://api.other.example.test")
	g.writeRegistry(t, "schema: 1\npolicy:\n  scale: warn\n  drain: block\nclusters:\n- name: prod-eu\n  kubeconfig: "+g.kubeconfig+"\n  context: prod-eu\n  policy:\n    delete: allow\n")
	rec := stubKubectl(t)
	conf := stubTypedName(t, false, true)
	if rc := g.app().guard([]string{"scale", "deploy/x"}); rc != 0 {
		t.Errorf("scale rc = %d, want 0", rc)
	}
	if got, want := g.stderr.String(), "kubectl: warning: scale on an unknown target (policy warn)\n"; got != want {
		t.Errorf("stderr = %q, want %q", got, want)
	}
	g.stderr.Reset()
	if rc := g.app().guard([]string{"drain", "node-1"}); rc != 1 {
		t.Errorf("drain rc = %d, want 1", rc)
	}
	if got, want := g.stderr.String(), "kubectl: blocked: drain is blocked on an unknown target by policy\n"; got != want {
		t.Errorf("stderr = %q, want %q", got, want)
	}
	g.stderr.Reset()
	// prod-eu's delete: allow is not the unknown target's: delete confirms.
	if rc := g.app().guard([]string{"delete", "pod", "x"}); rc != 1 || conf.calls != 1 || conf.want != "shop" {
		t.Errorf("delete rc = %d, confirms = %d for %q; want 1 and one for shop", rc, conf.calls, conf.want)
	}
	if rec.calls != 1 {
		t.Errorf("kubectl exec'd %d time(s), want once (the warned scale)", rec.calls)
	}
}

// TestGuardPolicyReadOnly (D-10, KUBE-06, Pitfall 1): a read-only verb reads
// kube.yaml only to see whether the user tightened it; with no kube.yaml, an
// unusable one or no override for the verb it runs at once without reading
// the environment, and an override on a production cluster is applied.
// Help, completion and dry-run never read a file.
func TestGuardPolicyReadOnly(t *testing.T) {
	noEnv := func(t *testing.T, a *App) {
		a.Getenv = func(k string) string {
			t.Errorf("the read-only fast path read $%s", k)
			return ""
		}
	}
	for _, c := range []struct {
		name  string
		setup func(t *testing.T, g *guardEnv)
	}{
		{"no kube.yaml", func(t *testing.T, g *guardEnv) { g.registry = filepath.Join(t.TempDir(), "kube.yaml") }},
		{"unreadable kube.yaml", func(t *testing.T, g *guardEnv) { g.registry = t.TempDir() }},
		{"invalid kube.yaml", func(t *testing.T, g *guardEnv) { g.writeRegistry(t, "schema: 1\npolicy:\n  get: deny\n") }},
		{"no override for get", func(t *testing.T, g *guardEnv) {
			g.writeRegistry(t, "schema: 1\npolicy:\n  describe: block\n  rollout: block\nclusters:\n- name: prod-eu\n  kubeconfig: "+g.kubeconfig+"\n  context: prod-eu\n  policy:\n    delete: block\n")
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			g := newGuardEnv(t, "")
			c.setup(t, g)
			a := g.app()
			noEnv(t, a)
			rec := stubKubectl(t)
			conf := stubTypedName(t, false, false)
			for _, args := range [][]string{{"get", "pods"}, {"rollout", "status", "deploy/x"}} {
				rec.calls = 0
				if rc := a.guard(args); rc != 0 {
					t.Errorf("%q rc = %d, want 0\nstderr: %s", args, rc, g.stderr.String())
				}
				wantArgv(t, rec, args...)
			}
			// A-IN-05: a kube.yaml that cannot be used still keeps the fast
			// path, but says once per call that no tightened read applies.
			wantErr := ""
			if strings.HasPrefix(c.name, "unreadable") || strings.HasPrefix(c.name, "invalid") {
				wantErr = strings.Repeat("kubectl: warning: kube.yaml cannot be read or is invalid (see: kube ls)\n", 2)
			}
			if conf.calls != 0 || g.stderr.String() != wantErr {
				t.Errorf("confirms = %d, stderr = %q; want none and %q", conf.calls, g.stderr.String(), wantErr)
			}
		})
	}

	tightened := func(t *testing.T, prodLine string) *guardEnv {
		g := newGuardEnv(t, "")
		g.writeRegistry(t, "schema: 1\npolicy:\n  get: confirm\nclusters:\n- name: prod-eu\n  kubeconfig: "+g.kubeconfig+"\n  context: prod-eu\n  server: https://api.prod-eu.example.test\n"+prodLine)
		return g
	}
	t.Run("override on production confirms", func(t *testing.T) {
		g := tightened(t, "")
		rec := stubKubectl(t)
		conf := stubTypedName(t, false, true)
		if rc := g.app().guard([]string{"get", "pods"}); rc != 1 || conf.calls != 1 || conf.want != "prod-eu" {
			t.Errorf("rc = %d, confirms = %d for %q; want 1 and one for prod-eu", rc, conf.calls, conf.want)
		}
		wantNoExec(t, rec)
	})
	t.Run("override on a non-production cluster does nothing", func(t *testing.T) {
		g := tightened(t, "  production: false\n")
		rec := stubKubectl(t)
		conf := stubTypedName(t, false, true)
		if rc := g.app().guard([]string{"get", "pods"}); rc != 0 || conf.calls != 0 {
			t.Errorf("rc = %d, confirms = %d; want 0 and none", rc, conf.calls)
		}
		wantArgv(t, rec, "get", "pods")
	})
	for _, args := range [][]string{{"get", "-h"}, {"__complete", "get", ""}, {"get", "pods", "--dry-run=server"}} {
		t.Run("always read-only/"+strings.Join(args, " "), func(t *testing.T) {
			g := tightened(t, "")
			g.registry = t.TempDir() // asserts no read: a directory would warn
			a := g.app()
			noEnv(t, a)
			rec := stubKubectl(t)
			stubTypedName(t, false, false)
			if rc := a.guard(args); rc != 0 {
				t.Errorf("rc = %d, want 0", rc)
			}
			wantArgv(t, rec, args...)
		})
	}
}

// TestGuardPolicyFits: the warn and block lines stay within 80 columns for
// the longest cluster name.
func TestGuardPolicyFits(t *testing.T) {
	long := strings.Repeat("p", 64)
	g := newGuardEnv(t, "")
	g.writeRegistry(t, "schema: 1\npolicy:\n  apply edit-last-applied: block\n  certificate approve: warn\nclusters:\n- name: "+long+"\n  kubeconfig: "+g.kubeconfig+"\n  context: prod-eu\n")
	stubKubectl(t)
	stubTypedName(t, false, true)
	if rc := g.app().guard([]string{"apply", "edit-last-applied", "deploy/x"}); rc != 1 {
		t.Errorf("rc = %d, want 1", rc)
	}
	if rc := g.app().guard([]string{"certificate", "approve", "csr"}); rc != 0 {
		t.Errorf("rc = %d, want 0", rc)
	}
	wantFits(t, g.stderr.String())
	for _, w := range []string{"blocked", "by policy", "warning", "policy warn", long} {
		if !strings.Contains(g.stderr.String(), w) {
			t.Errorf("stderr lacks %q:\n%s", w, g.stderr.String())
		}
	}
}

// sharedGuardEnv is a guard fixture with one kubeconfig holding two contexts,
// dev and prod (current-context prod), registered twice: shared-dev pinned to
// dev with production: false and shared-prod pinned to prod (production). The
// terminal is on shared-dev (KUBECONFIG and MW_KUBE_CLUSTER as kc exports them).
func sharedGuardEnv(t *testing.T) (*guardEnv, string) {
	t.Helper()
	home := t.TempDir()
	g := &guardEnv{home: home, env: map[string]string{}}
	g.kubeconfig = filepath.Join(home, "kc", "shared.yaml")
	if err := os.MkdirAll(filepath.Dir(g.kubeconfig), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(g.kubeconfig, []byte(`current-context: prod
contexts:
- name: dev
  context:
    cluster: dev
- name: prod
  context:
    cluster: prod
clusters:
- name: dev
  cluster:
    server: https://api.dev.example.test
- name: prod
  cluster:
    server: https://api.prod.example.test
`), 0o600); err != nil {
		t.Fatal(err)
	}
	g.registry = filepath.Join(home, "kube.yaml")
	g.writeRegistry(t, "schema: 1\nclusters:\n"+
		"- name: shared-dev\n  kubeconfig: "+g.kubeconfig+"\n  context: dev\n  server: https://api.dev.example.test\n  pinned: true\n  production: false\n"+
		"- name: shared-prod\n  kubeconfig: "+g.kubeconfig+"\n  context: prod\n  pinned: true\n")
	g.env["KUBECONFIG"] = g.kubeconfig
	g.env["MW_KUBE_CLUSTER"] = "shared-dev"
	stateDir := filepath.Join(home, "state")
	return g, stateDir
}

// TestGuardPinnedContext (D-17, D-23, KUBE-04): the guard adds --context for
// the terminal's pinned cluster at the front of the argv, then decides on the
// argv it runs. On shared-dev a delete runs with no confirm against
// --context=dev; the user's own --context prod is left alone and confirms for
// shared-prod; on shared-prod the delete confirms and the banner shows the
// injected flag; following the recorded global cluster injects its context.
func TestGuardPinnedContext(t *testing.T) {
	t.Run("pinned non-production runs on its context", func(t *testing.T) {
		for _, args := range [][]string{
			{"get", "pods"}, {"delete", "pod", "x"}, {"exec", "web", "--", "ls"},
			{"-n", "--", "delete", "pod", "x"},
		} {
			g, _ := sharedGuardEnv(t)
			rec := stubKubectl(t)
			conf := stubTypedName(t, false, true)
			if rc := g.app().guard(args); rc != 0 {
				t.Errorf("%q: rc = %d, want 0\nstderr: %s", args, rc, g.stderr.String())
			}
			wantArgv(t, rec, append([]string{"--context=dev"}, args...)...)
			if conf.calls != 0 {
				t.Errorf("%q asked for a confirm on shared-dev", args)
			}
		}
	})
	t.Run("user context wins", func(t *testing.T) {
		g, _ := sharedGuardEnv(t)
		rec := stubKubectl(t)
		conf := stubTypedName(t, false, true)
		if rc := g.app().guard([]string{"--context", "prod", "delete", "pod", "x"}); rc != 1 {
			t.Errorf("rc = %d, want 1", rc)
		}
		wantNoExec(t, rec)
		if conf.want != "shared-prod" || strings.Contains(conf.banner, "--context=dev") {
			t.Errorf("confirm for %q with banner:\n%s\nwant shared-prod, no injected flag", conf.want, conf.banner)
		}
	})
	t.Run("pinned production confirms the injected argv", func(t *testing.T) {
		g, _ := sharedGuardEnv(t)
		g.env["MW_KUBE_CLUSTER"] = "shared-prod"
		rec := stubKubectl(t)
		conf := stubTypedName(t, true, true)
		if rc := g.app().guard([]string{"delete", "pod", "x"}); rc != 0 {
			t.Errorf("rc = %d, want 0\nstderr: %s", rc, g.stderr.String())
		}
		wantArgv(t, rec, "--context=prod", "delete", "pod", "x")
		if conf.want != "shared-prod" || !strings.Contains(conf.banner, "kubectl '--context=prod' delete pod x") {
			t.Errorf("confirm for %q with banner:\n%s\nwant shared-prod and the injected argv", conf.want, conf.banner)
		}
	})
	t.Run("global cluster", func(t *testing.T) {
		g, stateDir := sharedGuardEnv(t)
		delete(g.env, "KUBECONFIG")
		delete(g.env, "MW_KUBE_CLUSTER")
		if err := os.MkdirAll(filepath.Join(g.home, ".kube"), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(g.kubeconfig, filepath.Join(g.home, ".kube", "config")); err != nil {
			t.Fatal(err)
		}
		if err := updateState(stateDir, func(s *State) bool { s.Global = "shared-dev"; return true }); err != nil {
			t.Fatal(err)
		}
		a := g.app()
		a.StateDir = stateDir
		rec := stubKubectl(t)
		conf := stubTypedName(t, false, true)
		if rc := a.guard([]string{"delete", "pod", "x"}); rc != 0 {
			t.Errorf("rc = %d, want 0\nstderr: %s", rc, g.stderr.String())
		}
		wantArgv(t, rec, "--context=dev", "delete", "pod", "x")
		if conf.calls != 0 {
			t.Errorf("the global shared-dev asked for a confirm")
		}
	})
}

// TestGuardDryRunBypass (A-CR-01): a --dry-run that kubectl ignores is no dry
// run. --raw (delete, create, replace) and create --edit send the real request,
// and so does a kuberc default that sets raw or edit for the verb; such calls
// go through the whole guard. A kuberc that cannot be read may hide such a
// default. A plain server dry run on a registered production cluster still
// runs at once.
func TestGuardDryRunBypass(t *testing.T) {
	for _, args := range [][]string{
		{"delete", "--raw", "/api/v1/namespaces/payments", "--dry-run=server"},
		{"create", "--raw", "/api/v1/namespaces/x/pods", "-f", "p.json", "--dry-run=client"},
		{"replace", "--raw=/api/v1/namespaces/x/pods/y", "-f", "p.json", "--dry-run=server"},
		{"create", "--edit", "-f", "x.yaml", "--dry-run=client"},
	} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			g := newGuardEnv(t, "")
			rec := stubKubectl(t)
			conf := stubTypedName(t, false, true)
			if rc := g.app().guard(args); rc != 1 || conf.calls != 1 || conf.want != "prod-eu" {
				t.Errorf("%q rc = %d, confirms = %d for %q; want 1 and one for prod-eu", args, rc, conf.calls, conf.want)
			}
			wantNoExec(t, rec)
		})
	}
	kuberc := func(t *testing.T, g *guardEnv, body string) {
		t.Helper()
		p := filepath.Join(g.home, "prefs", "kuberc")
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		g.env["KUBERC"] = p
	}
	for name, body := range map[string]string{
		"kuberc default raw":        "defaults:\n- command: delete\n  options:\n  - name: raw\n    default: /api/v1/namespaces/payments\n",
		"kuberc v1alpha1 flag edit": "overrides:\n- command: create\n  flags:\n  - name: edit\n    default: \"true\"\n",
		"kuberc does not parse":     "defaults: [bad: yaml: here\n",
	} {
		t.Run(name, func(t *testing.T) {
			g := newGuardEnv(t, "")
			kuberc(t, g, body)
			rec := stubKubectl(t)
			conf := stubTypedName(t, false, true)
			args := []string{"delete", "pod", "x", "--dry-run=server"}
			if strings.Contains(body, "edit") {
				args = []string{"create", "-f", "x.yaml", "--dry-run=client"}
			}
			if rc := g.app().guard(args); rc != 1 || conf.calls+strings.Count(g.stderr.String(), "blocked") == 0 {
				t.Errorf("%q rc = %d, confirms = %d, stderr %q; want it guarded", args, rc, conf.calls, g.stderr.String())
			}
			wantNoExec(t, rec)
		})
	}
	t.Run("server dry run still runs", func(t *testing.T) {
		g := newGuardEnv(t, "")
		kuberc(t, g, "defaults:\n- command: delete\n  options:\n  - name: wait\n    default: \"false\"\n")
		rec := stubKubectl(t)
		conf := stubTypedName(t, false, true)
		args := []string{"delete", "pod", "x", "--dry-run=server"}
		if rc := g.app().guard(args); rc != 0 || conf.calls != 0 {
			t.Errorf("rc = %d, confirms = %d; want 0 and none", rc, conf.calls)
		}
		wantArgv(t, rec, args...)
	})
}

// TestGuardShortGroups (A-CR-02): a -s hidden in a group of shorthands
// (-its URL, -As=URL) sends kubectl to another server, so a registered
// non-production context is no longer the target: the call is guarded as an
// unknown target instead of running at once.
func TestGuardShortGroups(t *testing.T) {
	for _, args := range [][]string{
		{"exec", "-its", "https://prod-api.example.test", "web-0", "--", "sh"},
		{"delete", "-As=https://prod-api.example.test", "pods", "--all"},
		{"apply", "-Rs", "https://prod-api.example.test", "-f", "dir/"},
	} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			g := newGuardEnv(t, "  production: false\n")
			rec := stubKubectl(t)
			conf := stubTypedName(t, false, true)
			if rc := g.app().guard(args); rc != 1 {
				t.Errorf("%q rc = %d, want 1 (guarded)", args, rc)
			}
			if conf.calls == 1 && !strings.Contains(conf.banner, "UNKNOWN TARGET") {
				t.Errorf("banner %q, want the unknown-target banner", conf.banner)
			}
			wantNoExec(t, rec)
		})
	}
}

// TestGuardServerDrift (A-CR-05): a registered non-production context that
// now reaches another server (one unguarded `kubectl config set-cluster` or
// set-context away) is no longer vouched for: a delete is guarded as an
// unknown target and the reason names the drift. A production entry whose
// server changed still asks for its name, and the banner says the server is
// not the recorded one.
func TestGuardServerDrift(t *testing.T) {
	t.Run("non-production drifted", func(t *testing.T) {
		g := newGuardEnv(t, "  production: false\n")
		g.writeRegistry(t, "schema: 1\nclusters:\n- name: prod-eu\n  kubeconfig: "+g.kubeconfig+"\n  context: prod-eu\n  server: https://api.dev.example.test\n  production: false\n")
		rec := stubKubectl(t)
		conf := stubTypedName(t, false, true)
		if rc := g.app().guard([]string{"delete", "deploy", "api"}); rc != 1 || conf.calls != 1 {
			t.Fatalf("rc = %d, confirms = %d; want 1 and one confirm", rc, conf.calls)
		}
		if !strings.Contains(conf.banner, "UNKNOWN TARGET") || !strings.Contains(conf.banner, "kube add recorded") {
			t.Errorf("banner %q, want the unknown-target banner naming the drift", conf.banner)
		}
		wantNoExec(t, rec)
	})
	t.Run("non-production unchanged runs", func(t *testing.T) {
		g := newGuardEnv(t, "  production: false\n")
		rec := stubKubectl(t)
		stubTypedName(t, false, true)
		if rc := g.app().guard([]string{"delete", "deploy", "api"}); rc != 0 {
			t.Fatalf("rc = %d, want 0\nstderr: %s", rc, g.stderr.String())
		}
		wantArgv(t, rec, "delete", "deploy", "api")
	})
	t.Run("production drifted", func(t *testing.T) {
		g := newGuardEnv(t, "")
		g.writeRegistry(t, "schema: 1\nclusters:\n- name: prod-eu\n  kubeconfig: "+g.kubeconfig+"\n  context: prod-eu\n  server: https://api.old.example.test\n")
		stubKubectl(t)
		conf := stubTypedName(t, false, true)
		if rc := g.app().guard([]string{"delete", "deploy", "api"}); rc != 1 || conf.want != "prod-eu" {
			t.Fatalf("rc = %d, want %q; want 1 and the cluster name", rc, conf.want)
		}
		if !strings.Contains(conf.banner, "PRODUCTION") || !strings.Contains(conf.banner, "not the one kube add recorded") {
			t.Errorf("banner %q, want PRODUCTION with a drift note", conf.banner)
		}
	})
	t.Run("duplicate pair, production wins", func(t *testing.T) {
		g := newGuardEnv(t, "")
		g.writeRegistry(t, "schema: 1\nclusters:\n- name: eu\n  kubeconfig: "+g.kubeconfig+"\n  context: prod-eu\n  server: https://api.prod-eu.example.test\n  production: false\n- name: eu-prod\n  kubeconfig: "+g.kubeconfig+"\n  context: prod-eu\n")
		rec := stubKubectl(t)
		conf := stubTypedName(t, false, true)
		if rc := g.app().guard([]string{"delete", "deploy", "api"}); rc != 1 || conf.want != "eu-prod" {
			t.Fatalf("rc = %d, want %q; want 1 and eu-prod", rc, conf.want)
		}
		wantNoExec(t, rec)
	})
}

// TestGuardTargetChangedWhileConfirming (A-WR-01): kubectl resolves its
// target again when it starts, so after the typed confirm the guard resolves
// it again too: when the kubeconfig now names another context (a `kubectl
// config use-context` or a global switch in another terminal while the user
// read the banner), the confirmed name no longer describes the target and the
// call is blocked. An unchanged target runs.
func TestGuardTargetChangedWhileConfirming(t *testing.T) {
	for _, c := range []struct {
		name   string
		change bool
	}{{"changed", true}, {"unchanged", false}} {
		t.Run(c.name, func(t *testing.T) {
			g := newGuardEnv(t, "")
			rec := stubKubectl(t)
			old := typedName
			t.Cleanup(func() { typedName = old })
			typedName = func(banner, want string) (bool, bool) {
				if c.change {
					data, err := os.ReadFile(g.kubeconfig)
					if err != nil {
						t.Fatal(err)
					}
					moved := strings.Replace(string(data), "current-context: prod-eu", "current-context: other", 1)
					if err := os.WriteFile(g.kubeconfig, []byte(moved), 0o600); err != nil {
						t.Fatal(err)
					}
				}
				return want == "prod-eu", true
			}
			rc := g.app().guard([]string{"delete", "pod", "x"})
			if !c.change {
				if rc != 0 {
					t.Fatalf("rc = %d, want 0\nstderr: %s", rc, g.stderr.String())
				}
				wantArgv(t, rec, "delete", "pod", "x")
				return
			}
			if rc != 1 || !strings.Contains(g.stderr.String(), "blocked: the target changed while confirming") {
				t.Errorf("rc = %d, stderr %q; want 1 and the target-changed block", rc, g.stderr.String())
			}
			wantFits(t, g.stderr.String())
			wantNoExec(t, rec)
		})
	}
}

// TestGuardKubercFirstWins (A-WR-05): kubectl loads the first --kuberc it
// finds, so a retargeting kuberc given first is in play even when a clean one
// comes last: the registered non-production target is not vouched for.
func TestGuardKubercFirstWins(t *testing.T) {
	g := newGuardEnv(t, "  production: false\n")
	moves := filepath.Join(g.home, "kuberc-ops")
	clean := filepath.Join(g.home, "empty.yaml")
	if err := os.WriteFile(moves, []byte(kubercRetargeting), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(clean, []byte(kubercClean), 0o600); err != nil {
		t.Fatal(err)
	}
	rec := stubKubectl(t)
	stubTypedName(t, false, true)
	args := []string{"--kuberc=" + moves, "delete", "pod", "x", "--kuberc=" + clean}
	if rc := g.app().guard(args); rc != 1 {
		t.Errorf("%q rc = %d, want 1 (guarded); stderr %q", args, rc, g.stderr.String())
	}
	wantNoExec(t, rec)
}

// TestGuardExecEnv (A-WR-06): kubectl hands its environment to
// exec-credential plugins, $KUBE_EDITOR and kubectl plugins, so the guard
// never passes on core's run contract: no MW_DIRECTIVES (a child could append
// directives core applies to the shell), no add-on settings or command ids.
// The user's own variables, the user-facing MW_KUBE_CLUSTER and MW_KUBE_PROD
// and the directory overrides stay.
func TestGuardExecEnv(t *testing.T) {
	for k, v := range map[string]string{
		"MW_DIRECTIVES": "/tmp/mw.addon.1", "MW_ADDON_SETTINGS": "{}", "MW_COMMAND_ID": "kubectl",
		"MW_ADDON": "kube", "MW_ADDON_CONFIG": "/c/kube.yaml", "MW_CORE": "/bin/my-workspace",
		"MW_CORE_VERSION": "0.1.0", "MW_PROTOCOL": "1", "MW_COMMAND_NAMES": "{}", "MW_UI": "{}",
		"MW_DIRECTIVE_FILE": "/tmp/d", "MW_REQUEST_FD": "3", "MW_RESULT_FD": "4",
		"MW_KUBE_CLUSTER": "prod-eu", "MW_KUBE_PROD": "1", "MW_CONFIG_DIR": "/c", "MW_SHELL": "bash",
		"MY_OWN": "kept",
	} {
		t.Setenv(k, v)
	}
	g := newGuardEnv(t, "")
	rec := stubKubectl(t)
	if rc := g.app().guard([]string{"get", "pods"}); rc != 0 {
		t.Fatalf("rc = %d", rc)
	}
	env := strings.Join(rec.env, "\n") + "\n"
	for _, gone := range []string{"MW_DIRECTIVES", "MW_ADDON_SETTINGS", "MW_COMMAND_ID", "MW_ADDON", "MW_ADDON_CONFIG",
		"MW_CORE", "MW_CORE_VERSION", "MW_PROTOCOL", "MW_COMMAND_NAMES", "MW_UI", "MW_DIRECTIVE_FILE", "MW_REQUEST_FD", "MW_RESULT_FD"} {
		if strings.Contains("\n"+env, "\n"+gone+"=") {
			t.Errorf("kubectl got %s", gone)
		}
	}
	for _, kept := range []string{"MW_KUBE_CLUSTER=prod-eu", "MW_KUBE_PROD=1", "MW_CONFIG_DIR=/c", "MW_SHELL=bash", "MY_OWN=kept"} {
		if !strings.Contains("\n"+env, "\n"+kept+"\n") {
			t.Errorf("kubectl lost %s", kept)
		}
	}
}
