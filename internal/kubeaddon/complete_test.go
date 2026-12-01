package kubeaddon

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"my-workspace/pkg/protocol"
)

// completeApp is a test app with two clusters, dev-us (production: false) and
// prod-eu (production), and HOME pointed at its temp home (file completion
// expands ~ from $HOME).
func completeApp(t *testing.T) *testApp {
	t.Helper()
	ta := newTestApp(t)
	ta.seed(t, []string{"dev-us", "prod-eu"}, "dev-us")
	t.Setenv("HOME", ta.home)
	return ta
}

// values is the candidate values of ans, in order.
func values(ans protocol.CompleteAnswer) []string {
	var out []string
	for _, c := range ans.Candidates {
		out = append(out, c.Value)
	}
	return out
}

// complete runs Complete for cmdID with words, failing on an error.
func complete(t *testing.T, ta *testApp, cmdID string, words ...string) protocol.CompleteAnswer {
	t.Helper()
	ans, err := Complete(ta.Ctx, cmdID, words)
	if err != nil {
		t.Fatalf("Complete(%s, %q) error: %v", cmdID, words, err)
	}
	if ans.Candidates == nil {
		t.Fatalf("Complete(%s, %q) candidates are nil, want an empty list", cmdID, words)
	}
	return ans
}

func wantValues(t *testing.T, label string, ans protocol.CompleteAnswer, want ...string) {
	t.Helper()
	if got := values(ans); !slices.Equal(got, want) {
		t.Errorf("%s: candidates %q, want %q", label, got, want)
	}
}

// noRelay fails the test when the kubectl relay is used.
func noRelay(t *testing.T) {
	t.Helper()
	old := relayComplete
	relayComplete = func(context.Context, []string) (protocol.CompleteAnswer, error) {
		t.Errorf("the kubectl relay ran for a kube or switch word")
		return protocol.CompleteAnswer{}, errors.New("unexpected")
	}
	t.Cleanup(func() { relayComplete = old })
}

func TestCompleteSwitch(t *testing.T) {
	ta := completeApp(t)
	noRelay(t)

	ans := complete(t, ta, "switch", "d")
	wantValues(t, "kc d", ans, "dev-us")
	if d := ans.Candidates[0].Description; strings.Contains(d, "PROD") || !strings.Contains(d, "dev-us") {
		t.Errorf("kc d: description %q, want the context and no PROD mark", d)
	}
	ans = complete(t, ta, "switch", "")
	wantValues(t, "kc ''", ans, "dev-us", "prod-eu")
	if d := ans.Candidates[1].Description; !strings.Contains(d, "PROD") {
		t.Errorf("kc '': prod-eu description %q, want a PROD mark", d)
	}
	ans = complete(t, ta, "switch", "--")
	for _, f := range []string{"--global", "--unset"} {
		if !slices.Contains(values(ans), f) {
			t.Errorf("kc --: candidates %q lack %s", values(ans), f)
		}
	}
	// A second name is never offered: kc takes one.
	wantValues(t, "kc dev-us ''", complete(t, ta, "switch", "dev-us", ""))
	// An unreadable registry gives no names and no error.
	if err := os.WriteFile(ta.registry, []byte("schema: 2\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	wantValues(t, "kc '' with a broken kube.yaml", complete(t, ta, "switch", ""))
}

func TestCompleteKube(t *testing.T) {
	ta := completeApp(t)
	noRelay(t)

	wantValues(t, "kube ''", complete(t, ta, "kube", ""), "add", "color", "import", "ls", "prod", "rm", "status")
	wantValues(t, "kube r", complete(t, ta, "kube", "r"), "rm")
	if got := values(complete(t, ta, "kube", "-")); !slices.Contains(got, "--help") {
		t.Errorf("kube -: candidates %q lack --help", got)
	}
	wantValues(t, "kube rm ''", complete(t, ta, "kube", "rm", ""), "dev-us", "prod-eu")
	wantValues(t, "kube rm p", complete(t, ta, "kube", "rm", "p"), "prod-eu")
	wantValues(t, "kube rm dev-us ''", complete(t, ta, "kube", "rm", "dev-us", ""))
	if got := values(complete(t, ta, "kube", "rm", "--")); !slices.Contains(got, "--yes") {
		t.Errorf("kube rm --: candidates %q lack --yes", got)
	}
	wantValues(t, "kube prod ''", complete(t, ta, "kube", "prod", ""), "off", "on")
	wantValues(t, "kube prod off ''", complete(t, ta, "kube", "prod", "off", ""), "dev-us", "prod-eu")
	wantValues(t, "kube prod --yes off ''", complete(t, ta, "kube", "prod", "--yes", "off", ""), "dev-us", "prod-eu")
	wantValues(t, "kube color ''", complete(t, ta, "kube", "color", ""), "dev-us", "prod-eu")
	wantValues(t, "kube color dev-us ''", complete(t, ta, "kube", "color", "dev-us", ""),
		"blue", "cyan", "green", "magenta", "none", "red", "yellow")
	wantValues(t, "kube color dev-us y", complete(t, ta, "kube", "color", "dev-us", "y"), "yellow")
	wantValues(t, "kube ls ''", complete(t, ta, "kube", "ls", ""))
	wantValues(t, "kube status ''", complete(t, ta, "kube", "status", ""))
	wantValues(t, "kube nope ''", complete(t, ta, "kube", "nope", ""))
	// add's first word may re-add a registered name (the fix-it path).
	wantValues(t, "kube add p", complete(t, ta, "kube", "add", "p"), "prod-eu")
}

func TestCompleteKubeFiles(t *testing.T) {
	ta := completeApp(t)
	noRelay(t)
	// kc/ holds dev-us.yaml and prod-eu.yaml (seed); add a folder, a hidden file
	// and a folder for import.
	for _, d := range []string{"kc/nested", "kc/.hidden-dir"} {
		if err := os.MkdirAll(filepath.Join(ta.home, d), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(ta.home, "kc", ".secret.yaml"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	t.Chdir(ta.home)

	ans := complete(t, ta, "kube", "add", "n", "kc/")
	wantValues(t, "kube add n kc/", ans, "kc/dev-us.yaml", "kc/nested/", "kc/prod-eu.yaml")
	if ans.NoSpace {
		t.Errorf("kube add n kc/: NoSpace with files among the candidates")
	}
	ans = complete(t, ta, "kube", "add", "n", "kc/ne")
	wantValues(t, "kube add n kc/ne", ans, "kc/nested/")
	if !ans.NoSpace {
		t.Errorf("kube add n kc/ne: want NoSpace after a sole folder")
	}
	wantValues(t, "kube add n kc/.", complete(t, ta, "kube", "add", "n", "kc/."), "kc/.hidden-dir/", "kc/.secret.yaml")
	wantValues(t, "kube add n ~/kc/p", complete(t, ta, "kube", "add", "n", "~/kc/p"), "~/kc/prod-eu.yaml")
	wantValues(t, "kube add n ~", complete(t, ta, "kube", "add", "n", "~"), "~/")
	wantValues(t, "kube add n ~root/", complete(t, ta, "kube", "add", "n", "~root/"))
	abs := filepath.Join(ta.home, "kc") + "/d"
	wantValues(t, "kube add n <abs>/d", complete(t, ta, "kube", "add", "n", abs), abs+"ev-us.yaml")
	// import takes a folder: files are not offered.
	ans = complete(t, ta, "kube", "import", "kc/")
	wantValues(t, "kube import kc/", ans, "kc/nested/")
	if !ans.NoSpace {
		t.Errorf("kube import kc/: want NoSpace for folders only")
	}
	// --context lists the contexts of the file already typed.
	wantValues(t, "kube add n kc/dev-us.yaml --context ''", complete(t, ta, "kube", "add", "n", "kc/dev-us.yaml", "--context", ""), "dev-us")
	wantValues(t, "kube add n --context ''", complete(t, ta, "kube", "add", "n", "--context", ""))
}

func TestCompleteFileCap(t *testing.T) {
	ta := completeApp(t)
	dir := filepath.Join(ta.home, "many")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	for i := range fileMaxEntries + 50 {
		if err := os.WriteFile(filepath.Join(dir, fmt.Sprintf("f%03d", i)), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	got := complete(t, ta, "kube", "add", "n", dir+"/")
	if len(got.Candidates) != fileMaxEntries {
		t.Errorf("a folder of %d files gave %d candidates, want the cap %d", fileMaxEntries+50, len(got.Candidates), fileMaxEntries)
	}
}

func TestCompleteKubectlRelay(t *testing.T) {
	ta := completeApp(t)
	old := relayComplete
	t.Cleanup(func() { relayComplete = old })

	var gotWords []string
	var deadline time.Duration
	relayComplete = func(ctx context.Context, words []string) (protocol.CompleteAnswer, error) {
		gotWords = slices.Clone(words)
		if d, ok := ctx.Deadline(); ok {
			deadline = time.Until(d)
		}
		return protocol.CompleteAnswer{Candidates: []protocol.CompleteCandidate{
			{Value: "rollout", Description: "Manage the rollout of a resource"},
			{Value: "bad\x1bvalue"},
			{Value: "role", Description: "desc\x07with a bell"},
		}}, nil
	}
	ans := complete(t, ta, "kubectl", "rol")
	if !slices.Equal(gotWords, []string{"rol"}) {
		t.Errorf("relay got words %q, want [rol]", gotWords)
	}
	if deadline <= 0 || deadline > relayBudget {
		t.Errorf("relay deadline %v, want within the %v budget", deadline, relayBudget)
	}
	wantValues(t, "kubectl rol", ans, "role", "rollout")
	for _, c := range ans.Candidates {
		if strings.ContainsAny(c.Description, "\x07\x1b") {
			t.Errorf("candidate %q keeps a control character in %q", c.Value, c.Description)
		}
	}

	relayComplete = func(context.Context, []string) (protocol.CompleteAnswer, error) {
		return protocol.CompleteAnswer{}, errors.New("kubectl not found")
	}
	wantValues(t, "kubectl rol with a failing relay", complete(t, ta, "kubectl", "rol"))

	relayComplete = func(context.Context, []string) (protocol.CompleteAnswer, error) {
		panic("boom")
	}
	wantValues(t, "kubectl rol with a panicking relay", complete(t, ta, "kubectl", "rol"))
}

// TestCompleteKubectlParse checks how kubectl's own __complete output is read:
// value<TAB>description lines up to the :<directive> line (RESEARCH Pitfall 1).
func TestCompleteKubectlParse(t *testing.T) {
	home := t.TempDir()
	for _, f := range []string{"a.yaml", "b.json", "c.txt", "sub/.keep"} {
		p := filepath.Join(home, f)
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	cases := []struct {
		name, out, cur string
		want           []string
		noSpace        bool
	}{
		{"candidates", "rollout\tManage the rollout of a resource\nrun\tRun a pod\n:4\nCompletion ended with directive: ShellCompDirectiveNoFileComp\n", "r", []string{"rollout", "run"}, false},
		{"no space", "--namespace=\n:6\n", "--names", []string{"--namespace="}, true},
		{"active help dropped", "_activeHelp_ some help\npods\n:4\n", "", []string{"pods"}, false},
		{"error directive", "pods\n:1\n", "", nil, false},
		{"no directive", "pods\nrun\n", "", nil, false},
		{"file extensions", "yaml\njson\n:8\n", home + "/", []string{home + "/a.yaml", home + "/b.json", home + "/sub/"}, false},
		{"folders only", ":16\n", home + "/", []string{home + "/sub/"}, true},
		{"default file completion", ":0\n", home + "/", []string{home + "/a.yaml", home + "/b.json", home + "/c.txt", home + "/sub/"}, false},
		{"no file completion", ":4\n", home + "/", nil, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			ans := parseKubectlComplete([]byte(c.out), c.cur, home)
			if got := values(ans); !slices.Equal(got, c.want) {
				t.Errorf("candidates %q, want %q", got, c.want)
			}
			if ans.NoSpace != c.noSpace {
				t.Errorf("NoSpace = %v, want %v", ans.NoSpace, c.noSpace)
			}
		})
	}
	var b strings.Builder
	for i := range relayMaxCandidates + 20 {
		b.WriteString("pod-" + strconv.Itoa(i) + "\n")
	}
	b.WriteString(":4\n")
	if got := len(parseKubectlComplete([]byte(b.String()), "", home).Candidates); got != relayMaxCandidates {
		t.Errorf("%d lines gave %d candidates, want the cap %d", relayMaxCandidates+20, got, relayMaxCandidates)
	}
}

// TestRelayKubectl runs the real relay against a fake kubectl script on PATH:
// it is called as `kubectl __complete <words>` with KUBECTL_ACTIVE_HELP=0 and
// no stdin, and a kubectl slower than the budget gives an error.
func TestRelayKubectl(t *testing.T) {
	dir := t.TempDir()
	log := filepath.Join(dir, "log")
	script := "#!/bin/sh\nprintf '%s|' \"$@\" > " + log + "\necho \"active=$KUBECTL_ACTIVE_HELP\" >> " + log +
		"\nif [ \"$2\" = slow ]; then sleep 5; fi\nprintf 'rollout\\tManage\\n:4\\n'\n"
	if err := os.WriteFile(filepath.Join(dir, "kubectl"), []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	old := lookKubectl
	lookKubectl = func() (string, error) { return filepath.Join(dir, "kubectl"), nil }
	t.Cleanup(func() { lookKubectl = old })

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	ans, err := kubectlRelay(ctx, []string{"rol"})
	if err != nil {
		t.Fatalf("relay error: %v", err)
	}
	wantValues(t, "relay rol", ans, "rollout")
	data, err := os.ReadFile(log)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := string(data), "__complete|rol|active=0\n"; got != want {
		t.Errorf("fake kubectl saw %q, want %q", got, want)
	}

	start := time.Now()
	ctx2, cancel2 := context.WithTimeout(context.Background(), relayBudget)
	defer cancel2()
	if _, err := kubectlRelay(ctx2, []string{"slow"}); err == nil {
		t.Errorf("a kubectl slower than the budget gave no error")
	}
	if el := time.Since(start); el > 2*time.Second {
		t.Errorf("the slow relay took %v, want it cut near the %v budget", el, relayBudget)
	}

	lookKubectl = func() (string, error) { return "", errors.New("not found") }
	if _, err := kubectlRelay(context.Background(), []string{"rol"}); err == nil {
		t.Errorf("no kubectl on PATH gave no error")
	}
}

// TestCompleteKubectlPinned (B-WR-06, D-23): Tab on a terminal or global
// cluster pinned to a context asks kubectl with that context in front, the
// rule the wrapper follows, so the candidates come from the cluster the
// command will run on. A target flag the user typed, a local-only verb, a
// word that is no known verb, an unpinned cluster and an unusable kube.yaml
// relay the words unchanged.
func TestCompleteKubectlPinned(t *testing.T) {
	setup := func(t *testing.T) (*testApp, string, *[]string) {
		ta := newTestApp(t)
		ta.StateDir = filepath.Join(ta.home, ".local", "state", "my-workspace")
		ta.Ctx.StateDir = ta.StateDir
		t.Setenv("HOME", ta.home)
		file := ta.writeKC(t, "shared.yaml", kubeconfigBody("prod", "prod", "staging"))
		reg := "schema: 1\nclusters:\n" +
			"- name: stage\n  kubeconfig: " + file + "\n  context: staging\n  server: https://api.staging.example.test\n  pinned: true\n  production: false\n" +
			"- name: prod\n  kubeconfig: " + file + "\n  context: prod\n  server: https://api.prod.example.test\n"
		if err := os.WriteFile(ta.registry, []byte(reg), 0o600); err != nil {
			t.Fatal(err)
		}
		var got []string
		old := relayComplete
		relayComplete = func(_ context.Context, words []string) (protocol.CompleteAnswer, error) {
			got = slices.Clone(words)
			return protocol.CompleteAnswer{Candidates: []protocol.CompleteCandidate{{Value: "web"}}}, nil
		}
		t.Cleanup(func() { relayComplete = old })
		return ta, file, &got
	}
	relayed := func(t *testing.T, ta *testApp, got *[]string, words []string, want ...string) {
		t.Helper()
		*got = nil
		wantValues(t, fmt.Sprintf("kubectl %q", words), complete(t, ta, "kubectl", words...), "web")
		if !slices.Equal(*got, want) {
			t.Errorf("kubectl %q relayed %q, want %q", words, *got, want)
		}
	}

	t.Run("terminal", func(t *testing.T) {
		ta, file, got := setup(t)
		t.Setenv("KUBECONFIG", file)
		t.Setenv("MW_KUBE_CLUSTER", "stage")
		relayed(t, ta, got, []string{"delete", "pod", ""}, "--context=staging", "delete", "pod", "")
		relayed(t, ta, got, []string{"-n", "shop", "get", "pods", "w"}, "--context=staging", "-n", "shop", "get", "pods", "w")
		for _, words := range [][]string{
			{"--context", "prod", "delete", "pod", ""},
			{"--context=prod", "delete", "pod", ""},
			{"--kubeconfig", file, "get", "pods", ""},
			{"-s", "https://x.example.test", "get", "pods", ""},
			{"config", "use-context", ""},
			{"my-plugin", "a", ""},
			{"del"},
		} {
			relayed(t, ta, got, words, words...)
		}
		t.Setenv("MW_KUBE_CLUSTER", "prod")
		relayed(t, ta, got, []string{"delete", "pod", ""}, "delete", "pod", "")
	})
	t.Run("global", func(t *testing.T) {
		ta, file, got := setup(t)
		t.Setenv("KUBECONFIG", "")
		t.Setenv("MW_KUBE_CLUSTER", "")
		if err := os.MkdirAll(filepath.Join(ta.home, ".kube"), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(file, filepath.Join(ta.home, ".kube", "config")); err != nil {
			t.Fatal(err)
		}
		relayed(t, ta, got, []string{"delete", "pod", ""}, "delete", "pod", "")
		if err := updateState(ta.StateDir, func(s *State) bool { s.Global = "stage"; return true }); err != nil {
			t.Fatal(err)
		}
		relayed(t, ta, got, []string{"delete", "pod", ""}, "--context=staging", "delete", "pod", "")
	})
	t.Run("broken kube.yaml", func(t *testing.T) {
		ta, file, got := setup(t)
		t.Setenv("KUBECONFIG", file)
		t.Setenv("MW_KUBE_CLUSTER", "stage")
		if err := os.WriteFile(ta.registry, []byte("schema: 1\nclusters: [unclosed\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		relayed(t, ta, got, []string{"delete", "pod", ""}, "delete", "pod", "")
	})
}
