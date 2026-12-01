package kubeaddon

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// readIndex returns the prompt index of ta ("" and false when it is absent).
func readIndex(t *testing.T, ta *testApp) (string, bool) {
	t.Helper()
	data, err := os.ReadFile(promptIndexPath(ta.StateDir))
	if errors.Is(err, os.ErrNotExist) {
		return "", false
	}
	if err != nil {
		t.Fatal(err)
	}
	return string(data), true
}

// indexLine is one index line for a cluster seeded by ta.seed.
func indexLine(ta *testApp, name, prod, color, global string) string {
	return name + "\t" + prod + "\t" + color + "\t" + global + "\t" + filepath.Join(ta.home, "kc", name+".yaml") + "\n"
}

// TestPromptIndexTracer (D-27, T-05-32): every registry edit rewrites the
// index under the prompt lock, so `kube prod on` shows in the very next
// prompt without a switch; kc and kube status heal a deleted index.
func TestPromptIndexTracer(t *testing.T) {
	ta := globalApp(t)
	ta.Ctx.CommandID = "kube"
	stubConfirm(t, false, false)
	if code := ta.prodCluster([]string{"on", "dev-us"}); code != 0 {
		t.Fatalf("prod on = %d\nstderr: %s", code, ta.err.String())
	}
	want := indexLine(ta, "dev-us", "1", "-", "0") + indexLine(ta, "stage", "0", "-", "0") + indexLine(ta, "prod-eu", "1", "-", "0")
	if got, ok := readIndex(t, ta); !ok || got != want {
		t.Fatalf("index after prod on = %q (present %v), want %q", got, ok, want)
	}
	if _, err := os.Stat(promptLockPath(ta.StateDir)); err != nil {
		t.Errorf("the edit did not take the prompt lock: %v", err)
	}
	if code := ta.prodCluster([]string{"off", "dev-us", "--yes"}); code != 0 {
		t.Fatalf("prod off --yes = %d\nstderr: %s", code, ta.err.String())
	}
	if got, _ := readIndex(t, ta); !strings.HasPrefix(got, indexLine(ta, "dev-us", "0", "-", "0")) {
		t.Errorf("index after prod off = %q", got)
	}

	for _, run := range []struct {
		name string
		fn   func() int
	}{
		{"kc", func() int { ta.Ctx.CommandID = "switch"; return ta.switchCluster([]string{"stage"}) }},
		{"kc --global", func() int { ta.Ctx.CommandID = "switch"; return ta.switchCluster([]string{"stage", "--global"}) }},
		{"kc --unset", func() int { ta.Ctx.CommandID = "switch"; return ta.switchCluster([]string{"--unset"}) }},
		{"kube status", func() int { ta.Ctx.CommandID = "kube"; return ta.kube([]string{"status"}) }},
	} {
		_ = os.Remove(promptIndexPath(ta.StateDir))
		if code := run.fn(); code != 0 {
			t.Fatalf("%s = %d\nstderr: %s", run.name, code, ta.err.String())
		}
		got, ok := readIndex(t, ta)
		if !ok || !strings.Contains(got, "\nstage\t0\t-\t") {
			t.Errorf("%s did not rewrite the index: %q (present %v)", run.name, got, ok)
		}
	}
	// After kc stage --global the index marks stage as the global cluster.
	if got, _ := readIndex(t, ta); !strings.Contains(got, indexLine(ta, "stage", "0", "-", "1")) {
		t.Errorf("index after the global switch = %q, want stage global", got)
	}
	if strings.Contains(ta.err.String(), "prompt index") {
		t.Errorf("a healthy state dir warned: %q", ta.err.String())
	}
}

// TestPromptIndexWriteFailure (T-05-32): when the index cannot be written the
// edit still happens, one warning names `kube status`, and the old index is
// not left behind (removed, or emptied when the folder refuses even that), so
// the prompt falls back to unknown.
func TestPromptIndexWriteFailure(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root writes into a read-only folder")
	}
	ta := globalApp(t)
	ta.Ctx.CommandID = "kube"
	stubConfirm(t, false, false)
	if code := ta.prodCluster([]string{"on", "dev-us"}); code != 0 {
		t.Fatalf("prod on = %d", code)
	}
	dir := filepath.Join(ta.StateDir, "kube")
	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })
	ta.err.Reset()
	if code := ta.prodCluster([]string{"off", "dev-us", "--yes"}); code != 0 {
		t.Fatalf("prod off --yes with a read-only state dir = %d\nstderr: %s", code, ta.err.String())
	}
	if !strings.Contains(ta.readReg(t), "production: false") {
		t.Errorf("the edit did not happen:\n%s", ta.readReg(t))
	}
	if !strings.Contains(ta.err.String(), "prompt index not updated; run 'kube status' to retry") {
		t.Errorf("stderr lacks the index warning: %q", ta.err.String())
	}
	checkWidth(t, ta)
	if got, ok := readIndex(t, ta); ok && got != "" {
		t.Errorf("the old index was left behind: %q", got)
	}

	// kube status heals it once the folder is writable again.
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	statusOut(t, ta)
	if got, _ := readIndex(t, ta); !strings.HasPrefix(got, indexLine(ta, "dev-us", "0", "-", "0")) {
		t.Errorf("index after kube status = %q", got)
	}
}
