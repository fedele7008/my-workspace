package kubeaddon

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"my-workspace/pkg/addonsdk"
	"my-workspace/pkg/protocol"
)

// doctorApp is a testApp whose context carries the command names the core
// passes (kube, kc, kubectl unless names overrides them) and a state dir.
// Nothing here runs a real kubectl or touches the developer's ~/.kube.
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
	return ta
}

// docChecks runs the doctor of ta and returns its checks.
func docChecks(t *testing.T, ta *testApp) []protocol.DoctorCheck {
	t.Helper()
	return ta.doctor()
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
	c := wantCheck(t, cs, "error", "cluster gone: context gone is not in ~/kc/gone.yaml")
	if !strings.Contains(c.Fix, "kube add gone "+gone+" --context ") {
		t.Errorf("gone fix = %q", c.Fix)
	}
	c = wantCheck(t, cs, "warn", "cluster drift: its kubeconfig now selects context b, not a")
	if !strings.Contains(c.Message, "unknown target (production)") || !strings.Contains(c.Fix, "kube add drift "+drift) {
		t.Errorf("drift = %q | %q", c.Message, c.Fix)
	}
	wantCheck(t, cs, "ok", "cluster pinned is pinned to context a; its file's own current-context is b")
	c = wantCheck(t, cs, "warn", "cluster moved: context m now reaches https://api.m.example.test")
	if !strings.Contains(c.Fix, "kube add moved "+moved) {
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
