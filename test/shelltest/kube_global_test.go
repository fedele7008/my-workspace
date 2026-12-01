package shelltest

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

// kubeGlobalHome is a home with the kube add-on enabled, three registered
// clusters (dev-us and stage with production: false, prod-eu production) each
// with its own kubeconfig under $HOME/kc, and a real file at ~/.kube/config
// that the first global switch must back up. It returns the home and the
// kubeconfig path of each cluster.
func kubeGlobalHome(t *testing.T) (*Home, map[string]string) {
	t.Helper()
	h := NewHome(t)
	h.WriteConfig("schema: 1\naddons:\n  kube:\n    enabled: true\n")
	files := map[string]string{}
	reg := "schema: 1\nclusters:\n"
	for _, n := range []string{"dev-us", "stage", "prod-eu"} {
		files[n] = h.Path("kc/" + n + ".yaml")
		h.WriteFile("kc/"+n+".yaml", `apiVersion: v1
kind: Config
current-context: `+n+`
clusters:
- name: `+n+`
  cluster:
    server: https://api.`+n+`.example.test
contexts:
- name: `+n+`
  context:
    cluster: `+n+`
    user: `+n+`
users:
- name: `+n+`
  user:
    token: fake-token-for-tests
`)
		reg += "- name: " + n + "\n  kubeconfig: " + files[n] + "\n  context: " + n + "\n"
		if n != "prod-eu" {
			reg += "  server: https://api." + n + ".example.test\n  production: false\n"
		}
	}
	h.WriteFile(".config/my-workspace/kube.yaml", reg)
	h.WriteFile(".kube/config", "apiVersion: v1\nkind: Config\n# the user's own file\n")
	return h, files
}

// TestKubeSwitchGlobal (KUBE-03, D-05): in a live bash, `kc dev-us --global`
// backs up the real ~/.kube/config, points it at dev-us's file and switches
// the terminal it runs in. A second terminal with no KUBECONFIG follows the
// link: its `kube status` reads "global: dev-us" and its kubectl reaches
// dev-us (not production, so no banner). `kc prod-eu
// --global` asks for the typed name: Enter returns 1 and leaves the link on
// dev-us, the name switches it, and the second terminal's delete now meets the
// PRODUCTION confirm. A reader stat-ing ~/.kube/config during 20 alternating
// global switches never sees it missing.
func TestKubeSwitchGlobal(t *testing.T) {
	RequireContainer(t)
	h, files := kubeGlobalHome(t)
	cfg := h.Path(".kube/config")
	logPath := h.Path("fake.log")
	env := StartOpts{ExtraEnv: []string{fakePATH, "MW_FAKE_LOG=" + logPath}}
	a := Start(t, h, Bash, Interactive, env)
	b := Start(t, h, Bash, Interactive, env)
	readlink := func() string {
		t.Helper()
		got, err := os.Readlink(cfg)
		if err != nil {
			t.Fatalf("readlink ~/.kube/config: %v", err)
		}
		return got
	}

	mark := len(a.Transcript())
	if r := a.Run("kc dev-us --global"); r.RC != 0 {
		t.Fatalf("kc dev-us --global rc = %d\ntranscript:\n%s", r.RC, a.Transcript()[mark:])
	}
	if got := readlink(); got != files["dev-us"] {
		t.Fatalf("~/.kube/config -> %q, want %q", got, files["dev-us"])
	}
	if v, ok := a.Getenv("KUBECONFIG"); !ok || v != files["dev-us"] {
		t.Errorf("A's KUBECONFIG = %q (set %v), want %q", v, ok, files["dev-us"])
	}
	if !strings.Contains(a.Transcript()[mark:], "your previous ~/.kube/config is saved as") {
		t.Errorf("the switch did not name the backup\ntranscript:\n%s", a.Transcript()[mark:])
	}
	backups, _ := filepath.Glob(h.Path(".kube/config.mw-backup-*"))
	if len(backups) != 1 {
		t.Fatalf("backups = %q, want exactly one", backups)
	}
	if got, _ := os.ReadFile(backups[0]); !strings.Contains(string(got), "the user's own file") {
		t.Errorf("the backup does not hold the original file: %q", got)
	}

	if _, ok := b.Getenv("KUBECONFIG"); ok {
		t.Fatalf("terminal B has KUBECONFIG set")
	}
	mark = len(b.Transcript())
	if r := b.Run("kube status"); r.RC != 0 {
		t.Errorf("B's kube status rc = %d\ntranscript:\n%s", r.RC, b.Transcript()[mark:])
	}
	for _, want := range []string{"this terminal: follows global", "global: dev-us"} {
		if !strings.Contains(b.Transcript()[mark:], want) {
			t.Errorf("B's kube status lacks %q\ntranscript:\n%s", want, b.Transcript()[mark:])
		}
	}
	mark = len(b.Transcript())
	if r := b.Run("kubectl delete pod web"); r.RC != 0 {
		t.Errorf("B's delete on non-production dev-us rc = %d\ntranscript:\n%s", r.RC, b.Transcript()[mark:])
	}
	if strings.Contains(b.Transcript()[mark:], "PRODUCTION") {
		t.Errorf("B met the PRODUCTION banner on dev-us\ntranscript:\n%s", b.Transcript()[mark:])
	}
	if got, want := fakeLog(t, logPath), "kubectl\x00delete\x00pod\x00web\x00\n"; got != want {
		t.Errorf("B's delete reached the fake as %q, want %q", got, want)
	}
	_ = os.Remove(logPath)

	mark = len(a.Transcript())
	if r := a.RunKeys("kc prod-eu --global", Key{WaitFor: confirmAsk, Send: "\n"}); r.RC != 1 {
		t.Errorf("cancelled kc prod-eu --global rc = %d, want 1\ntranscript:\n%s", r.RC, a.Transcript()[mark:])
	}
	for _, want := range []string{"PRODUCTION", "every terminal will use it", "Type the cluster name"} {
		if !strings.Contains(a.Transcript()[mark:], want) {
			t.Errorf("the global confirm lacks %q\ntranscript:\n%s", want, a.Transcript()[mark:])
		}
	}
	if got := readlink(); got != files["dev-us"] {
		t.Fatalf("a cancelled switch moved ~/.kube/config to %q", got)
	}
	mark = len(a.Transcript())
	if r := a.RunKeys("kc prod-eu --global", Key{WaitFor: confirmAsk, Send: "prod-eu\n"}); r.RC != 0 {
		t.Fatalf("confirmed kc prod-eu --global rc = %d\ntranscript:\n%s", r.RC, a.Transcript()[mark:])
	}
	if got := readlink(); got != files["prod-eu"] {
		t.Fatalf("~/.kube/config -> %q, want %q", got, files["prod-eu"])
	}
	if v, _ := a.Getenv("MW_KUBE_PROD"); v != "1" {
		t.Errorf("A's MW_KUBE_PROD = %q, want 1", v)
	}

	mark = len(b.Transcript())
	if r := b.RunKeys("kubectl delete pod web", Key{WaitFor: confirmAsk, Send: "\n"}); r.RC != 1 {
		t.Errorf("B's delete on production rc = %d, want 1\ntranscript:\n%s", r.RC, b.Transcript()[mark:])
	}
	if !strings.Contains(b.Transcript()[mark:], "PRODUCTION") {
		t.Errorf("B's delete did not meet the PRODUCTION confirm\ntranscript:\n%s", b.Transcript()[mark:])
	}
	if _, err := os.Stat(logPath); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("B's cancelled delete reached kubectl (log %q)", fakeLog(t, logPath))
	}

	var missing, reads atomic.Int64
	stop := make(chan struct{})
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			select {
			case <-stop:
				return
			default:
			}
			reads.Add(1)
			if _, err := os.Stat(cfg); errors.Is(err, os.ErrNotExist) {
				missing.Add(1)
			}
		}
	}()
	r := a.Run("for i in 1 2 3 4 5 6 7 8 9 10; do kc dev-us --global 2>/dev/null || break; kc stage --global 2>/dev/null || break; done")
	close(stop)
	<-done
	if r.RC != 0 {
		t.Fatalf("the switching loop rc = %d\ntranscript:\n%s", r.RC, a.Transcript())
	}
	if got := readlink(); got != files["stage"] {
		t.Errorf("after the loop ~/.kube/config -> %q, want %q", got, files["stage"])
	}
	if missing.Load() > 0 {
		t.Errorf("a reader saw ~/.kube/config missing %d times in %d reads", missing.Load(), reads.Load())
	}
	if reads.Load() == 0 {
		t.Errorf("the reader never ran")
	}
	if leftovers, _ := filepath.Glob(h.Path(".kube/.config.mw-tmp-*")); len(leftovers) != 0 {
		t.Errorf("temp links left behind: %q", leftovers)
	}
}
