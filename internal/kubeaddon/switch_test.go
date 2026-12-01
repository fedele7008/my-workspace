package kubeaddon

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"my-workspace/pkg/addonsdk"
	"my-workspace/pkg/protocol"
)

// testApp is an App over a temp HOME and config dir: kube.yaml at
// <home>/.config/my-workspace/kube.yaml, a directive file, and captured
// stdout and stderr. Nothing touches the developer's HOME or ~/.kube.
type testApp struct {
	*App
	home, registry, directives string
	out, err                   bytes.Buffer
	env                        map[string]string
}

func newTestApp(t *testing.T) *testApp {
	t.Helper()
	home := t.TempDir()
	cfg := filepath.Join(home, ".config", "my-workspace")
	if err := os.MkdirAll(cfg, 0o700); err != nil {
		t.Fatal(err)
	}
	ta := &testApp{home: home, registry: filepath.Join(cfg, "kube.yaml"), directives: filepath.Join(home, "directives"), env: map[string]string{}}
	ta.App = &App{
		Ctx:    addonsdk.Context{Addon: "kube", AddonConfig: ta.registry, Directives: ta.directives, ConfigDir: cfg},
		Stdout: &ta.out, Stderr: &ta.err, Home: home,
		Getenv: func(k string) string { return ta.env[k] },
	}
	return ta
}

// kubeconfigBody is a kubeconfig whose contexts are named after ctxs, each on a
// cluster of the same name at https://api.<name>.example.test; current is the
// current-context ("" for none).
func kubeconfigBody(current string, ctxs ...string) string {
	var b strings.Builder
	b.WriteString("apiVersion: v1\nkind: Config\n")
	if current != "" {
		b.WriteString("current-context: " + current + "\n")
	}
	b.WriteString("clusters:\n")
	for _, c := range ctxs {
		b.WriteString("- name: " + c + "\n  cluster:\n    server: https://api." + c + ".example.test\n")
	}
	b.WriteString("contexts:\n")
	for _, c := range ctxs {
		b.WriteString("- name: " + c + "\n  context:\n    cluster: " + c + "\n    user: u\n")
	}
	b.WriteString("users:\n- name: u\n  user:\n    token: fake-token-for-tests\n")
	return b.String()
}

// writeKC writes a kubeconfig under <home>/kc/<rel> and returns its path.
func (ta *testApp) writeKC(t *testing.T, rel, body string) string {
	t.Helper()
	p := filepath.Join(ta.home, "kc", rel)
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

// seed registers the clusters by name, each with its own kubeconfig file
// kc/<name>.yaml (current-context <name>); prodOff names those written with
// production: false.
func (ta *testApp) seed(t *testing.T, names []string, prodOff ...string) {
	t.Helper()
	var b strings.Builder
	b.WriteString("schema: 1\nclusters:\n")
	for _, n := range names {
		kc := ta.writeKC(t, n+".yaml", kubeconfigBody(n, n))
		b.WriteString("- name: " + n + "\n  kubeconfig: " + kc + "\n  context: " + n + "\n  server: https://api." + n + ".example.test\n")
		if slices.Contains(prodOff, n) {
			b.WriteString("  production: false\n")
		}
	}
	if err := os.WriteFile(ta.registry, []byte(b.String()), 0o600); err != nil {
		t.Fatal(err)
	}
}

// directiveList reads the directives the App emitted, in order.
func (ta *testApp) directiveList(t *testing.T) []protocol.Directive {
	t.Helper()
	f, err := os.Open(ta.directives)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	var out []protocol.Directive
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		var d protocol.Directive
		if err := json.Unmarshal(sc.Bytes(), &d); err != nil {
			t.Fatalf("bad directive line %q: %v", sc.Text(), err)
		}
		out = append(out, d)
	}
	return out
}

// exports flattens the directives to "op NAME[=VALUE]" strings.
func (ta *testApp) exports(t *testing.T) []string {
	t.Helper()
	var out []string
	for _, d := range ta.directiveList(t) {
		s := d.Op + " " + d.Name
		if d.Value != nil {
			s += "=" + *d.Value
		}
		out = append(out, s)
	}
	return out
}

// stubPick replaces the core picker: it records each request and answers with
// id and err.
func stubPick(t *testing.T, id string, err error) *[]protocol.PickRequest {
	t.Helper()
	var reqs []protocol.PickRequest
	old := pickFn
	pickFn = func(_ *App, req protocol.PickRequest) (string, error) {
		reqs = append(reqs, req)
		return id, err
	}
	t.Cleanup(func() { pickFn = old })
	return &reqs
}

func itemIDs(req protocol.PickRequest) []string {
	var ids []string
	for _, it := range req.Items {
		ids = append(ids, it.ID)
	}
	return ids
}

// TestSwitchExact (KUBE-02, D-14): an exact name exports KUBECONFIG,
// MW_KUBE_CLUSTER and MW_KUBE_PROD (1 for production, 0 when off) without a
// picker and says where it went.
func TestSwitchExact(t *testing.T) {
	ta := newTestApp(t)
	ta.seed(t, []string{"dev-us", "dev-usx", "prod-eu"}, "dev-us")
	reqs := stubPick(t, "", errors.New("must not be asked"))
	if code := ta.switchCluster([]string{"dev-us"}); code != 0 {
		t.Fatalf("switch dev-us = %d\nstderr:\n%s", code, ta.err.String())
	}
	want := []string{
		"export KUBECONFIG=" + filepath.Join(ta.home, "kc", "dev-us.yaml"),
		"export MW_KUBE_CLUSTER=dev-us",
		"export MW_KUBE_PROD=0",
	}
	if got := ta.exports(t); !slices.Equal(got, want) {
		t.Errorf("directives = %q, want %q", got, want)
	}
	if len(*reqs) != 0 {
		t.Errorf("an exact name opened the picker")
	}
	if !strings.Contains(ta.err.String(), "→ dev-us") || strings.Contains(ta.err.String(), "PROD") {
		t.Errorf("stderr = %q, want the arrow line without PROD", ta.err.String())
	}

	ta2 := newTestApp(t)
	ta2.seed(t, []string{"prod-eu"})
	if code := ta2.switchCluster([]string{"prod-eu"}); code != 0 {
		t.Fatalf("switch prod-eu = %d\nstderr:\n%s", code, ta2.err.String())
	}
	if got := ta2.exports(t); len(got) != 3 || got[2] != "export MW_KUBE_PROD=1" {
		t.Errorf("production directives = %q, want MW_KUBE_PROD=1 last", got)
	}
	if !strings.Contains(ta2.err.String(), "→ prod-eu (PROD)") {
		t.Errorf("stderr = %q, want → prod-eu (PROD)", ta2.err.String())
	}
	if ta2.out.Len() != 0 {
		t.Errorf("stdout is the directive channel, but got %q", ta2.out.String())
	}
}

// TestSwitchFuzzy (D-04): a unique fuzzy hit switches at once; two hits ask the
// picker with both and the query, and the chosen one switches.
func TestSwitchFuzzy(t *testing.T) {
	ta := newTestApp(t)
	ta.seed(t, []string{"dev-ca", "staging-eu", "prod-eu"})
	stubPick(t, "", errors.New("must not be asked"))
	if code := ta.switchCluster([]string{"stg"}); code != 0 {
		t.Fatalf("switch stg = %d\nstderr:\n%s", code, ta.err.String())
	}
	if got := ta.exports(t); len(got) != 3 || got[1] != "export MW_KUBE_CLUSTER=staging-eu" {
		t.Errorf("directives = %q, want staging-eu", got)
	}

	ta = newTestApp(t)
	ta.seed(t, []string{"dev-ca", "staging-eu", "prod-eu"})
	reqs := stubPick(t, "prod-eu", nil)
	if code := ta.switchCluster([]string{"eu"}); code != 0 {
		t.Fatalf("switch eu = %d\nstderr:\n%s", code, ta.err.String())
	}
	if len(*reqs) != 1 {
		t.Fatalf("picker asked %d times, want 1", len(*reqs))
	}
	req := (*reqs)[0]
	ids := itemIDs(req)
	slices.Sort(ids)
	if !slices.Equal(ids, []string{"prod-eu", "staging-eu"}) || req.Query != "eu" {
		t.Errorf("picker offered %v with query %q, want prod-eu and staging-eu with eu", ids, req.Query)
	}
	if !slices.Equal(req.Header, []string{"NAME", "PROD", "CONTEXT", "SERVER"}) {
		t.Errorf("picker header = %v", req.Header)
	}
	if !strings.Contains(req.Title, "switch") {
		t.Errorf("picker title %q does not name the command", req.Title)
	}
	if got := ta.exports(t); len(got) != 3 || got[1] != "export MW_KUBE_CLUSTER=prod-eu" {
		t.Errorf("directives = %q, want prod-eu", got)
	}
}

// TestSwitchPicker (D-04): no argument opens the picker over every cluster;
// no terminal maps to protocol.PickExitNoTTY, a cancel to
// protocol.PickExitCancelled, an id that was not offered is refused, and none
// of them emits a directive. No match at all is exit 1.
func TestSwitchPicker(t *testing.T) {
	for _, c := range []struct {
		name string
		args []string
		id   string
		err  error
		code int
	}{
		{"no terminal", nil, "", addonsdk.ErrNoTTY, protocol.PickExitNoTTY},
		{"cancelled", nil, "", addonsdk.ErrCancelled, protocol.PickExitCancelled},
		{"unoffered id", nil, "evil", nil, 1},
		{"ambiguous unoffered", []string{"eu"}, "dev-ca", nil, 1},
		{"other failure", nil, "", errors.New("boom"), 1},
	} {
		t.Run(c.name, func(t *testing.T) {
			ta := newTestApp(t)
			ta.seed(t, []string{"dev-ca", "staging-eu", "prod-eu"})
			reqs := stubPick(t, c.id, c.err)
			if code := ta.switchCluster(c.args); code != c.code {
				t.Errorf("switch %v = %d, want %d\nstderr:\n%s", c.args, code, c.code, ta.err.String())
			}
			if got := ta.exports(t); len(got) != 0 {
				t.Errorf("directives = %q, want none", got)
			}
			if len(*reqs) != 1 {
				t.Fatalf("picker asked %d times, want 1", len(*reqs))
			}
			if c.args == nil && len((*reqs)[0].Items) != 3 {
				t.Errorf("no argument offered %d clusters, want 3", len((*reqs)[0].Items))
			}
		})
	}
	t.Run("no match", func(t *testing.T) {
		ta := newTestApp(t)
		ta.seed(t, []string{"dev-us"})
		reqs := stubPick(t, "", errors.New("must not be asked"))
		if code := ta.switchCluster([]string{"zzz"}); code != 1 {
			t.Errorf("switch zzz = %d, want 1", code)
		}
		if len(*reqs) != 0 || len(ta.exports(t)) != 0 {
			t.Errorf("no match asked the picker or emitted directives")
		}
		if !strings.Contains(ta.err.String(), "kube ls") {
			t.Errorf("stderr %q lacks the ls hint", ta.err.String())
		}
	})
}

// TestSwitchTone (D-04): in the picker a production cluster carries Tone danger
// and a PROD cell, so it is drawn red and still says PROD without colour; a
// cluster with production off has no tone and "-".
func TestSwitchTone(t *testing.T) {
	ta := newTestApp(t)
	ta.seed(t, []string{"dev-us", "prod-eu"}, "dev-us")
	reqs := stubPick(t, "", addonsdk.ErrCancelled)
	if code := ta.switchCluster(nil); code != protocol.PickExitCancelled {
		t.Fatalf("switch = %d, want %d\nstderr:\n%s", code, protocol.PickExitCancelled, ta.err.String())
	}
	if len(*reqs) != 1 {
		t.Fatalf("picker asked %d times, want 1", len(*reqs))
	}
	got := map[string]protocol.PickItem{}
	for _, it := range (*reqs)[0].Items {
		got[it.ID] = it
	}
	if it := got["prod-eu"]; it.Tone != protocol.ToneDanger || it.Cells[1] != "PROD" {
		t.Errorf("prod-eu item: tone %q, PROD cell %q; want %q and PROD", it.Tone, it.Cells[1], protocol.ToneDanger)
	}
	if it := got["dev-us"]; it.Tone != "" || it.Cells[1] != "-" {
		t.Errorf("dev-us item: tone %q, PROD cell %q; want no tone and -", it.Tone, it.Cells[1])
	}
}

// TestSwitchEmptyRegistry: nothing registered exits 1 with a hint naming the
// add command.
func TestSwitchEmptyRegistry(t *testing.T) {
	ta := newTestApp(t)
	reqs := stubPick(t, "", errors.New("must not be asked"))
	if code := ta.switchCluster(nil); code != 1 {
		t.Errorf("switch on an empty registry = %d, want 1", code)
	}
	if !strings.Contains(ta.err.String(), "kube add") {
		t.Errorf("stderr %q lacks the add hint", ta.err.String())
	}
	if len(*reqs) != 0 || len(ta.exports(t)) != 0 {
		t.Error("an empty registry asked the picker or emitted directives")
	}
}

// TestSwitchMissingFile (D-06): a cluster whose kubeconfig is gone refuses
// with the re-add hint and emits nothing.
func TestSwitchMissingFile(t *testing.T) {
	ta := newTestApp(t)
	ta.seed(t, []string{"dev-us"})
	if err := os.Remove(filepath.Join(ta.home, "kc", "dev-us.yaml")); err != nil {
		t.Fatal(err)
	}
	if code := ta.switchCluster([]string{"dev-us"}); code != 1 {
		t.Errorf("switch to a missing file = %d, want 1", code)
	}
	if got := ta.exports(t); len(got) != 0 {
		t.Errorf("directives = %q, want none", got)
	}
	for _, want := range []string{"is missing", "kube add dev-us NEWPATH"} {
		if !strings.Contains(ta.err.String(), want) {
			t.Errorf("stderr lacks %q:\n%s", want, ta.err.String())
		}
	}
	for _, line := range strings.Split(strings.TrimRight(ta.err.String(), "\n"), "\n") {
		if len([]rune(line)) > 80 && !strings.Contains(line, ta.home) {
			t.Errorf("line over 80 columns: %q", line)
		}
	}
}

// TestSwitchUnset (D-28): --unset removes the three variables and refuses a
// name next to it.
func TestSwitchUnset(t *testing.T) {
	ta := newTestApp(t)
	ta.seed(t, []string{"dev-us"})
	if code := ta.switchCluster([]string{"--unset"}); code != 0 {
		t.Fatalf("switch --unset = %d\nstderr:\n%s", code, ta.err.String())
	}
	want := []string{"unset KUBECONFIG", "unset MW_KUBE_CLUSTER", "unset MW_KUBE_PROD"}
	if got := ta.exports(t); !slices.Equal(got, want) {
		t.Errorf("directives = %q, want %q", got, want)
	}
	if !strings.Contains(ta.err.String(), "~/.kube/config") {
		t.Errorf("stderr %q does not say the terminal follows ~/.kube/config", ta.err.String())
	}

	ta = newTestApp(t)
	ta.seed(t, []string{"dev-us"})
	if code := ta.switchCluster([]string{"--unset", "dev-us"}); code != 2 {
		t.Errorf("switch --unset dev-us = %d, want 2", code)
	}
	if got := ta.exports(t); len(got) != 0 {
		t.Errorf("directives = %q, want none", got)
	}
}
