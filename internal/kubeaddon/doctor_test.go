package kubeaddon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"my-workspace/pkg/addonsdk"
	"my-workspace/pkg/protocol"
)

// doctorApp is a testApp whose context carries the command names the core
// passes (kube, kc, kubectl unless names overrides them) and a state dir; the
// kubectl probe answers v1.30.2 until a test stubs it again. Nothing here runs
// a real kubectl or touches the developer's ~/.kube.
func doctorApp(t *testing.T, names string) *testApp {
	t.Helper()
	if names == "" {
		names = `{"kube":"kube","switch":"kc","kubectl":"kubectl","kubectl.original":"kubectl-orig"}`
	}
	t.Setenv(protocol.EnvCommandNames, names)
	ta := newTestApp(t)
	ctx := addonsdk.FromEnv()
	ctx.Addon, ctx.AddonConfig, ctx.Directives, ctx.ConfigDir = ta.Ctx.Addon, ta.Ctx.AddonConfig, ta.Ctx.Directives, ta.Ctx.ConfigDir
	ta.StateDir = filepath.Join(ta.home, ".local", "state", "my-workspace")
	ctx.StateDir = ta.StateDir
	ta.Ctx = ctx
	stubProbe(t, "v1.30.2", nil)
	return ta
}

// docChecks runs the doctor of ta and returns its checks, failing when one of
// them would print wider than a doctor line (checkDoctorWidth).
func docChecks(t *testing.T, ta *testApp) []protocol.DoctorCheck {
	t.Helper()
	cs := ta.doctor()
	checkDoctorWidth(t, ta, cs)
	return cs
}

// Doctor prints a check as "  M MESSAGE" and its fix as "    fix: FIX"
// (internal/doctor/render.go), where the mark M is one column (✓ ! ✗) or two
// (ascii "ok"). Every line must fit 80 columns with either mark.
const (
	doctorMessageWidth = 80 - len("  ok ")
	doctorFixWidth     = 80 - len("    fix: ")
)

// checkDoctorWidth fails when a check of cs would print wider than 80
// columns. The test's temporary HOME stands in for a usual one (/home/me),
// so a long temp dir does not count against the text.
func checkDoctorWidth(t *testing.T, ta *testApp, cs []protocol.DoctorCheck) {
	t.Helper()
	for _, c := range cs {
		msg := strings.ReplaceAll(c.Message, ta.home, "/home/me")
		fix := strings.ReplaceAll(c.Fix, ta.home, "/home/me")
		if n := utf8.RuneCountInString(msg); n > doctorMessageWidth {
			t.Errorf("message of %d columns (max %d): %q", n, doctorMessageWidth, msg)
		}
		if n := utf8.RuneCountInString(fix); n > doctorFixWidth {
			t.Errorf("fix of %d columns (max %d): %q", n, doctorFixWidth, fix)
		}
	}
}

// findCheck is the first check whose message holds sub; ok is false when none
// does.
func findCheck(cs []protocol.DoctorCheck, sub string) (protocol.DoctorCheck, bool) {
	for _, c := range cs {
		if strings.Contains(c.Message, sub) {
			return c, true
		}
	}
	return protocol.DoctorCheck{}, false
}

// wantCheck fails unless a check with status holds sub, and returns it.
func wantCheck(t *testing.T, cs []protocol.DoctorCheck, status, sub string) protocol.DoctorCheck {
	t.Helper()
	c, ok := findCheck(cs, sub)
	if !ok {
		t.Fatalf("no check holds %q; checks:\n%s", sub, dumpChecks(cs))
	}
	if c.Status != status {
		t.Fatalf("check %q has status %s, want %s", c.Message, c.Status, status)
	}
	return c
}

// noCheck fails when a check holds sub.
func noCheck(t *testing.T, cs []protocol.DoctorCheck, sub string) {
	t.Helper()
	if c, ok := findCheck(cs, sub); ok {
		t.Fatalf("unexpected check %s %q", c.Status, c.Message)
	}
}

func dumpChecks(cs []protocol.DoctorCheck) string {
	var b strings.Builder
	for _, c := range cs {
		b.WriteString("  " + c.Status + " " + c.Message)
		if c.Fix != "" {
			b.WriteString(" | fix: " + c.Fix)
		}
		b.WriteString("\n")
	}
	return b.String()
}

// TestDoctorCoverage: every path the guard does not see is named, with the
// guarded way for a script (KUBE-10, D-21, D-23, D-29); none of them is a
// warning, so a healthy setup does not fail doctor.
func TestDoctorCoverage(t *testing.T) {
	ta := doctorApp(t, "")
	cs := docChecks(t, ta)
	for _, sub := range []string{
		`\kubectl and command kubectl`,
		"absolute path such as /usr/bin/kubectl",
		"scripts and non-interactive shells",
		"my-workspace run kube kubectl -- ",
		"helm, k9s, kubectx, stern",
		"kuberc",
		"pinned context is applied only through the wrapper",
		"kubectl-orig",
		"tools that write ~/.kube/config write into the global cluster's file",
		"such tools: kubectl config, kind, minikube, aws/gcloud/az get-credentials",
	} {
		wantCheck(t, cs, "ok", sub)
	}
	for _, c := range cs {
		if c.Status != "ok" {
			t.Errorf("an empty setup has a %s check: %q", c.Status, c.Message)
		}
	}
	checkDoctorSize(t, cs)
}

// TestDoctorMissingKubeconfig: a registered file that is gone is an error with
// the fix that re-adds it (D-06); a healthy entry adds no check of its own.
func TestDoctorMissingKubeconfig(t *testing.T) {
	ta := doctorApp(t, "")
	ta.seed(t, []string{"dev-us", "prod-eu"}, "dev-us")
	if err := os.Remove(filepath.Join(ta.home, "kc", "prod-eu.yaml")); err != nil {
		t.Fatal(err)
	}
	cs := docChecks(t, ta)
	c := wantCheck(t, cs, "error", "cluster prod-eu: its kubeconfig ~/kc/prod-eu.yaml is missing")
	if c.Fix != "kube add prod-eu <new-path>" {
		t.Errorf("fix = %q", c.Fix)
	}
	noCheck(t, cs, "cluster dev-us:")
	wantCheck(t, cs, "ok", "kube.yaml: 2 clusters")
}

// TestDoctorMissingNonProd: re-adding a non-production entry makes it
// production again, and the fix says so.
func TestDoctorMissingNonProd(t *testing.T) {
	ta := doctorApp(t, "")
	ta.seed(t, []string{"dev-us"}, "dev-us")
	if err := os.Remove(filepath.Join(ta.home, "kc", "dev-us.yaml")); err != nil {
		t.Fatal(err)
	}
	c := wantCheck(t, docChecks(t, ta), "error", "cluster dev-us: its kubeconfig")
	if !strings.Contains(c.Fix, "kube add dev-us <new-path>") || !strings.Contains(c.Fix, "production again") {
		t.Errorf("fix = %q", c.Fix)
	}
}

// TestDoctorRegistryProblems: a kube.yaml that breaks a rule is an error per
// problem with its line and the way to edit it, and no cluster is checked.
func TestDoctorRegistryProblems(t *testing.T) {
	ta := doctorApp(t, "")
	body := "schema: 1\nclusters:\n- name: Bad Name\n  kubeconfig: rel.yaml\n  context: x\n"
	if err := os.WriteFile(ta.registry, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	cs := docChecks(t, ta)
	c := wantCheck(t, cs, "error", "kube.yaml line 3:")
	if c.Fix != "my-workspace config edit kube" {
		t.Errorf("fix = %q", c.Fix)
	}
	wantCheck(t, cs, "error", "kube.yaml line 4:")
	noCheck(t, cs, "cluster ")
	noCheck(t, cs, "clusters (")
}

// TestDoctorContexts: a registered context the file lost is an error; an
// unpinned entry whose file now selects another context warns that the guard
// treats it as unknown (production); a pinned entry whose file selects
// another context is only a note (D-23); a server that moved warns.
func TestDoctorContexts(t *testing.T) {
	ta := doctorApp(t, "")
	gone := ta.writeKC(t, "gone.yaml", kubeconfigBody("other", "other"))
	drift := ta.writeKC(t, "drift.yaml", kubeconfigBody("b", "a", "b"))
	pinned := ta.writeKC(t, "pinned.yaml", kubeconfigBody("b", "a", "b"))
	moved := ta.writeKC(t, "moved.yaml", kubeconfigBody("m", "m"))
	broken := ta.writeKC(t, "broken.yaml", "clusters: [\n")
	body := "schema: 1\nclusters:\n" +
		"- name: gone\n  kubeconfig: " + gone + "\n  context: gone\n" +
		"- name: drift\n  kubeconfig: " + drift + "\n  context: a\n" +
		"- name: pinned\n  kubeconfig: " + pinned + "\n  context: a\n  pinned: true\n" +
		"- name: moved\n  kubeconfig: " + moved + "\n  context: m\n  server: https://old.example.test\n" +
		"- name: broken\n  kubeconfig: " + broken + "\n  context: x\n"
	if err := os.WriteFile(ta.registry, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	cs := docChecks(t, ta)
	c := wantCheck(t, cs, "error", "cluster gone: its file has no context gone; calls count as production")
	if !strings.Contains(c.Fix, "kube add gone ~/kc/gone.yaml --context CTX") {
		t.Errorf("gone fix = %q", c.Fix)
	}
	c = wantCheck(t, cs, "warn", "cluster drift: file selects context b, not a")
	if !strings.Contains(c.Message, "treated as production") || !strings.Contains(c.Fix, "kube add drift ~/kc/drift.yaml (--context a pins it)") {
		t.Errorf("drift = %q | %q", c.Message, c.Fix)
	}
	wantCheck(t, cs, "ok", "cluster pinned is pinned to context a; helm, k9s, scripts use b")
	c = wantCheck(t, cs, "warn", "cluster moved: context m now reaches https://api.m.example.test (changed)")
	if !strings.Contains(c.Fix, "kube add moved ~/kc/moved.yaml --context m") {
		t.Errorf("moved fix = %q", c.Fix)
	}
	wantCheck(t, cs, "error", "cluster broken: its kubeconfig ~/kc/broken.yaml does not parse")
}

// checkDoctorSize fails when the answer could be cut by the core: too many
// checks, a field over the cap, or a message wider than a doctor line.
func checkDoctorSize(t *testing.T, cs []protocol.DoctorCheck) {
	t.Helper()
	if len(cs) > protocol.DoctorMaxChecks {
		t.Errorf("%d checks, cap %d", len(cs), protocol.DoctorMaxChecks)
	}
	for _, c := range cs {
		if n := len([]rune(c.Message)); n > protocol.DoctorMaxField {
			t.Errorf("message of %d runes: %q", n, c.Message)
		}
		if n := len([]rune(c.Fix)); n > protocol.DoctorMaxField {
			t.Errorf("fix of %d runes: %q", n, c.Fix)
		}
	}
}

// stubProbe makes the kubectl probe answer version or err, and kubectl be
// found at /usr/bin/kubectl; no kubectl runs.
func stubProbe(t *testing.T, version string, err error) {
	t.Helper()
	oldV, oldL := kubectlVersion, lookKubectl
	t.Cleanup(func() { kubectlVersion, lookKubectl = oldV, oldL })
	kubectlVersion = func(context.Context) (string, error) { return version, err }
	lookKubectl = func() (string, error) { return "/usr/bin/kubectl", nil }
}

// TestDoctorGlobalLink: ~/.kube/config as a link to a registered file names
// the cluster; a dangling link fails with the global switch as the fix; a
// real unmanaged file and a link to an unregistered file warn (production);
// none is a note.
func TestDoctorGlobalLink(t *testing.T) {
	stubProbe(t, "v1.30.2", nil)
	setup := func(t *testing.T) *testApp {
		ta := doctorApp(t, "")
		ta.seed(t, []string{"dev-us", "prod-eu"}, "dev-us")
		if err := os.MkdirAll(filepath.Join(ta.home, ".kube"), 0o700); err != nil {
			t.Fatal(err)
		}
		return ta
	}
	cfg := func(ta *testApp) string { return filepath.Join(ta.home, ".kube", "config") }

	t.Run("none", func(t *testing.T) {
		ta := setup(t)
		wantCheck(t, docChecks(t, ta), "ok", "~/.kube/config: none")
	})
	t.Run("registered link", func(t *testing.T) {
		ta := setup(t)
		file := filepath.Join(ta.home, "kc", "prod-eu.yaml")
		old := time.Now().Add(-time.Hour)
		if err := os.Chtimes(file, old, old); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(file, cfg(ta)); err != nil {
			t.Fatal(err)
		}
		wantCheck(t, docChecks(t, ta), "ok", "~/.kube/config points at cluster prod-eu (PROD); writes go to its file")
		// B-WR-04: the file changed after the link was made, so a tool
		// that merges into ~/.kube/config may have written into it.
		later := time.Now().Add(time.Hour)
		if err := os.Chtimes(file, later, later); err != nil {
			t.Fatal(err)
		}
		c := wantCheck(t, docChecks(t, ta), "warn", "~/.kube/config: file of cluster prod-eu (PROD) changed after the switch")
		for _, want := range []string{"check ~/kc/prod-eu.yaml", "kube add prod-eu FILE"} {
			if !strings.Contains(c.Fix, want) {
				t.Errorf("fix %q lacks %q", c.Fix, want)
			}
		}
	})
	t.Run("dangling link", func(t *testing.T) {
		ta := setup(t)
		if err := os.Symlink(filepath.Join(ta.home, "kc", "gone.yaml"), cfg(ta)); err != nil {
			t.Fatal(err)
		}
		c := wantCheck(t, docChecks(t, ta), "error", "~/.kube/config points at a missing file ~/kc/gone.yaml")
		if c.Fix != "point it at a registered cluster: kc NAME --global" {
			t.Errorf("fix = %q", c.Fix)
		}
	})
	t.Run("unregistered link", func(t *testing.T) {
		ta := setup(t)
		other := ta.writeKC(t, "other.yaml", kubeconfigBody("o", "o"))
		if err := os.Symlink(other, cfg(ta)); err != nil {
			t.Fatal(err)
		}
		c := wantCheck(t, docChecks(t, ta), "warn", "~/.kube/config points at ~/kc/other.yaml (not registered: production)")
		if !strings.Contains(c.Fix, "kube add NAME ~/kc/other.yaml") || !strings.Contains(c.Fix, "kc NAME --global") {
			t.Errorf("fix = %q", c.Fix)
		}
	})
	t.Run("real file", func(t *testing.T) {
		ta := setup(t)
		writeRealConfig(t, ta.home, kubeconfigBody("r", "r"), 0o600)
		c := wantCheck(t, docChecks(t, ta), "warn", "~/.kube/config is a real file that is not managed (treated as production)")
		if !strings.Contains(c.Fix, "kc NAME --global (backs it up)") ||
			!strings.Contains(c.Fix, "kube add NAME ~/.kube/config --copy") {
			t.Errorf("fix = %q", c.Fix)
		}
	})
	// B-CR-01: an entry made before kube add refused ~/.kube/config names
	// whatever file kc --global links there next.
	t.Run("entry for ~/.kube/config", func(t *testing.T) {
		ta := setup(t)
		writeRealConfig(t, ta.home, kubeconfigBody("mine", "mine"), 0o600)
		reg := ta.readReg(t) + "- name: mine\n  kubeconfig: " + cfg(ta) + "\n  context: mine\n  server: https://api.mine.example.test\n"
		if err := os.WriteFile(ta.registry, []byte(reg), 0o600); err != nil {
			t.Fatal(err)
		}
		c := wantCheck(t, docChecks(t, ta), "warn", "cluster mine uses ~/.kube/config itself, which kc --global replaces")
		if c.Fix != "re-add it as a copy: kube add mine ~/.kube/config --copy" {
			t.Errorf("fix = %q", c.Fix)
		}
		if err := os.Remove(cfg(ta)); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(filepath.Join(ta.home, "kc", "prod-eu.yaml"), cfg(ta)); err != nil {
			t.Fatal(err)
		}
		c = wantCheck(t, docChecks(t, ta), "warn", "cluster mine uses ~/.kube/config itself, which kc --global replaces")
		if !strings.Contains(c.Fix, "kube add mine FILE --copy") || !strings.Contains(c.Fix, backupPrefix) {
			t.Errorf("fix = %q", c.Fix)
		}
	})
	t.Run("directory", func(t *testing.T) {
		ta := setup(t)
		if err := os.Mkdir(cfg(ta), 0o700); err != nil {
			t.Fatal(err)
		}
		wantCheck(t, docChecks(t, ta), "error", "~/.kube/config is not a file or a symlink; treated as production")
	})
}

// TestDoctorKuberc: no kuberc adds no check; one with a target default warns
// that every guarded call counts as an unknown target; an unreadable one
// warns; a harmless one is a note; KUBERC=off and a --kuberc-free $KUBERC
// path are honoured.
func TestDoctorKuberc(t *testing.T) {
	stubProbe(t, "v1.30.2", nil)
	write := func(t *testing.T, ta *testApp, path, body string) {
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	retarget := "apiVersion: kubectl.config.k8s.io/v1beta1\nkind: Preference\ndefaults:\n- command: get\n  options:\n  - name: context\n    default: prod\n"
	harmless := "apiVersion: kubectl.config.k8s.io/v1beta1\nkind: Preference\ndefaults:\n- command: delete\n  options:\n  - name: interactive\n    default: \"true\"\n"

	t.Run("absent", func(t *testing.T) {
		ta := doctorApp(t, "")
		for _, c := range docChecks(t, ta) {
			if strings.HasPrefix(c.Message, "the kuberc") || strings.HasPrefix(c.Message, "kuberc ") {
				t.Errorf("unexpected kuberc check %q", c.Message)
			}
		}
	})
	t.Run("retargets", func(t *testing.T) {
		ta := doctorApp(t, "")
		write(t, ta, filepath.Join(ta.home, ".kube", "kuberc"), retarget)
		c := wantCheck(t, docChecks(t, ta), "warn", "the kuberc ~/.kube/kuberc sets a default context")
		if !strings.Contains(c.Fix, "the guard blocks what it would confirm") {
			t.Errorf("fix = %q", c.Fix)
		}
	})
	t.Run("alias retargets", func(t *testing.T) {
		ta := doctorApp(t, "")
		write(t, ta, filepath.Join(ta.home, ".kube", "kuberc"), "apiVersion: kubectl.config.k8s.io/v1beta1\nkind: Preference\naliases:\n- name: kdp\n  command: delete\n  prependArgs: [\"--context=prod\"]\n")
		wantCheck(t, docChecks(t, ta), "warn", "the kuberc ~/.kube/kuberc has an alias that sets a context")
	})
	t.Run("v1alpha1 override retargets", func(t *testing.T) {
		ta := doctorApp(t, "")
		write(t, ta, filepath.Join(ta.home, ".kube", "kuberc"), "apiVersion: kubectl.config.k8s.io/v1alpha1\nkind: Preference\noverrides:\n- command: get\n  flags:\n  - name: context\n    default: prod\n")
		wantCheck(t, docChecks(t, ta), "warn", "the kuberc ~/.kube/kuberc sets a default context")
	})
	t.Run("unreadable", func(t *testing.T) {
		ta := doctorApp(t, "")
		write(t, ta, filepath.Join(ta.home, ".kube", "kuberc"), "defaults: [\n")
		c := wantCheck(t, docChecks(t, ta), "warn", "the kuberc does not parse; the guard blocks every call it would confirm")
		if c.Fix != "edit ~/.kube/kuberc, or turn it off for kubectl with KUBERC=off" {
			t.Errorf("fix = %q", c.Fix)
		}
	})
	t.Run("harmless", func(t *testing.T) {
		ta := doctorApp(t, "")
		write(t, ta, filepath.Join(ta.home, ".kube", "kuberc"), harmless)
		wantCheck(t, docChecks(t, ta), "ok", "kuberc ~/.kube/kuberc is in play")
	})
	t.Run("KUBERC path", func(t *testing.T) {
		ta := doctorApp(t, "")
		p := filepath.Join(ta.home, "prefs", "kuberc")
		write(t, ta, p, retarget)
		ta.env["KUBERC"] = p
		wantCheck(t, docChecks(t, ta), "warn", "the kuberc ~/prefs/kuberc sets a default context")
	})
	t.Run("KUBERC off", func(t *testing.T) {
		ta := doctorApp(t, "")
		write(t, ta, filepath.Join(ta.home, ".kube", "kuberc"), retarget)
		ta.env["KUBERC"] = "off"
		noCheck(t, docChecks(t, ta), "kuberc ~/")
		noCheck(t, docChecks(t, ta), "the kuberc ~/")
	})
}

// TestDoctorKubectlVersion: the version on PATH is reported with the version
// the guard's tables come from; a probe that fails or times out warns.
func TestDoctorKubectlVersion(t *testing.T) {
	t.Run("answers", func(t *testing.T) {
		ta := doctorApp(t, "")
		stubProbe(t, "v1.30.2", nil)
		c := wantCheck(t, docChecks(t, ta), "ok", "kubectl v1.30.2 at /usr/bin/kubectl; guard tables from ")
		if !strings.Contains(c.Message, "v1.37.3") {
			t.Errorf("message = %q", c.Message)
		}
	})
	t.Run("fails", func(t *testing.T) {
		ta := doctorApp(t, "")
		stubProbe(t, "", errors.New("timed out after 1.5s"))
		c := wantCheck(t, docChecks(t, ta), "warn", "kubectl not found or not answering (timed out after 1.5s)")
		if !strings.Contains(c.Fix, "kubectl-orig version --client") {
			t.Errorf("fix = %q", c.Fix)
		}
	})
}

// TestDoctorProbeParse: only a well-formed gitVersion is ever reported.
func TestDoctorProbeParse(t *testing.T) {
	for _, tc := range []struct {
		in, want string
		ok       bool
	}{
		{`{"clientVersion":{"gitVersion":"v1.37.3"}}`, "v1.37.3", true},
		{`{"clientVersion":{"gitVersion":"v1.34.0-rc.1+abc"}}`, "v1.34.0-rc.1+abc", true},
		{`{"clientVersion":{"gitVersion":"v1.30.2\u001b[31m"}}`, "", false},
		{`{"clientVersion":{}}`, "", false},
		{`not json`, "", false},
	} {
		got, err := parseClientVersion([]byte(tc.in))
		if (err == nil) != tc.ok || got != tc.want {
			t.Errorf("parseClientVersion(%q) = %q, %v; want %q ok=%v", tc.in, got, err, tc.want, tc.ok)
		}
	}
}

// TestDoctorSideBySide: when the guarded command is not called kubectl, plain
// kubectl is unguarded and doctor warns.
func TestDoctorSideBySide(t *testing.T) {
	stubProbe(t, "v1.30.2", nil)
	ta := doctorApp(t, `{"kube":"kube","switch":"kc","kubectl":"kubectl-enhanced"}`)
	c := wantCheck(t, docChecks(t, ta), "warn", "plain kubectl is not guarded; only kubectl-enhanced is")
	if !strings.Contains(c.Fix, "addons.kube.wraps.kubectl.mode: override") || !strings.Contains(c.Fix, "config edit") {
		t.Errorf("fix = %q", c.Fix)
	}
}

// TestDoctorPromptIndex: an index that disagrees with kube.yaml (a hand edit)
// or is missing while clusters exist warns with `kube status` as the fix; an
// index in step is ok. doctor never rewrites it.
func TestDoctorPromptIndex(t *testing.T) {
	stubProbe(t, "v1.30.2", nil)
	ta := doctorApp(t, "")
	ta.seed(t, []string{"dev-us", "prod-eu"}, "dev-us")
	c := wantCheck(t, docChecks(t, ta), "warn", "the prompt index is missing")
	if c.Fix != "run: kube status" {
		t.Errorf("fix = %q", c.Fix)
	}
	ta.refreshPromptIndex()
	wantCheck(t, docChecks(t, ta), "ok", "the prompt index is up to date")
	// a hand edit: dev-us becomes production
	reg, err := os.ReadFile(ta.registry)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(ta.registry, []byte(strings.Replace(string(reg), "  production: false\n", "", 1)), 0o600); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(promptIndexPath(ta.StateDir))
	if err != nil {
		t.Fatal(err)
	}
	c = wantCheck(t, docChecks(t, ta), "warn", "the prompt index is out of date")
	if c.Fix != "run: kube status" {
		t.Errorf("fix = %q", c.Fix)
	}
	after, _ := os.ReadFile(promptIndexPath(ta.StateDir))
	if string(after) != string(before) {
		t.Errorf("doctor rewrote the prompt index")
	}
}

// TestDoctorManyClusters: 250 broken clusters stay within DoctorMaxChecks and
// the answer limit, end the cluster part with a `more` check that carries the
// error status, and keep the checks after the clusters.
func TestDoctorManyClusters(t *testing.T) {
	stubProbe(t, "v1.30.2", nil)
	ta := doctorApp(t, "")
	var b strings.Builder
	b.WriteString("schema: 1\nclusters:\n")
	for i := range 250 {
		fmt.Fprintf(&b, "- name: c%03d\n  kubeconfig: %s/kc/c%03d-%s.yaml\n  context: c\n", i, ta.home, i, strings.Repeat("x", 40))
	}
	if err := os.WriteFile(ta.registry, []byte(b.String()), 0o600); err != nil {
		t.Fatal(err)
	}
	cs := docChecks(t, ta)
	checkDoctorSize(t, cs)
	data, err := json.Marshal(protocol.DoctorResult{Checks: cs})
	if err != nil {
		t.Fatal(err)
	}
	if len(data) > protocol.DoctorAnswerLimit {
		t.Errorf("answer of %d bytes, limit %d", len(data), protocol.DoctorAnswerLimit)
	}
	c := wantCheck(t, cs, "error", "more cluster checks not shown")
	if c.Fix == "" {
		t.Errorf("the more check has no fix")
	}
	wantCheck(t, cs, "ok", "kubectl v1.30.2")
}

// TestDoctorEntrypoint: Doctor builds its App from the process environment
// and refuses without HOME or MW_ADDON_CONFIG.
func TestDoctorEntrypoint(t *testing.T) {
	stubProbe(t, "v1.30.2", nil)
	t.Setenv("HOME", t.TempDir())
	t.Setenv("KUBERC", "")
	ctx := addonsdk.Context{AddonConfig: filepath.Join(t.TempDir(), "kube.yaml")}
	cs, err := Doctor(ctx)
	if err != nil {
		t.Fatal(err)
	}
	wantCheck(t, cs, "ok", "kube.yaml: no clusters yet")
	t.Setenv("HOME", "")
	if _, err := Doctor(ctx); err == nil {
		t.Errorf("Doctor without HOME did not fail")
	}
}

// TestDoctorProbeRuns: the probe runs the kubectl lookKubectl finds with
// `version --client -o json` and reads its version; a kubectl that hangs is
// cut at the timeout and one that fails reports only its exit status. The
// kubectl here is a fake script, never the host's.
func TestDoctorProbeRuns(t *testing.T) {
	dir := t.TempDir()
	fake := func(name, body string) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte("#!/bin/sh\n"+body), 0o700); err != nil {
			t.Fatal(err)
		}
		return p
	}
	oldL, oldT := lookKubectl, kubectlProbeTimeout
	t.Cleanup(func() { lookKubectl, kubectlProbeTimeout = oldL, oldT })
	kubectlProbeTimeout = 300 * time.Millisecond
	probe := func(path string) (string, error) {
		lookKubectl = func() (string, error) { return path, nil }
		ctx, cancel := context.WithTimeout(context.Background(), kubectlProbeTimeout)
		defer cancel()
		return kubectlVersion(ctx)
	}
	ok := fake("ok", `[ "$*" = "version --client -o json" ] || exit 7
echo '{"clientVersion":{"gitVersion":"v1.34.1"}}'
`)
	if v, err := probe(ok); err != nil || v != "v1.34.1" {
		t.Errorf("probe = %q, %v", v, err)
	}
	if _, err := probe(fake("fail", "echo secret-output >&2; exit 3\n")); err == nil || err.Error() != "exit status 3" {
		t.Errorf("failing probe err = %v", err)
	}
	start := time.Now()
	if _, err := probe(fake("hang", "exec sleep 5\n")); err == nil || !strings.HasPrefix(err.Error(), "timed out after") {
		t.Errorf("hanging probe err = %v", err)
	}
	if d := time.Since(start); d > 2*time.Second {
		t.Errorf("hanging probe took %s", d)
	}
	lookKubectl = func() (string, error) { return "", errors.New("nope") }
	if _, err := kubectlVersion(context.Background()); err == nil || err.Error() != "not on PATH" {
		t.Errorf("missing kubectl err = %v", err)
	}
}

// TestDoctorLineWidth: the checks no other doctor test reaches also fit a
// doctor line (docChecks checks the width): a state.json that does not
// parse, a kubeconfig that cannot be read, and realistic names in the
// pinned and drift notes.
func TestDoctorLineWidth(t *testing.T) {
	stubProbe(t, "v1.30.2", nil)
	ta := doctorApp(t, "")
	ta.seed(t, []string{"dev-us", "prod-eu"}, "dev-us")
	state := statePath(ta.StateDir)
	if err := os.MkdirAll(filepath.Dir(state), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(state, []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	unreadable := filepath.Join(ta.home, "kc", "staging-eu.yaml")
	if err := os.Mkdir(unreadable, 0o700); err != nil {
		t.Fatal(err)
	}
	pinned := ta.writeKC(t, "prod-admin.yaml", kubeconfigBody("dev", "admin", "dev"))
	drift := ta.writeKC(t, "prod-ap.yaml", kubeconfigBody("dev", "admin", "dev"))
	reg := ta.readReg(t) +
		"- name: staging-eu\n  kubeconfig: " + unreadable + "\n  context: staging-eu\n" +
		"- name: prod-admin\n  kubeconfig: " + pinned + "\n  context: admin\n  pinned: true\n" +
		"- name: prod-ap\n  kubeconfig: " + drift + "\n  context: admin\n"
	if err := os.WriteFile(ta.registry, []byte(reg), 0o600); err != nil {
		t.Fatal(err)
	}
	cs := docChecks(t, ta)
	wantCheck(t, cs, "warn", "state.json does not parse; the global cluster is unclear")
	wantCheck(t, cs, "error", "cluster staging-eu: cannot read ~/kc/staging-eu.yaml (not a regular file)")
	wantCheck(t, cs, "ok", "cluster prod-admin is pinned to context admin; helm, k9s, scripts use dev")
	wantCheck(t, cs, "warn", "cluster prod-ap: file selects context dev, not admin; treated as production")
}
