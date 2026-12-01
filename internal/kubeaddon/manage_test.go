package kubeaddon

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"my-workspace/internal/yamlio"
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

// TestVerbExamples: every kube verb's help examples start with the verb, so
// "kube add -h" prints runnable lines ("kube add dev-us ~/kc/dev-us.yaml").
func TestVerbExamples(t *testing.T) {
	for _, v := range verbs {
		spec := v.spec()
		if len(spec.Examples) == 0 {
			t.Errorf("%s: no examples", v.name)
		}
		for _, ex := range spec.Examples {
			if ex != v.name && !strings.HasPrefix(ex, v.name+" ") {
				t.Errorf("%s: example %q lacks the verb", v.name, ex)
			}
		}
	}
	ta := newTestApp(t)
	if code := ta.kube([]string{"add", "-h"}); code != 0 {
		t.Fatalf("kube add -h = %d", code)
	}
	if want := "  kube add dev-us ~/kc/dev-us.yaml\n"; !strings.Contains(ta.out.String(), want) {
		t.Errorf("kube add -h lacks %q:\n%s", want, ta.out.String())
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

// copyEnv is a config dir under a temp home and a kubeconfig source in it.
func copyEnv(t *testing.T) (cfg, src string) {
	t.Helper()
	home := t.TempDir()
	cfg = filepath.Join(home, "cfg")
	src = filepath.Join(home, "src.yaml")
	if err := os.WriteFile(src, []byte(kubeconfigBody("ops", "ops")), 0o600); err != nil {
		t.Fatal(err)
	}
	return cfg, src
}

// wantMode fails unless path has the permission bits want.
func wantMode(t *testing.T, path string, want os.FileMode) {
	t.Helper()
	fi, err := os.Lstat(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := fi.Mode().Perm(); got != want {
		t.Errorf("%s mode = %o, want %o", path, got, want)
	}
}

// TestCopyKubeconfig: a parsable source lands at <config>/kube/NAME.yaml with
// mode 0600 in a 0700 directory, byte for byte, and no temp file stays.
func TestCopyKubeconfig(t *testing.T) {
	cfg, src := copyEnv(t)
	dst, err := copyKubeconfig(src, cfg, "ops", false)
	if err != nil {
		t.Fatal(err)
	}
	if want := filepath.Join(cfg, "kube", "ops.yaml"); dst != want {
		t.Errorf("dst = %s, want %s", dst, want)
	}
	got, _ := os.ReadFile(dst)
	if string(got) != kubeconfigBody("ops", "ops") {
		t.Errorf("copy differs from the source:\n%s", got)
	}
	wantMode(t, dst, 0o600)
	wantMode(t, filepath.Join(cfg, "kube"), 0o700)
	ents, _ := os.ReadDir(filepath.Join(cfg, "kube"))
	if len(ents) != 1 {
		t.Errorf("kube dir holds %d entries, want only the copy", len(ents))
	}
}

// TestCopyRefusesUnparsable: a source that is not a kubeconfig, or cannot be
// read, is refused before the directory is even created (T-05-29).
func TestCopyRefusesUnparsable(t *testing.T) {
	cfg, src := copyEnv(t)
	if err := os.WriteFile(src, []byte("just: [notes\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := copyKubeconfig(src, cfg, "ops", false); err == nil || !strings.Contains(err.Error(), "not a kubeconfig") {
		t.Errorf("unparsable source: err = %v", err)
	}
	if _, err := copyKubeconfig(filepath.Join(filepath.Dir(src), "absent.yaml"), cfg, "ops", false); err == nil {
		t.Error("a missing source was copied")
	}
	if os.Geteuid() != 0 {
		// Root reads a 0000 file, so only a normal user can check this one.
		if err := os.WriteFile(src, []byte(kubeconfigBody("ops", "ops")), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(src, 0o000); err != nil {
			t.Fatal(err)
		}
		if _, err := copyKubeconfig(src, cfg, "ops", false); err == nil {
			t.Error("an unreadable source was copied")
		}
	}
	if _, err := os.Lstat(filepath.Join(cfg, "kube")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a refused copy created the directory: %v", err)
	}
}

// TestCopyRefusesUnowned: a destination that is already there is never
// replaced unless the caller owns it; any kind of file counts.
func TestCopyRefusesUnowned(t *testing.T) {
	cfg, src := copyEnv(t)
	dir := filepath.Join(cfg, "kube")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	dst := filepath.Join(dir, "ops.yaml")
	if err := os.WriteFile(dst, []byte("theirs\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, err := copyKubeconfig(src, cfg, "ops", false)
	if !errors.Is(err, errCopyExists) || !strings.Contains(err.Error(), dst+" exists; not overwriting it") {
		t.Errorf("unowned destination: err = %v", err)
	}
	if got, _ := os.ReadFile(dst); string(got) != "theirs\n" {
		t.Errorf("the unowned file changed: %q", got)
	}
	// A dangling symlink there is not replaced either.
	link := filepath.Join(dir, "lnk.yaml")
	if err := os.Symlink(filepath.Join(cfg, "nowhere"), link); err != nil {
		t.Fatal(err)
	}
	if _, err := copyKubeconfig(src, cfg, "lnk", false); !errors.Is(err, errCopyExists) {
		t.Errorf("dangling symlink destination: err = %v", err)
	}
	if _, err := copyKubeconfig(src, cfg, "lnk", true); err == nil {
		t.Error("an owned copy that is a symlink was replaced")
	}
	// The race window: a file that appears after the check is not clobbered.
	old := linkFn
	t.Cleanup(func() { linkFn = old })
	linkFn = func(o, n string) error {
		if err := os.WriteFile(n, []byte("raced\n"), 0o600); err != nil {
			return err
		}
		return os.Link(o, n)
	}
	if _, err := copyKubeconfig(src, cfg, "late", false); !errors.Is(err, errCopyExists) {
		t.Errorf("raced destination: err = %v", err)
	}
	if got, _ := os.ReadFile(filepath.Join(dir, "late.yaml")); string(got) != "raced\n" {
		t.Errorf("the raced file changed: %q", got)
	}
	ents, _ := os.ReadDir(dir)
	for _, e := range ents {
		if strings.Contains(e.Name(), ".tmp-") {
			t.Errorf("temp file left behind: %s", e.Name())
		}
	}
}

// TestCopyReplacesOwned: an owned copy is replaced in place by rename, mode
// 0600; a directory with looser bits is tightened to 0700; a symlinked or
// non-directory copies folder is refused.
func TestCopyReplacesOwned(t *testing.T) {
	cfg, src := copyEnv(t)
	dir := filepath.Join(cfg, "kube")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	dst := filepath.Join(dir, "ops.yaml")
	if err := os.WriteFile(dst, []byte("old copy\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := copyKubeconfig(src, cfg, "ops", true); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(dst); string(got) != kubeconfigBody("ops", "ops") {
		t.Errorf("owned copy not replaced: %q", got)
	}
	wantMode(t, dst, 0o600)
	wantMode(t, dir, 0o700)

	cfg2 := filepath.Join(t.TempDir(), "cfg")
	if err := os.MkdirAll(cfg2, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(dir, filepath.Join(cfg2, "kube")); err != nil {
		t.Fatal(err)
	}
	if _, err := copyKubeconfig(src, cfg2, "two", false); err == nil {
		t.Error("a symlinked copies folder was written through")
	}
	if _, err := copyKubeconfig(src, cfg, "../evil", false); err == nil {
		t.Error("a name with a slash was copied")
	}
}

// TestDeriveName: the base name lowercased, minus one known extension; a name
// the registry would refuse is not ok.
func TestDeriveName(t *testing.T) {
	for _, c := range []struct {
		base, want string
		ok         bool
	}{
		{"Prod-EU.yaml", "prod-eu", true},
		{"a.b.kubeconfig", "a.b", true},
		{"config", "config", true},
		{"dev.yml", "dev", true},
		{"ops.conf", "ops", true},
		{"ops.config", "ops", true},
		{"stage.yaml.yaml", "stage.yaml", true},
		{"notes.txt", "notes.txt", true},
		{"x y.yaml", "x y", false},
		{"_x.yaml", "_x", false},
		{".yaml", ".yaml", false},
		{strings.Repeat("a", 65) + ".yaml", strings.Repeat("a", 65), false},
	} {
		got, ok := deriveName(c.base)
		if got != c.want || ok != c.ok {
			t.Errorf("deriveName(%q) = %q, %v; want %q, %v", c.base, got, ok, c.want, c.ok)
		}
	}
}

// importDir fills a folder with the D-03 cases.
func importDir(t *testing.T, ta *testApp) string {
	t.Helper()
	dir := filepath.Join(ta.home, "kcs")
	files := map[string]string{
		"dev-us.yaml":      kubeconfigBody("dev-us", "dev-us"),
		"Prod-EU.yml":      kubeconfigBody("prod-eu", "prod-eu"),
		"stage.kubeconfig": kubeconfigBody("stage", "stage"),
		"stage.yaml":       kubeconfigBody("stage", "stage"),
		"notes.txt":        "just some notes\n",
		"empty.yaml":       "",
		"nocur.yaml":       kubeconfigBody("", "nocur"),
		"badcur.yaml":      kubeconfigBody("gone", "here"),
		"x y.yaml":         kubeconfigBody("xy", "xy"),
		".hidden.yaml":     kubeconfigBody("hidden", "hidden"),
		"sub/inner.yaml":   kubeconfigBody("inner", "inner"),
	}
	for name, body := range files {
		p := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(filepath.Join(dir, "nowhere.yaml"), filepath.Join(dir, "dangling.yaml")); err != nil {
		t.Fatal(err)
	}
	return dir
}

// TestImport: every regular non-dot file is considered once; the D-03 skips
// are reported with their reasons and a summary; the rest are production
// entries pointed at their files.
func TestImport(t *testing.T) {
	ta := newTestApp(t)
	ta.seed(t, []string{"dev-us"})
	dir := importDir(t, ta)
	stubGetwd(t, ta.home)
	if code := ta.kube([]string{"import", "kcs"}); code != 0 {
		t.Fatalf("import = %d\n%s", code, ta.err.String())
	}
	errs := ta.err.String()
	for _, want := range []string{
		"kube: import: skipped dev-us.yaml: dev-us is already registered\n",
		"kube: import: skipped notes.txt: not a kubeconfig\n",
		"kube: import: skipped empty.yaml: not a kubeconfig\n",
		"kube: import: skipped nocur.yaml: no current-context\n",
		"kube: import: skipped badcur.yaml: current-context \"gone\" is not defined in it\n",
		"kube: import: skipped x y.yaml: not a valid cluster name\n",
		"kube: import: skipped stage.yaml: stage is taken by stage.kubeconfig\n",
		"added prod-eu (production)\n",
		"added stage (production)\n",
		"imported 2 cluster(s), skipped 7\n",
	} {
		if !strings.Contains(errs, want) {
			t.Errorf("stderr lacks %q:\n%s", want, errs)
		}
	}
	for _, never := range []string{"hidden", "inner", "dangling", "sub"} {
		if strings.Contains(errs, never) {
			t.Errorf("stderr mentions %q:\n%s", never, errs)
		}
	}
	r, err := LoadRegistry(ta.registry)
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Clusters) != 3 {
		t.Fatalf("clusters = %+v", r.Clusters)
	}
	for _, c := range r.Clusters[1:] {
		if !c.IsProduction() || c.Copied || filepath.Dir(c.Kubeconfig) != dir {
			t.Errorf("imported entry %+v: want production, pointed into %s", c, dir)
		}
	}
	if r.Clusters[1].Name != "prod-eu" || r.Clusters[1].Server != "https://api.prod-eu.example.test" {
		t.Errorf("prod-eu entry = %+v", r.Clusters[1])
	}
	checkWidth(t, ta)
}

// TestImportCopy: with --copy each imported file becomes an owned copy; a
// stray file where a copy would go skips that file only.
func TestImportCopy(t *testing.T) {
	ta := newTestApp(t)
	dir := importDir(t, ta)
	kube := filepath.Join(ta.Ctx.ConfigDir, "kube")
	if err := os.MkdirAll(kube, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(kube, "stage.yaml"), []byte("theirs\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if code := ta.kube([]string{"import", dir, "--copy"}); code != 0 {
		t.Fatalf("import --copy = %d\n%s", code, ta.err.String())
	}
	if !strings.Contains(ta.err.String(), "stage.yaml exists; not overwriting it") {
		t.Errorf("the stray copy was not reported:\n%s", ta.err.String())
	}
	r, _ := LoadRegistry(ta.registry)
	names := []string{}
	for _, c := range r.Clusters {
		names = append(names, c.Name)
		if !c.Copied || c.Kubeconfig != filepath.Join(kube, c.Name+".yaml") {
			t.Errorf("entry %+v: want copied: true at its copy", c)
		}
		wantMode(t, c.Kubeconfig, 0o600)
	}
	slices.Sort(names)
	if strings.Join(names, ",") != "dev-us,prod-eu" {
		t.Errorf("imported %v, want dev-us, prod-eu", names)
	}
	if got, _ := os.ReadFile(filepath.Join(kube, "stage.yaml")); string(got) != "theirs\n" {
		t.Errorf("the stray file changed: %q", got)
	}
}

// TestImportSkipsGlobalConfig: importing ~/.kube never registers
// ~/.kube/config, the link kc --global replaces; a missing folder exits 1.
func TestImportSkipsGlobalConfig(t *testing.T) {
	ta := newTestApp(t)
	kc := ta.writeKC(t, "dev.yaml", kubeconfigBody("dev", "dev"))
	if err := os.MkdirAll(filepath.Join(ta.home, ".kube"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(kc, filepath.Join(ta.home, ".kube", "config")); err != nil {
		t.Fatal(err)
	}
	if code := ta.kube([]string{"import", filepath.Join(ta.home, ".kube")}); code != 0 {
		t.Fatalf("import ~/.kube = %d\n%s", code, ta.err.String())
	}
	if !strings.Contains(ta.err.String(), "skipped config: it is ~/.kube/config") {
		t.Errorf("~/.kube/config was not skipped:\n%s", ta.err.String())
	}
	if strings.Contains(ta.readReg(t), "name: config") {
		t.Errorf("~/.kube/config was registered:\n%s", ta.readReg(t))
	}
	ta.err.Reset()
	if code := ta.kube([]string{"import", filepath.Join(ta.home, "absent")}); code != 1 {
		t.Errorf("import of a missing folder = %d, want 1", code)
	}
	checkWidth(t, ta)
}

// TestAddRefusesGlobalConfig (B-CR-01): ~/.kube/config itself, or a path that
// leads to it through symlinks, is refused without --copy, since kc --global
// turns it into a link to another cluster's file; with --copy its bytes are
// registered as a private copy.
func TestAddRefusesGlobalConfig(t *testing.T) {
	setup := func(t *testing.T) (*testApp, string) {
		ta := doctorApp(t, "") // the core's command names: kube, kc
		writeRealConfig(t, ta.home, kubeconfigBody("mine", "mine"), 0o600)
		return ta, filepath.Join(ta.home, ".kube", "config")
	}
	t.Run("the path itself", func(t *testing.T) {
		ta, cfg := setup(t)
		if code := ta.kube([]string{"add", "mine", cfg}); code != 1 {
			t.Fatalf("add ~/.kube/config = %d, want 1\n%s", code, ta.err.String())
		}
		for _, want := range []string{
			"kube: add: refusing ~/.kube/config itself\n",
			"kube: add: kc --global replaces that file with a link to another one\n",
			"kube: add: register a copy instead: kube add mine ~/.kube/config --copy\n",
		} {
			if !strings.Contains(ta.err.String(), want) {
				t.Errorf("stderr lacks %q:\n%s", want, ta.err.String())
			}
		}
		if got := ta.readReg(t); got != "" {
			t.Errorf("kube.yaml written:\n%s", got)
		}
		checkWidth(t, ta)
	})
	t.Run("a symlink to it", func(t *testing.T) {
		ta, cfg := setup(t)
		link := filepath.Join(ta.home, "kc", "link.yaml")
		if err := os.MkdirAll(filepath.Dir(link), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(cfg, link); err != nil {
			t.Fatal(err)
		}
		if code := ta.kube([]string{"add", "mine", link}); code != 1 {
			t.Fatalf("add link = %d, want 1\n%s", code, ta.err.String())
		}
		if want := "kube: add: refusing ~/kc/link.yaml: it leads to ~/.kube/config\n"; !strings.Contains(ta.err.String(), want) {
			t.Errorf("stderr lacks %q:\n%s", want, ta.err.String())
		}
		if got := ta.readReg(t); got != "" {
			t.Errorf("kube.yaml written:\n%s", got)
		}
	})
	t.Run("--copy", func(t *testing.T) {
		ta, cfg := setup(t)
		if code := ta.kube([]string{"add", "mine", cfg, "--copy"}); code != 0 {
			t.Fatalf("add --copy = %d\n%s", code, ta.err.String())
		}
		c, ok := findCluster(mustReg(t, ta), "mine")
		if !ok || !c.Copied || c.Kubeconfig != copyPath(ta.Ctx.ConfigDir, "mine") {
			t.Errorf("entry %+v", c)
		}
	})
}

// mustReg loads ta's kube.yaml or fails the test.
func mustReg(t *testing.T, ta *testApp) Registry {
	t.Helper()
	r, err := LoadRegistry(ta.registry)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

// TestAddCopy: add --copy registers the copy with copied: true; re-adding
// replaces the owned copy; an unowned file there refuses with the registry
// and the file unchanged; re-adding without --copy keeps the old copy and
// says so.
func TestAddCopy(t *testing.T) {
	ta := newTestApp(t)
	src := ta.writeKC(t, "ops.yaml", kubeconfigBody("ops", "ops"))
	dst := filepath.Join(ta.Ctx.ConfigDir, "kube", "ops.yaml")
	if code := ta.kube([]string{"add", "ops", src, "--copy"}); code != 0 {
		t.Fatalf("add --copy = %d\n%s", code, ta.err.String())
	}
	r, _ := LoadRegistry(ta.registry)
	if c := r.Clusters[0]; !c.Copied || c.Kubeconfig != dst {
		t.Errorf("entry = %+v, want copied at %s", c, dst)
	}
	// re-add from a changed source replaces the owned copy
	if err := os.WriteFile(src, []byte(kubeconfigBody("ops", "ops", "spare")), 0o600); err != nil {
		t.Fatal(err)
	}
	if code := ta.kube([]string{"add", "ops", src, "--copy"}); code != 0 {
		t.Fatalf("re-add --copy = %d\n%s", code, ta.err.String())
	}
	if got, _ := os.ReadFile(dst); !strings.Contains(string(got), "spare") {
		t.Errorf("owned copy not replaced:\n%s", got)
	}
	// an unowned file at the destination of another name
	stray := filepath.Join(ta.Ctx.ConfigDir, "kube", "stray.yaml")
	if err := os.WriteFile(stray, []byte("theirs\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	before := ta.readReg(t)
	ta.err.Reset()
	if code := ta.kube([]string{"add", "stray", src, "--copy"}); code != 1 {
		t.Errorf("add --copy over a stray file = %d, want 1", code)
	}
	if !strings.Contains(ta.err.String(), "stray.yaml exists; not overwriting it") {
		t.Errorf("stderr: %s", ta.err.String())
	}
	if ta.readReg(t) != before {
		t.Error("a refused add --copy changed kube.yaml")
	}
	if got, _ := os.ReadFile(stray); string(got) != "theirs\n" {
		t.Errorf("the stray file changed: %q", got)
	}
	// re-add pointed: copied: goes, the copy stays, the user is told
	ta.err.Reset()
	if code := ta.kube([]string{"add", "ops", src}); code != 0 {
		t.Fatalf("re-add pointed = %d\n%s", code, ta.err.String())
	}
	if strings.Contains(ta.readReg(t), "copied") {
		t.Errorf("copied: kept after a pointed re-add:\n%s", ta.readReg(t))
	}
	if _, err := os.Stat(dst); err != nil {
		t.Errorf("the old copy was deleted: %v", err)
	}
	if !strings.Contains(ta.err.String(), "ops no longer uses its copy") {
		t.Errorf("no note about the old copy:\n%s", ta.err.String())
	}
	checkWidth(t, ta)
}

// rmApp is a test app with a state dir, a pointed cluster and a copied one.
func rmApp(t *testing.T) (ta *testApp, pointed, copied string) {
	t.Helper()
	ta = newTestApp(t)
	ta.StateDir = filepath.Join(ta.home, ".local", "state", "my-workspace")
	ta.Ctx.StateDir = ta.StateDir
	pointed = ta.writeKC(t, "dev.yaml", kubeconfigBody("dev", "dev"))
	src := ta.writeKC(t, "ops.yaml", kubeconfigBody("ops", "ops"))
	if code := ta.kube([]string{"add", "dev", pointed}); code != 0 {
		t.Fatal(ta.err.String())
	}
	if code := ta.kube([]string{"add", "ops", src, "--copy"}); code != 0 {
		t.Fatal(ta.err.String())
	}
	ta.err.Reset()
	return ta, pointed, filepath.Join(ta.Ctx.ConfigDir, "kube", "ops.yaml")
}

// TestRmPointed: a pointed-to entry goes without a question; its file stays.
// An unknown name exits 1 with an ls hint.
func TestRmPointed(t *testing.T) {
	ta, pointed, _ := rmApp(t)
	calls := stubConfirm(t, false, true)
	if code := ta.kube([]string{"rm", "dev"}); code != 0 {
		t.Fatalf("rm dev = %d\n%s", code, ta.err.String())
	}
	if *calls != 0 {
		t.Error("rm of a pointed-to entry asked")
	}
	if _, err := os.Stat(pointed); err != nil {
		t.Errorf("the pointed-to file was touched: %v", err)
	}
	if strings.Contains(ta.readReg(t), "name: dev\n") {
		t.Errorf("entry kept:\n%s", ta.readReg(t))
	}
	if code := ta.kube([]string{"rm", "dev"}); code != 1 || !strings.Contains(ta.err.String(), `rm: no cluster "dev"; see: kube ls`) {
		t.Errorf("rm of an unknown name = %d\n%s", code, ta.err.String())
	}
	checkWidth(t, ta)
}

// TestRmCopied: a copied entry asks y/N; no answers no; no terminal refuses
// even when the stub would say yes (a confirm that could not ask is never a
// yes); yes, or --yes, removes the entry and deletes the copy.
func TestRmCopied(t *testing.T) {
	for _, c := range []struct {
		name          string
		yes, haveTTY  bool
		args          []string
		code          int
		removed, asks bool
	}{
		{"no", false, true, nil, 1, false, true},
		{"no terminal", true, false, nil, 1, false, true},
		{"yes", true, true, nil, 0, true, true},
		{"--yes", false, false, []string{"--yes"}, 0, true, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			ta, _, cp := rmApp(t)
			calls := stubConfirm(t, c.yes, c.haveTTY)
			before := ta.readReg(t)
			code := ta.kube(append([]string{"rm", "ops"}, c.args...))
			if code != c.code {
				t.Errorf("rm ops %v = %d, want %d\n%s", c.args, code, c.code, ta.err.String())
			}
			if (*calls > 0) != c.asks {
				t.Errorf("asked %d times, want asks=%v", *calls, c.asks)
			}
			_, statErr := os.Stat(cp)
			if c.removed {
				if !errors.Is(statErr, os.ErrNotExist) || strings.Contains(ta.readReg(t), "name: ops") {
					t.Errorf("entry or copy kept: %v\n%s", statErr, ta.readReg(t))
				}
			} else if statErr != nil || ta.readReg(t) != before {
				t.Errorf("a refused rm changed something: %v", statErr)
			}
			checkWidth(t, ta)
		})
	}
}

// TestRmCopyOutside: a copied entry whose path was hand-edited to point
// outside <config>/kube/ loses its entry, but no file is deleted (T-05-30).
func TestRmCopyOutside(t *testing.T) {
	ta, pointed, _ := rmApp(t)
	outside := ta.writeKC(t, "victim.yaml", kubeconfigBody("victim", "victim"))
	inKubeSub := filepath.Join(ta.Ctx.ConfigDir, "kube", "sub", "x.yaml")
	if err := os.MkdirAll(filepath.Dir(inKubeSub), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(inKubeSub, []byte(kubeconfigBody("x", "x")), 0o600); err != nil {
		t.Fatal(err)
	}
	reg := "schema: 1\nclusters:\n" +
		"- name: victim\n  kubeconfig: " + outside + "\n  context: victim\n  copied: true\n" +
		"- name: dotdot\n  kubeconfig: " + filepath.Join(ta.Ctx.ConfigDir, "kube", "..", "..", "kc", "dev.yaml") + "\n  context: dev\n  copied: true\n" +
		"- name: deep\n  kubeconfig: " + inKubeSub + "\n  context: x\n  copied: true\n"
	if err := os.WriteFile(ta.registry, []byte(reg), 0o600); err != nil {
		t.Fatal(err)
	}
	stubConfirm(t, true, true)
	for _, n := range []string{"victim", "dotdot", "deep"} {
		if code := ta.kube([]string{"rm", n, "--yes"}); code != 0 {
			t.Errorf("rm %s = %d\n%s", n, code, ta.err.String())
		}
	}
	for _, p := range []string{outside, pointed, inKubeSub} {
		if _, err := os.Stat(p); err != nil {
			t.Errorf("%s was deleted: %v", p, err)
		}
	}
	if !strings.Contains(ta.err.String(), "so it was not deleted") {
		t.Errorf("stderr: %s", ta.err.String())
	}
	if strings.Contains(ta.readReg(t), "name:") {
		t.Errorf("entries kept:\n%s", ta.readReg(t))
	}
}

// TestRmGlobal: the cluster the ~/.kube/config link points to is refused with
// the way out and nothing changes (D-08); another entry over the same file is
// removable while state.json names a different one; a real ~/.kube/config
// file registered as a cluster is removable (no link can dangle).
func TestRmGlobal(t *testing.T) {
	ta, _, cp := rmApp(t)
	ta.Ctx.CommandID = "kube"
	if err := os.MkdirAll(filepath.Join(ta.home, ".kube"), 0o700); err != nil {
		t.Fatal(err)
	}
	cfg := filepath.Join(ta.home, ".kube", "config")
	if err := os.Symlink(cp, cfg); err != nil {
		t.Fatal(err)
	}
	before := ta.readReg(t)
	if code := ta.kube([]string{"rm", "ops", "--yes"}); code != 1 {
		t.Errorf("rm of the global cluster = %d, want 1", code)
	}
	for _, want := range []string{
		"kube: rm: ops is the global cluster (~/.kube/config points to it)\n",
		"kube: rm: run " + ta.name("switch") + " OTHER --global first, so the link never dangles\n",
	} {
		if !strings.Contains(ta.err.String(), want) {
			t.Errorf("stderr lacks %q:\n%s", want, ta.err.String())
		}
	}
	if ta.readReg(t) != before {
		t.Error("a refused rm changed kube.yaml")
	}
	if _, err := os.Stat(cp); err != nil {
		t.Errorf("the global copy is gone: %v", err)
	}
	checkWidth(t, ta)

	// two names over the shared file: the one state.json does not name goes
	shared := ta.writeKC(t, "shared.yaml", kubeconfigBody("a", "a", "b"))
	for _, a := range [][]string{{"add", "sa", shared, "--context", "a"}, {"add", "sb", shared, "--context", "b"}} {
		if code := ta.kube(a); code != 0 {
			t.Fatal(ta.err.String())
		}
	}
	if err := os.Remove(cfg); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(shared, cfg); err != nil {
		t.Fatal(err)
	}
	if err := updateState(ta.StateDir, func(s *State) bool { s.Global = "sb"; return true }); err != nil {
		t.Fatal(err)
	}
	ta.err.Reset()
	if code := ta.kube([]string{"rm", "sb"}); code != 1 {
		t.Errorf("rm of the state.json global = %d, want 1\n%s", code, ta.err.String())
	}
	if code := ta.kube([]string{"rm", "sa"}); code != 0 {
		t.Errorf("rm of the other shared entry = %d, want 0\n%s", code, ta.err.String())
	}

	// a real file at ~/.kube/config, registered as a cluster before kube add
	// refused that path (B-CR-01)
	if err := os.Remove(cfg); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cfg, []byte(kubeconfigBody("dev", "dev")), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := editRegistryFile(ta.registry, func(_ *Registry, root *yamlio.Node) error {
		appendCluster(root, Cluster{Name: "mine", Kubeconfig: cfg, Context: "dev", Server: "https://api.dev.example.test"})
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if code := ta.kube([]string{"rm", "mine"}); code != 0 {
		t.Errorf("rm of a real ~/.kube/config entry = %d\n%s", code, ta.err.String())
	}
	if _, err := os.Stat(cfg); err != nil {
		t.Errorf("~/.kube/config was touched: %v", err)
	}
}

// TestRmSharedCopy (B-WR-01, D-08): a copy that another entry still uses
// (here ops-b, pointed at the copy for its second context and made global)
// is kept when its owner is removed, with no question; the global link still
// has its file. Once nothing else uses it, the copy goes as usual.
func TestRmSharedCopy(t *testing.T) {
	ta, _, cp := rmApp(t)
	ta.Ctx.CommandID = "kube"
	if err := os.WriteFile(cp, []byte(kubeconfigBody("a", "a", "b")), 0o600); err != nil {
		t.Fatal(err)
	}
	if code := ta.kube([]string{"add", "ops-b", cp, "--context", "b"}); code != 0 {
		t.Fatal(ta.err.String())
	}
	cfg := filepath.Join(ta.home, ".kube", "config")
	if err := os.MkdirAll(filepath.Dir(cfg), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(cp, cfg); err != nil {
		t.Fatal(err)
	}
	if err := updateState(ta.StateDir, func(s *State) bool { s.Global = "ops-b"; return true }); err != nil {
		t.Fatal(err)
	}
	calls := stubConfirm(t, true, true)
	ta.err.Reset()
	if code := ta.kube([]string{"rm", "ops"}); code != 0 {
		t.Fatalf("rm ops = %d\n%s", code, ta.err.String())
	}
	if *calls != 0 {
		t.Error("rm asked to delete a copy it keeps")
	}
	if _, err := os.Stat(cfg); err != nil {
		t.Fatalf("~/.kube/config dangles: %v", err)
	}
	for _, want := range []string{"removed ops\n", "kube: rm: its copy is kept: ops-b still uses it\n"} {
		if !strings.Contains(ta.err.String(), want) {
			t.Errorf("stderr lacks %q:\n%s", want, ta.err.String())
		}
	}
	r := mustReg(t, ta)
	if _, ok := findCluster(r, "ops"); ok {
		t.Error("ops kept")
	}
	if _, ok := findCluster(r, "ops-b"); !ok {
		t.Error("ops-b lost")
	}
	checkWidth(t, ta)

	// --yes keeps a shared copy too, with no global link in play
	ta, _, cp = rmApp(t)
	if code := ta.kube([]string{"add", "ops-b", cp}); code != 0 {
		t.Fatal(ta.err.String())
	}
	ta.err.Reset()
	if code := ta.kube([]string{"rm", "ops", "--yes"}); code != 0 {
		t.Fatalf("rm ops --yes = %d\n%s", code, ta.err.String())
	}
	if _, err := os.Stat(cp); err != nil {
		t.Fatalf("the copy ops-b uses was deleted: %v", err)
	}
	// the last user of the file is a pointed entry: removing it never
	// touches the file
	if code := ta.kube([]string{"rm", "ops-b"}); code != 0 {
		t.Fatalf("rm ops-b = %d\n%s", code, ta.err.String())
	}
	if _, err := os.Stat(cp); err != nil {
		t.Errorf("rm of a pointed entry deleted its file: %v", err)
	}
}

// TestRmClearsStateGlobal: removing the entry state.json names (its file no
// longer the global one) clears the name.
func TestRmClearsStateGlobal(t *testing.T) {
	ta, _, _ := rmApp(t)
	if err := updateState(ta.StateDir, func(s *State) bool { s.Global = "dev"; return true }); err != nil {
		t.Fatal(err)
	}
	if code := ta.kube([]string{"rm", "dev"}); code != 0 {
		t.Fatalf("rm dev = %d\n%s", code, ta.err.String())
	}
	st, err := LoadState(ta.StateDir)
	if err != nil || st.Global != "" {
		t.Errorf("state.json global = %q, %v; want cleared", st.Global, err)
	}
}

// TestLongNamesFit (B-IN-05): with realistic long names and paths the
// messages of add, rm, kc and the context hint stay within 80 columns,
// splitting onto a second line where one does not fit; short names keep
// the one-line form.
func TestLongNamesFit(t *testing.T) {
	width := func(t *testing.T, ta *testApp) {
		t.Helper()
		for _, line := range strings.Split(strings.TrimRight(ta.err.String(), "\n"), "\n") {
			if n := len([]rune(line)); n > 80 {
				t.Errorf("line of %d columns: %q", n, line)
			}
		}
	}
	long := "staging-eu-west-1-blue"
	t.Run("add", func(t *testing.T) {
		ta := newTestApp(t)
		kc := ta.writeKC(t, "s.yaml", kubeconfigBody("s", "s"))
		if code := ta.kube([]string{"add", long, kc}); code != 0 {
			t.Fatal(ta.err.String())
		}
		if code := ta.kube([]string{"add", long, kc}); code != 0 {
			t.Fatal(ta.err.String())
		}
		for _, want := range []string{"added " + long + " (production)\n", "updated " + long + " (production)\n",
			"('kube prod off " + long + "' if it is not)\n"} {
			if !strings.Contains(ta.err.String(), want) {
				t.Errorf("stderr lacks %q:\n%s", want, ta.err.String())
			}
		}
		width(t, ta)
	})
	t.Run("context hint", func(t *testing.T) {
		ta := newTestApp(t)
		var ctxs []string
		for i := range 30 {
			ctxs = append(ctxs, fmt.Sprintf("arn-aws-eks-eu-west-1-cluster-%02d", i))
		}
		kc := ta.writeKC(t, "many.yaml", kubeconfigBody("", ctxs...))
		if code := ta.kube([]string{"add", "x", kc}); code != 1 {
			t.Fatal(ta.err.String())
		}
		for _, want := range []string{"kube: add: pick one with --context CTX; it has:\n", "arn-aws-eks-eu-west-1-cluster-00, ", "... and "} {
			if !strings.Contains(ta.err.String(), want) {
				t.Errorf("stderr lacks %q:\n%s", want, ta.err.String())
			}
		}
		width(t, ta)
	})
	t.Run("rm global", func(t *testing.T) {
		ta, _, _ := rmApp(t)
		ta.Ctx.CommandID = "kube"
		kc := ta.writeKC(t, "s.yaml", kubeconfigBody("s", "s"))
		if code := ta.kube([]string{"add", long, kc}); code != 0 {
			t.Fatal(ta.err.String())
		}
		cfg := filepath.Join(ta.home, ".kube", "config")
		if err := os.MkdirAll(filepath.Dir(cfg), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(kc, cfg); err != nil {
			t.Fatal(err)
		}
		ta.err.Reset()
		if code := ta.kube([]string{"rm", long}); code != 1 {
			t.Fatal(ta.err.String())
		}
		if want := "kube: rm: " + long + " is the global cluster\nkube: rm: (~/.kube/config points to it)\n"; !strings.Contains(ta.err.String(), want) {
			t.Errorf("stderr lacks %q:\n%s", want, ta.err.String())
		}
		width(t, ta)
	})
	t.Run("kc to a missing file", func(t *testing.T) {
		ta := newTestApp(t)
		ta.Ctx.CommandID = "switch"
		dir := filepath.Join("clusters", "europe", "west", "production", "blue-green")
		kc := ta.writeKC(t, filepath.Join(dir, long+".yaml"), kubeconfigBody("s", "s"))
		if code := ta.kube([]string{"add", long, kc}); code != 0 {
			t.Fatal(ta.err.String())
		}
		if err := os.Remove(kc); err != nil {
			t.Fatal(err)
		}
		ta.err.Reset()
		if code := ta.switchCluster([]string{long}); code != 1 {
			t.Fatal(ta.err.String())
		}
		if !strings.Contains(ta.err.String(), "is missing") {
			t.Errorf("stderr: %s", ta.err.String())
		}
		width(t, ta)
	})
}
