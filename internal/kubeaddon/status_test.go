package kubeaddon

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// statusOut runs `kube status` and returns its stdout; it fails on a non-zero
// exit or a stdout line over 80 columns.
func statusOut(t *testing.T, ta *testApp) string {
	t.Helper()
	ta.out.Reset()
	ta.err.Reset()
	ta.Ctx.CommandID = "kube"
	if code := ta.kube([]string{"status"}); code != 0 {
		t.Fatalf("kube status = %d\nstderr: %s", code, ta.err.String())
	}
	for _, line := range strings.Split(strings.TrimRight(ta.out.String(), "\n"), "\n") {
		if n := len([]rune(line)); n > 80 {
			t.Errorf("status line over 80 columns (%d): %q", n, line)
		}
	}
	return ta.out.String()
}

func wantLine(t *testing.T, out, line string) {
	t.Helper()
	for _, l := range strings.Split(out, "\n") {
		if l == line {
			return
		}
	}
	t.Errorf("status lacks the line %q:\n%s", line, out)
}

// TestStatusTerminal: the terminal line names the registered cluster of a
// single KUBECONFIG (PROD marked), follows global without one, and treats an
// unregistered file or a list as production.
func TestStatusTerminal(t *testing.T) {
	ta := globalApp(t)
	ta.env["KUBECONFIG"] = filepath.Join(ta.home, "kc", "dev-us.yaml")
	wantLine(t, statusOut(t, ta), "this terminal: dev-us")
	ta.env["KUBECONFIG"] = filepath.Join(ta.home, "kc", "prod-eu.yaml")
	wantLine(t, statusOut(t, ta), "this terminal: prod-eu (PROD)")
	ta.env["KUBECONFIG"] = ""
	wantLine(t, statusOut(t, ta), "this terminal: follows global")

	other := ta.writeKC(t, "other.yaml", kubeconfigBody("x", "x"))
	ta.env["KUBECONFIG"] = other
	wantLine(t, statusOut(t, ta), "this terminal: unregistered KUBECONFIG (treated as production)")
	ta.env["KUBECONFIG"] = filepath.Join(ta.home, "kc", "dev-us.yaml") + ":" + other
	wantLine(t, statusOut(t, ta), "this terminal: unregistered KUBECONFIG (treated as production)")
}

// TestStatusGlobal: the global line names the registered cluster ~/.kube/config
// points at, says none when nothing is there, and calls a real file or an
// unregistered link not managed (treated as production).
func TestStatusGlobal(t *testing.T) {
	ta := globalApp(t)
	wantLine(t, statusOut(t, ta), "global: none")

	if _, _, err := globalSwitch(ta.StateDir, ta.home, Cluster{Name: "dev-us", Kubeconfig: filepath.Join(ta.home, "kc", "dev-us.yaml")}); err != nil {
		t.Fatal(err)
	}
	wantLine(t, statusOut(t, ta), "global: dev-us")
	if _, _, err := globalSwitch(ta.StateDir, ta.home, Cluster{Name: "prod-eu", Kubeconfig: filepath.Join(ta.home, "kc", "prod-eu.yaml")}); err != nil {
		t.Fatal(err)
	}
	wantLine(t, statusOut(t, ta), "global: prod-eu (PROD)")

	cfg := filepath.Join(ta.home, ".kube", "config")
	own := ta.writeKC(t, "own.yaml", kubeconfigBody("own", "own"))
	_ = os.Remove(cfg)
	if err := os.Symlink(own, cfg); err != nil {
		t.Fatal(err)
	}
	out := statusOut(t, ta)
	wantLine(t, out, "global: ~/.kube/config is not managed (treated as production)")
	if !strings.Contains(out, "~/kc/own.yaml") {
		t.Errorf("status does not say where the unmanaged link points:\n%s", out)
	}

	_ = os.Remove(cfg)
	if err := os.Symlink(filepath.Join(ta.home, "gone.yaml"), cfg); err != nil {
		t.Fatal(err)
	}
	out = statusOut(t, ta)
	if !strings.Contains(out, "global: ~/.kube/config points at a missing file") {
		t.Errorf("a dangling link is not reported:\n%s", out)
	}

	_ = os.Remove(cfg)
	if err := os.WriteFile(cfg, []byte(kubeconfigBody("own", "own")), 0o600); err != nil {
		t.Fatal(err)
	}
	wantLine(t, statusOut(t, ta), "global: ~/.kube/config is not managed (treated as production)")
}

// TestStatusSharedFile: two entries over one kubeconfig file are told apart by
// the name the global switch recorded, and the terminal's by MW_KUBE_CLUSTER.
func TestStatusSharedFile(t *testing.T) {
	ta := globalApp(t)
	shared := ta.writeKC(t, "shared.yaml", kubeconfigBody("view", "view", "admin"))
	reg := "schema: 1\nclusters:\n" +
		"- name: team-view\n  kubeconfig: " + shared + "\n  context: view\n  production: false\n" +
		"- name: team-admin\n  kubeconfig: " + shared + "\n  context: admin\n  pinned: true\n"
	if err := os.WriteFile(ta.registry, []byte(reg), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := globalSwitch(ta.StateDir, ta.home, Cluster{Name: "team-admin", Kubeconfig: shared}); err != nil {
		t.Fatal(err)
	}
	wantLine(t, statusOut(t, ta), "global: team-admin (PROD)")
	if _, _, err := globalSwitch(ta.StateDir, ta.home, Cluster{Name: "team-view", Kubeconfig: shared}); err != nil {
		t.Fatal(err)
	}
	wantLine(t, statusOut(t, ta), "global: team-view")

	ta.env["KUBECONFIG"] = shared
	ta.env["MW_KUBE_CLUSTER"] = "team-admin"
	wantLine(t, statusOut(t, ta), "this terminal: team-admin (PROD)")
	ta.env["MW_KUBE_CLUSTER"] = ""
	wantLine(t, statusOut(t, ta), "this terminal: team-view")
}

// TestStatusPinnedNote (D-23): a pinned entry whose file's current-context is
// another context gets a note naming both and saying tools outside the
// wrapper use the file's own; an entry that agrees with its file gets none.
func TestStatusPinnedNote(t *testing.T) {
	ta := globalApp(t)
	shared := ta.writeKC(t, "shared.yaml", kubeconfigBody("view", "view", "admin"))
	reg := "schema: 1\nclusters:\n" +
		"- name: team-admin\n  kubeconfig: " + shared + "\n  context: admin\n  pinned: true\n" +
		"- name: dev-us\n  kubeconfig: " + filepath.Join(ta.home, "kc", "dev-us.yaml") + "\n  context: dev-us\n  pinned: true\n  production: false\n"
	if err := os.WriteFile(ta.registry, []byte(reg), 0o600); err != nil {
		t.Fatal(err)
	}
	ta.env["KUBECONFIG"] = shared
	out := statusOut(t, ta)
	for _, want := range []string{"team-admin is pinned to context admin", "current-context is view", "helm, k9s and scripts"} {
		if !strings.Contains(out, want) {
			t.Errorf("status lacks %q:\n%s", want, out)
		}
	}
	ta.env["KUBECONFIG"] = filepath.Join(ta.home, "kc", "dev-us.yaml")
	if out := statusOut(t, ta); strings.Contains(out, "pinned") {
		t.Errorf("a pinned entry that agrees with its file got a note:\n%s", out)
	}
}

// TestStatusNoOverrideWarning (D-19): a terminal on another cluster than the
// global one is normal; nothing warns about it.
func TestStatusNoOverrideWarning(t *testing.T) {
	ta := globalApp(t)
	if _, _, err := globalSwitch(ta.StateDir, ta.home, Cluster{Name: "prod-eu", Kubeconfig: filepath.Join(ta.home, "kc", "prod-eu.yaml")}); err != nil {
		t.Fatal(err)
	}
	ta.env["KUBECONFIG"] = filepath.Join(ta.home, "kc", "dev-us.yaml")
	out := statusOut(t, ta)
	wantLine(t, out, "this terminal: dev-us")
	wantLine(t, out, "global: prod-eu (PROD)")
	all := strings.ToLower(out + ta.err.String())
	for _, bad := range []string{"warn", "differ", "overrid", "mismatch"} {
		if strings.Contains(all, bad) {
			t.Errorf("status says %q about a terminal on another cluster:\n%s", bad, out+ta.err.String())
		}
	}
}

// TestStatusBadRegistry: an unusable kube.yaml warns once and knows no
// cluster, so a set KUBECONFIG is treated as production.
func TestStatusBadRegistry(t *testing.T) {
	ta := globalApp(t)
	if err := os.WriteFile(ta.registry, []byte("schema: 1\nclusters: [oops\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	ta.env["KUBECONFIG"] = filepath.Join(ta.home, "kc", "dev-us.yaml")
	out := statusOut(t, ta)
	wantLine(t, out, "this terminal: unregistered KUBECONFIG (treated as production)")
	if !strings.Contains(ta.err.String(), "kube.yaml cannot be read or is invalid") {
		t.Errorf("stderr lacks the registry warning: %q", ta.err.String())
	}
}

// TestStatusSanitizes: a control character in a context never reaches the
// terminal raw.
func TestStatusSanitizes(t *testing.T) {
	ta := globalApp(t)
	body := strings.ReplaceAll(kubeconfigBody("view", "view", "admin"), "current-context: view", "current-context: \"vi\\x1b[31mew\"")
	shared := ta.writeKC(t, "shared.yaml", body)
	reg := "schema: 1\nclusters:\n- name: team-admin\n  kubeconfig: " + shared + "\n  context: admin\n  pinned: true\n"
	if err := os.WriteFile(ta.registry, []byte(reg), 0o600); err != nil {
		t.Fatal(err)
	}
	ta.env["KUBECONFIG"] = shared
	out := statusOut(t, ta)
	if strings.Contains(out, "\x1b") {
		t.Errorf("status printed a raw escape:\n%q", out)
	}
	if !strings.Contains(out, "current-context is vi") {
		t.Errorf("the pinned note is missing, so nothing was sanitized:\n%q", out)
	}
}
