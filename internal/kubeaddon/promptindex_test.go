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

// TestPromptIndexBytes (T-05-33): the index layout is pinned byte for byte:
// registry order, prod 1 unless production: false, - for no color, global 1
// only for the cluster state.json names while ~/.kube/config is its file,
// the path last; the file is 0600 in a 0700 folder.
func TestPromptIndexBytes(t *testing.T) {
	home := t.TempDir()
	state := filepath.Join(home, "state")
	a, b := filepath.Join(home, "kc", "a.yaml"), filepath.Join(home, "kc", "b.yaml")
	for _, p := range []string{a, b} {
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("kind: Config\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.MkdirAll(filepath.Join(home, ".kube"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(b, globalConfig(home)); err != nil {
		t.Fatal(err)
	}
	off := false
	reg := Registry{Schema: 1, Clusters: []Cluster{
		{Name: "prod-eu", Kubeconfig: a, Context: "prod-eu"},
		{Name: "stage", Kubeconfig: b, Context: "stage", Production: &off, Color: "yellow"},
	}}
	if err := writePromptIndex(state, reg, State{Version: 1, Global: "stage"}, home); err != nil {
		t.Fatalf("writePromptIndex: %v", err)
	}
	want := "prod-eu\t1\t-\t0\t" + a + "\n" + "stage\t0\tyellow\t1\t" + b + "\n"
	got, err := os.ReadFile(promptIndexPath(state))
	if err != nil || string(got) != want {
		t.Fatalf("index = %q (%v), want %q", got, err, want)
	}
	wantMode(t, promptIndexPath(state), 0o600)
	wantMode(t, filepath.Join(state, "kube"), 0o700)

	// state.json naming the other cluster, or a link elsewhere: nobody is global.
	for _, st := range []State{{Version: 1, Global: "prod-eu"}, {Version: 1}} {
		if err := writePromptIndex(state, reg, st, home); err != nil {
			t.Fatal(err)
		}
		if got, _ := os.ReadFile(promptIndexPath(state)); strings.Contains(string(got), "\t1\t"+b) {
			t.Errorf("state %+v: stage marked global: %q", st, got)
		}
	}
	// An entry whose path holds a tab or a newline never reaches the index.
	bad := Registry{Schema: 1, Clusters: []Cluster{{Name: "x", Kubeconfig: "/k/a\tb", Context: "x"}, {Name: "y", Kubeconfig: "/k/a\nb", Context: "y"}}}
	if err := writePromptIndex(state, bad, State{}, home); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(promptIndexPath(state)); len(got) != 0 {
		t.Errorf("index of hostile paths = %q, want empty", got)
	}
}

// TestPromptIndexWriteRemovesOld (T-05-32): a failed write drops the old
// index (removed, or emptied when the folder refuses the removal) and
// returns the error.
func TestPromptIndexWriteRemovesOld(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root writes into a read-only folder")
	}
	state := t.TempDir()
	reg := Registry{Schema: 1, Clusters: []Cluster{{Name: "dev-us", Kubeconfig: "/k/dev-us.yaml", Context: "dev-us"}}}
	if err := writePromptIndex(state, reg, State{}, t.TempDir()); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(state, "kube")
	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })
	off := false
	reg.Clusters[0].Production = &off
	if err := writePromptIndex(state, reg, State{}, t.TempDir()); err == nil {
		t.Fatal("a write into a read-only folder succeeded")
	}
	if got, err := os.ReadFile(promptIndexPath(state)); err == nil && len(got) != 0 {
		t.Errorf("the old index stayed: %q", got)
	}
	// A folder that allows the removal loses the file entirely.
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(promptIndexPath(state), []byte("old\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	dropPromptIndex(state)
	if _, err := os.Lstat(promptIndexPath(state)); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("dropPromptIndex left the file: %v", err)
	}
}

// TestColor (D-16): kube color stores one of the six colors or removes the
// key for none, rewriting the index in the same edit; an unknown color is a
// usage error listing the six; a production cluster is said to stay red; an
// unknown name exits 1.
func TestColor(t *testing.T) {
	ta := globalApp(t)
	ta.Ctx.CommandID = "kube"
	if code := ta.kube([]string{"color", "stage", "yellow"}); code != 0 {
		t.Fatalf("color stage yellow = %d\nstderr: %s", code, ta.err.String())
	}
	if !strings.Contains(ta.readReg(t), "  color: yellow\n") {
		t.Errorf("kube.yaml lacks color: yellow:\n%s", ta.readReg(t))
	}
	if got, _ := readIndex(t, ta); !strings.Contains(got, indexLine(ta, "stage", "0", "yellow", "0")) {
		t.Errorf("index after color = %q", got)
	}
	if !strings.Contains(ta.err.String(), "stage shows in yellow in the prompt") || strings.Contains(ta.err.String(), "red") {
		t.Errorf("stderr = %q", ta.err.String())
	}

	ta.err.Reset()
	if code := ta.kube([]string{"color", "stage", "none"}); code != 0 {
		t.Fatalf("color stage none = %d\nstderr: %s", code, ta.err.String())
	}
	if strings.Contains(ta.readReg(t), "color") {
		t.Errorf("color none kept the key:\n%s", ta.readReg(t))
	}
	if got, _ := readIndex(t, ta); !strings.Contains(got, indexLine(ta, "stage", "0", "-", "0")) {
		t.Errorf("index after color none = %q", got)
	}

	ta.err.Reset()
	if code := ta.kube([]string{"color", "prod-eu", "green"}); code != 0 {
		t.Fatalf("color prod-eu green = %d\nstderr: %s", code, ta.err.String())
	}
	if !strings.Contains(ta.err.String(), "prod-eu is production: the prompt shows it in red") {
		t.Errorf("a production cluster's color did not say it stays red: %q", ta.err.String())
	}
	if !strings.Contains(ta.readReg(t), "  color: green\n") {
		t.Errorf("kube.yaml lacks color: green:\n%s", ta.readReg(t))
	}
	checkWidth(t, ta)

	for _, c := range []struct {
		args []string
		code int
		want []string
	}{
		{[]string{"color", "stage", "pink"}, 2, []string{`unknown color "pink"`, "red|green|yellow|blue|magenta|cyan|none"}},
		{[]string{"color", "nosuch", "red"}, 1, []string{`no cluster "nosuch"; see: kube ls`}},
		{[]string{"color", "stage"}, 2, []string{"usage:"}},
	} {
		ta.err.Reset()
		before := ta.readReg(t)
		if code := ta.kube(c.args); code != c.code {
			t.Errorf("kube %q = %d, want %d", c.args, code, c.code)
		}
		for _, w := range c.want {
			if !strings.Contains(ta.err.String(), w) {
				t.Errorf("kube %q: stderr lacks %q: %q", c.args, w, ta.err.String())
			}
		}
		if ta.readReg(t) != before {
			t.Errorf("kube %q changed kube.yaml", c.args)
		}
		checkWidth(t, ta)
	}
}
