package kubeaddon

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// readReg returns kube.yaml's text ("" when it does not exist).
func (ta *testApp) readReg(t *testing.T) string {
	t.Helper()
	data, err := os.ReadFile(ta.registry)
	if errors.Is(err, os.ErrNotExist) {
		return ""
	}
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// stubGetwd makes dir the working directory a relative FILE is joined to.
func stubGetwd(t *testing.T, dir string) {
	t.Helper()
	old := getwd
	getwd = func() (string, error) { return dir, nil }
	t.Cleanup(func() { getwd = old })
}

// stubConfirm answers the y/N question with yes and haveTTY and counts the
// calls.
func stubConfirm(t *testing.T, yes, haveTTY bool) *int {
	t.Helper()
	calls := 0
	old := confirmFn
	confirmFn = func(prompt string) (bool, bool) {
		calls++
		if !strings.Contains(prompt, "[y/N]") {
			t.Errorf("confirm prompt %q lacks [y/N]", prompt)
		}
		return yes, haveTTY
	}
	t.Cleanup(func() { confirmFn = old })
	return &calls
}

// checkWidth fails for a stderr line over 80 columns that does not hold the
// temp home (a path the test cannot keep short).
func checkWidth(t *testing.T, ta *testApp) {
	t.Helper()
	for _, line := range strings.Split(strings.TrimRight(ta.err.String(), "\n"), "\n") {
		if len([]rune(line)) > 80 && !strings.Contains(line, ta.home) {
			t.Errorf("line over 80 columns: %q", line)
		}
	}
}

// TestManageOverview: kube with no verb prints the overview on stderr and
// exits 2; a help word prints it on stdout and exits 0; an unknown verb is the
// three-line usage error.
func TestManageOverview(t *testing.T) {
	ta := newTestApp(t)
	if code := ta.kube(nil); code != 2 {
		t.Errorf("kube with no verb = %d, want 2", code)
	}
	for _, want := range []string{"add", "ls", "prod", "usage: kube"} {
		if !strings.Contains(ta.err.String(), want) {
			t.Errorf("overview lacks %q:\n%s", want, ta.err.String())
		}
	}
	if ta.out.Len() != 0 {
		t.Errorf("the no-verb overview wrote stdout: %q", ta.out.String())
	}
	checkWidth(t, ta)
	for _, w := range []string{"help", "-h", "--help"} {
		ta = newTestApp(t)
		if code := ta.kube([]string{w}); code != 0 || !strings.Contains(ta.out.String(), "prod") {
			t.Errorf("kube %s = %d, stdout %q", w, code, ta.out.String())
		}
	}
	ta = newTestApp(t)
	if code := ta.kube([]string{"frobnicate"}); code != 2 || !strings.Contains(ta.err.String(), `unknown verb "frobnicate"`) {
		t.Errorf("kube frobnicate = %d, stderr %q", code, ta.err.String())
	}
}

// TestAddRefusesControlCharacters (T-05-05): a FILE or --context with a
// newline or tab is refused before anything is read or written.
func TestAddRefusesControlCharacters(t *testing.T) {
	for _, args := range [][]string{
		{"dev", "kc/a\nb.yaml"},
		{"dev", "kc/a\tb.yaml"},
		{"dev", "/abs/a\x1bb.yaml"},
		{"dev", "kc/dev.yaml", "--context", "a\nb"},
	} {
		ta := newTestApp(t)
		ta.writeKC(t, "dev.yaml", kubeconfigBody("dev", "dev"))
		stubGetwd(t, ta.home)
		if code := ta.addCluster(args); code != 1 {
			t.Errorf("add %q = %d, want 1", args, code)
		}
		if !strings.Contains(ta.err.String(), "control character") {
			t.Errorf("add %q: stderr %q lacks the reason", args, ta.err.String())
		}
		if got := ta.readReg(t); got != "" {
			t.Errorf("add %q wrote kube.yaml:\n%s", args, got)
		}
	}
}

// TestAddRelative (D-02): a relative FILE is made absolute against the working
// directory and cleaned; the server comes from the file; the entry is
// production (no key) and the message says how to turn that off.
func TestAddRelative(t *testing.T) {
	ta := newTestApp(t)
	kc := ta.writeKC(t, "dev-us.yaml", kubeconfigBody("dev-us", "dev-us"))
	stubGetwd(t, filepath.Join(ta.home, "work"))
	if code := ta.addCluster([]string{"dev-us", "../kc/./dev-us.yaml"}); code != 0 {
		t.Fatalf("add = %d\nstderr:\n%s", code, ta.err.String())
	}
	r, err := LoadRegistry(ta.registry)
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Clusters) != 1 {
		t.Fatalf("got %d clusters", len(r.Clusters))
	}
	c := r.Clusters[0]
	if c.Kubeconfig != kc || c.Context != "dev-us" || c.Server != "https://api.dev-us.example.test" || c.Pinned || !c.IsProduction() {
		t.Errorf("stored %+v", c)
	}
	if strings.Contains(ta.readReg(t), "production") {
		t.Errorf("a new entry has a production key:\n%s", ta.readReg(t))
	}
	if want := "added dev-us (production; 'kube prod off dev-us' if it is not)"; !strings.Contains(ta.err.String(), want) {
		t.Errorf("stderr %q lacks %q", ta.err.String(), want)
	}
	checkWidth(t, ta)
}

// TestAddContext (D-17): --context registers that context and pins it, so one
// file serves two names; a file with no current-context needs --context; an
// unknown context, an unreadable file, a non-kubeconfig and a bad name are
// refused without a write.
func TestAddContext(t *testing.T) {
	ta := newTestApp(t)
	shared := ta.writeKC(t, "shared.yaml", kubeconfigBody("", "dev", "prod"))
	for _, c := range [][]string{{"shared-dev", "dev"}, {"shared-prod", "prod"}} {
		if code := ta.addCluster([]string{c[0], shared, "--context", c[1]}); code != 0 {
			t.Fatalf("add %s = %d\nstderr:\n%s", c[0], code, ta.err.String())
		}
	}
	r, err := LoadRegistry(ta.registry)
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Clusters) != 2 || !r.Clusters[0].Pinned || !r.Clusters[1].Pinned || r.Clusters[1].Context != "prod" || r.Clusters[1].Server != "https://api.prod.example.test" {
		t.Errorf("registry = %+v", r.Clusters)
	}
	before := ta.readReg(t)

	notKC := ta.writeKC(t, "notes.yaml", "- just\n- a list\n")
	dir := filepath.Join(ta.home, "kc")
	for _, c := range []struct {
		args []string
		code int
		want string
	}{
		{[]string{"other", shared}, 1, "--context"},
		{[]string{"other", shared, "--context", "nosuch"}, 1, `context "nosuch" is not in`},
		{[]string{"other", filepath.Join(dir, "absent.yaml")}, 1, "cannot read"},
		{[]string{"other", dir}, 1, "cannot read"},
		{[]string{"other", notKC}, 1, "not a kubeconfig"},
		{[]string{"Bad_Name", shared, "--context", "dev"}, 2, "invalid name"},
	} {
		ta.err.Reset()
		if code := ta.addCluster(c.args); code != c.code || !strings.Contains(ta.err.String(), c.want) {
			t.Errorf("add %q = %d, stderr %q; want %d and %q", c.args, code, ta.err.String(), c.code, c.want)
		}
		checkWidth(t, ta)
	}
	if got := ta.readReg(t); got != before {
		t.Errorf("a refused add changed kube.yaml:\n%s", got)
	}
}

// TestAddReplace (D-06, T-05-06): re-adding a name updates its target in
// place, keeps its color and policy, and drops its production key, saying the
// cluster is production again.
func TestAddReplace(t *testing.T) {
	ta := newTestApp(t)
	ta.seed(t, []string{"dev-us"}, "dev-us")
	body := ta.readReg(t) + "  color: yellow\n  policy:\n    delete: block\n"
	if err := os.WriteFile(ta.registry, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	moved := ta.writeKC(t, "moved/dev-us.yaml", kubeconfigBody("dev-us", "dev-us"))
	if code := ta.addCluster([]string{"dev-us", moved}); code != 0 {
		t.Fatalf("re-add = %d\nstderr:\n%s", code, ta.err.String())
	}
	if !strings.Contains(ta.err.String(), "production again") {
		t.Errorf("stderr %q lacks production again", ta.err.String())
	}
	r, err := LoadRegistry(ta.registry)
	if err != nil {
		t.Fatal(err)
	}
	c := r.Clusters[0]
	if len(r.Clusters) != 1 || c.Kubeconfig != moved || !c.IsProduction() || c.Production != nil || c.Color != "yellow" || c.Policy["delete"] != "block" {
		t.Errorf("after re-add: %+v", r.Clusters)
	}
	checkWidth(t, ta)
}

// TestProd (T-05-06): prod on writes production: true; prod off asks y/N and
// writes production: false only on yes; no terminal without --yes refuses and
// --yes never asks; an unknown name or mode is refused.
func TestProd(t *testing.T) {
	t.Run("off no terminal", func(t *testing.T) {
		ta := newTestApp(t)
		ta.seed(t, []string{"dev-us"})
		before := ta.readReg(t)
		calls := stubConfirm(t, false, false)
		if code := ta.prodCluster([]string{"off", "dev-us"}); code != 1 {
			t.Errorf("prod off without a terminal = %d, want 1", code)
		}
		if *calls != 1 || ta.readReg(t) != before || !strings.Contains(ta.err.String(), "--yes") {
			t.Errorf("calls %d, stderr %q, file changed %v", *calls, ta.err.String(), ta.readReg(t) != before)
		}
		checkWidth(t, ta)
	})
	t.Run("off said no", func(t *testing.T) {
		ta := newTestApp(t)
		ta.seed(t, []string{"dev-us"})
		before := ta.readReg(t)
		stubConfirm(t, false, true)
		if code := ta.prodCluster([]string{"off", "dev-us"}); code != 1 || ta.readReg(t) != before {
			t.Errorf("prod off answered no = %d, file changed %v", code, ta.readReg(t) != before)
		}
	})
	t.Run("off said yes", func(t *testing.T) {
		ta := newTestApp(t)
		ta.seed(t, []string{"dev-us"})
		stubConfirm(t, true, true)
		if code := ta.prodCluster([]string{"off", "dev-us"}); code != 0 || !strings.Contains(ta.readReg(t), "production: false") {
			t.Errorf("prod off answered yes = %d\n%s", code, ta.readReg(t))
		}
	})
	t.Run("off --yes", func(t *testing.T) {
		ta := newTestApp(t)
		ta.seed(t, []string{"dev-us"})
		calls := stubConfirm(t, false, false)
		if code := ta.prodCluster([]string{"off", "dev-us", "--yes"}); code != 0 || *calls != 0 || !strings.Contains(ta.readReg(t), "production: false") {
			t.Errorf("prod off --yes = %d, asked %d times\n%s", code, *calls, ta.readReg(t))
		}
	})
	t.Run("on", func(t *testing.T) {
		ta := newTestApp(t)
		ta.seed(t, []string{"dev-us"}, "dev-us")
		calls := stubConfirm(t, false, false)
		if code := ta.prodCluster([]string{"on", "dev-us"}); code != 0 || *calls != 0 || !strings.Contains(ta.readReg(t), "production: true") {
			t.Errorf("prod on = %d, asked %d times\n%s", code, *calls, ta.readReg(t))
		}
	})
	t.Run("refused", func(t *testing.T) {
		for _, c := range []struct {
			args []string
			code int
		}{
			{[]string{"off", "nosuch", "--yes"}, 1},
			{[]string{"maybe", "dev-us"}, 2},
			{[]string{"off"}, 2},
		} {
			ta := newTestApp(t)
			ta.seed(t, []string{"dev-us"})
			before := ta.readReg(t)
			if code := ta.prodCluster(c.args); code != c.code || ta.readReg(t) != before {
				t.Errorf("prod %q = %d (want %d), file changed %v", c.args, code, c.code, ta.readReg(t) != before)
			}
		}
	})
}

// TestManageLs: the table has NAME, PROD, CONTEXT, SERVER and KUBECONFIG; a
// missing kubeconfig gets the warn mark and a fix-it line; an empty registry
// prints the add hint and exits 0.
func TestManageLs(t *testing.T) {
	ta := newTestApp(t)
	if code := ta.listClusters(nil); code != 0 || !strings.Contains(ta.err.String(), "kube add NAME FILE") {
		t.Errorf("ls on an empty registry = %d, stderr %q", code, ta.err.String())
	}

	ta = newTestApp(t)
	ta.seed(t, []string{"dev-us", "prod-eu"}, "dev-us")
	if err := os.Remove(filepath.Join(ta.home, "kc", "prod-eu.yaml")); err != nil {
		t.Fatal(err)
	}
	if code := ta.listClusters(nil); code != 0 {
		t.Fatalf("ls = %d\nstderr:\n%s", code, ta.err.String())
	}
	lines := strings.Split(strings.TrimRight(ta.out.String(), "\n"), "\n")
	if len(lines) != 3 {
		t.Fatalf("ls printed %d lines:\n%s", len(lines), ta.out.String())
	}
	for i, want := range [][]string{
		{"NAME", "PROD", "CONTEXT", "SERVER", "KUBECONFIG"},
		{"dev-us", "-", "dev-us", "https://api.dev-us.example.test", "~/kc/dev-us.yaml"},
		{"!", "prod-eu", "PROD", "prod-eu", "https://api.prod-eu.example.test", "~/kc/prod-eu.yaml"},
	} {
		if got := strings.Fields(lines[i]); strings.Join(got, " ") != strings.Join(want, " ") {
			t.Errorf("line %d = %q, want fields %q", i, lines[i], want)
		}
	}
	if !strings.Contains(ta.err.String(), "kube add NAME NEWPATH") {
		t.Errorf("stderr %q lacks the fix-it line", ta.err.String())
	}
	if code := ta.listClusters([]string{"extra"}); code != 2 {
		t.Errorf("ls extra = %d, want 2", code)
	}
}
