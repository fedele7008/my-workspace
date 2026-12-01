package shelltest

import (
	"bytes"
	"os"
	"os/exec"
	"regexp"
	"sort"
	"strings"
	"testing"
)

// kubePromptShells are the shells TestKubePrompt covers.
var kubePromptShells = []Shell{Bash, Zsh, Fish}

// promptIndexBody is the prompt index for the clusters of kubePromptHome:
// dev-us (no color, the global one), prod-eu (production, green that must
// never show), stage (yellow) and two clusters sharing one file.
func promptIndexBody(h *Home, devProd string) string {
	line := func(name, prod, color, global, file string) string {
		return name + "\t" + prod + "\t" + color + "\t" + global + "\t" + h.Path("kc/"+file+".yaml") + "\n"
	}
	return line("dev-us", devProd, "-", "1", "dev-us") +
		line("prod-eu", "1", "green", "0", "prod-eu") +
		line("stage", "0", "yellow", "0", "stage") +
		line("shared-a", "0", "-", "0", "shared") +
		line("shared-b", "1", "-", "0", "shared")
}

// kubePromptHome is a home with the kube add-on enabled, a kubeconfig file
// per cluster under $HOME/kc, the prompt index in the state dir the harness
// home resolves, an empty directory for the no-external-program runs and no
// ~/.kube/config.
func kubePromptHome(t *testing.T) *Home {
	t.Helper()
	h := NewHome(t)
	h.WriteConfig("schema: 1\naddons:\n  kube:\n    enabled: true\n")
	for _, n := range []string{"dev-us", "prod-eu", "stage", "shared", "other"} {
		h.WriteFile("kc/"+n+".yaml", "apiVersion: v1\nkind: Config\ncurrent-context: "+n+"\n")
	}
	h.WriteFile(".local/state/my-workspace/kube/prompt.tsv", promptIndexBody(h, "0"))
	if err := os.MkdirAll(h.Path("empty"), 0o755); err != nil {
		t.Fatal(err)
	}
	return h
}

// promptIndexPath is where kubePromptHome keeps the prompt index.
func promptIndexPath(h *Home) string { return h.Path(".local/state/my-workspace/kube/prompt.tsv") }

// TestKubePrompt (KUBE-09, D-14, D-15, D-16, D-27): with the kube add-on
// enabled, init defines mw_kube_prompt and leaves the prompt alone. From the
// index alone the function prints [k8s:dev-us], a red [k8s:PROD prod-eu], a
// yellow stage, [k8s:dev-us*] for the global cluster, a red [k8s:?] for every
// target it cannot vouch for and nothing when there is no cluster at all;
// NO_COLOR removes the escapes and --ps1 wraps them for the prompt width. A
// production flag switched on in the index shows on the next call. Every case
// prints the same with PATH set to an empty directory, so the function runs no
// external program. The init the test sources passes the shell's syntax gate.
func TestKubePrompt(t *testing.T) {
	RequireContainer(t)
	t.Run(Lane(), func(t *testing.T) {
		for _, sh := range kubePromptShells {
			t.Run(string(sh), func(t *testing.T) { kubePromptIn(t, sh) })
		}
	})
}

// promptCase is one call of the prompt function: the variables set for it,
// what ~/.kube/config is, the arguments and the expected text and color.
type promptCase struct {
	name string
	env  map[string]string
	// kube is what ~/.kube/config is for the case: "" none, "link:<file>" a
	// symlink to $HOME/kc/<file>.yaml, "dangling" a symlink to nothing, "real"
	// an unregistered regular file.
	kube string
	ps1  bool
	text string // the printed text without escapes ("" prints nothing)
	sgr  string // the expected color code, "" for none
	// global marks the case that resolves ~/.kube/config, which a fish
	// without the path builtin may do with one readlink.
	global bool
	// index, when set, replaces the index before the case.
	index string
}

func kubePromptIn(t *testing.T, sh Shell) {
	h := kubePromptHome(t)
	kc := func(n string) string { return h.Path("kc/" + n + ".yaml") }

	// The init the sessions source is well formed and quiet.
	cmd := exec.Command(coreBin, "init", string(sh))
	cmd.Dir, cmd.Env = h.Dir, h.Env()
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		t.Fatalf("my-workspace init %s: %v\nstderr:\n%s", sh, err, stderr.String())
	}
	if stderr.Len() != 0 {
		t.Errorf("my-workspace init %s warned:\n%s", sh, stderr.String())
	}
	if !strings.Contains(stdout.String(), "mw_kube_prompt") {
		t.Fatalf("init %s does not define mw_kube_prompt:\n%s", sh, stdout.String())
	}
	file := h.Path("out/init-kube." + string(sh))
	if err := os.WriteFile(file, stdout.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	if rc, errOut := runSyntaxGate(t, h, sh, file); rc != 0 || errOut != "" {
		t.Fatalf("%s syntax gate on the kube init: rc = %d, stderr = %q", sh, rc, errOut)
	}

	s := Start(t, h, sh, Interactive, StartOpts{})
	if got := s.TypeOf("mw_kube_prompt"); got != "function" {
		t.Fatalf("type of mw_kube_prompt = %q, want function\ntranscript:\n%s", got, s.Transcript())
	}
	switch sh {
	case Fish:
		s.Run(`functions fish_prompt fish_right_prompt > "$MW_OUT/ps1" 2>/dev/null`)
	case Zsh:
		s.Run(`printf %s "$PS1$PROMPT$RPROMPT" > "$MW_OUT/ps1"`)
	default:
		s.Run(`printf %s "$PS1${PROMPT_COMMAND-}" > "$MW_OUT/ps1"`)
	}
	if b, _ := os.ReadFile(h.Path("out/ps1")); strings.Contains(string(b), "mw_kube_prompt") {
		t.Errorf("init put mw_kube_prompt into the prompt: %q", b)
	}

	// pathBuiltin: fish without the path builtin (older than 3.5) may run one
	// readlink in the global case, the documented exception.
	pathBuiltin := true
	if sh == Fish {
		_ = os.Remove(h.Path("out/pb"))
		s.Run(`contains -- path (builtin -n); and echo yes > "$MW_OUT/pb"`)
		_, err := os.Stat(h.Path("out/pb"))
		pathBuiltin = err == nil
	}

	const red, yellow = "31", "33"
	cases := []promptCase{
		{name: "nothing to show", text: ""},
		{name: "dev", env: map[string]string{"KUBECONFIG": kc("dev-us")}, text: "[k8s:dev-us]"},
		{name: "production", env: map[string]string{"KUBECONFIG": kc("prod-eu")}, text: "[k8s:PROD prod-eu]", sgr: red},
		{name: "color", env: map[string]string{"KUBECONFIG": kc("stage")}, text: "[k8s:stage]", sgr: yellow},
		{name: "NO_COLOR", env: map[string]string{"KUBECONFIG": kc("prod-eu"), "NO_COLOR": "1"}, text: "[k8s:PROD prod-eu]"},
		{name: "ps1", env: map[string]string{"KUBECONFIG": kc("prod-eu")}, ps1: true, text: "[k8s:PROD prod-eu]", sgr: red},
		{name: "ps1 without color", env: map[string]string{"KUBECONFIG": kc("dev-us")}, ps1: true, text: "[k8s:dev-us]"},
		{name: "global", kube: "link:dev-us", text: "[k8s:dev-us*]", global: true},
		{name: "KUBECONFIG wins over global", env: map[string]string{"KUBECONFIG": kc("stage")}, kube: "link:dev-us", text: "[k8s:stage]", sgr: yellow},
		{name: "unregistered real file", kube: "real", text: "[k8s:?]", sgr: red},
		{name: "dangling link", kube: "dangling", text: "[k8s:?]", sgr: red},
		{name: "KUBECONFIG list", env: map[string]string{"KUBECONFIG": kc("dev-us") + ":" + kc("stage")}, text: "[k8s:?]", sgr: red},
		{name: "unregistered KUBECONFIG", env: map[string]string{"KUBECONFIG": kc("other")}, text: "[k8s:?]", sgr: red},
		{name: "shared file without a cluster", env: map[string]string{"KUBECONFIG": kc("shared")}, text: "[k8s:?]", sgr: red},
		{name: "shared file, cluster a", env: map[string]string{"KUBECONFIG": kc("shared"), "MW_KUBE_CLUSTER": "shared-a"}, text: "[k8s:shared-a]"},
		{name: "shared file, cluster b", env: map[string]string{"KUBECONFIG": kc("shared"), "MW_KUBE_CLUSTER": "shared-b"}, text: "[k8s:PROD shared-b]", sgr: red},
		{name: "production switched on", env: map[string]string{"KUBECONFIG": kc("dev-us")}, index: promptIndexBody(h, "1"), text: "[k8s:PROD dev-us]", sgr: red},
		{name: "unreadable index", env: map[string]string{"KUBECONFIG": kc("dev-us")}, index: "-", text: "[k8s:?]", sgr: red},
		{name: "no index, nothing to show", index: "-", text: ""},
	}
	// The cases share one live shell, so they run in order in this test (a
	// subtest must not fail the session's own test).
	for _, c := range cases {
		arrangeKube(t, h, c.kube)
		_ = os.Remove(promptIndexPath(h))
		switch c.index {
		case "":
			h.WriteFile(".local/state/my-workspace/kube/prompt.tsv", promptIndexBody(h, "0"))
		case "-":
		default:
			h.WriteFile(".local/state/my-workspace/kube/prompt.tsv", c.index)
		}
		mark := len(s.Transcript())
		if r := s.Run(promptLine(sh, h, c)); r.RC != 0 {
			t.Errorf("%s: the prompt step rc = %d\ntranscript:\n%s", c.name, r.RC, s.Transcript()[mark:])
			continue
		}
		got, _ := os.ReadFile(h.Path("out/p"))
		checkPrompt(t, sh, c, string(got))
		bare, _ := os.ReadFile(h.Path("out/q"))
		if !pathBuiltin && c.global {
			continue
		}
		if string(bare) != string(got) {
			t.Errorf("%s: with PATH empty the prompt printed %q, with PATH %q: it runs an external program", c.name, bare, got)
		}
	}
}

// arrangeKube makes ~/.kube/config what kube says (see promptCase.kube).
func arrangeKube(t *testing.T, h *Home, kube string) {
	t.Helper()
	cfg := h.Path(".kube/config")
	if err := os.MkdirAll(h.Path(".kube"), 0o700); err != nil {
		t.Fatal(err)
	}
	_ = os.Remove(cfg)
	var err error
	switch {
	case kube == "":
	case kube == "real":
		err = os.WriteFile(cfg, []byte("apiVersion: v1\nkind: Config\n# the user's own\n"), 0o600)
	case kube == "dangling":
		err = os.Symlink(h.Path("kc/missing.yaml"), cfg)
	case strings.HasPrefix(kube, "link:"):
		err = os.Symlink(h.Path("kc/"+strings.TrimPrefix(kube, "link:")+".yaml"), cfg)
	default:
		t.Fatalf("unknown ~/.kube/config arrangement %q", kube)
	}
	if err != nil {
		t.Fatal(err)
	}
}

// promptLine is the command line of one case: clear the variables, set the
// case's own, print the prompt into $MW_OUT/p, then again with PATH set to an
// empty directory into $MW_OUT/q, and put PATH back.
func promptLine(sh Shell, h *Home, c promptCase) string {
	args := ""
	if c.ps1 {
		args = " --ps1"
	}
	var b strings.Builder
	if sh == Fish {
		b.WriteString("set -e KUBECONFIG; set -e NO_COLOR; set -e MW_KUBE_CLUSTER")
		for _, k := range sortedKeys(c.env) {
			b.WriteString("; set -gx " + k + " '" + c.env[k] + "'")
		}
		// The harness TERM is dumb, which has no colors for set_color; a fish
		// user's terminal does, so each call runs with TERM=xterm-256color.
		b.WriteString(`; begin; set -lx TERM xterm-256color; mw_kube_prompt` + args + ` > "$MW_OUT/p"; end`)
		b.WriteString(`; set -g __mw_sp $PATH; set -gx PATH '` + h.Path("empty") + `'`)
		b.WriteString(`; begin; set -lx TERM xterm-256color; mw_kube_prompt` + args + ` > "$MW_OUT/q"; end; set -gx PATH $__mw_sp`)
		return b.String()
	}
	b.WriteString("unset KUBECONFIG NO_COLOR MW_KUBE_CLUSTER")
	for _, k := range sortedKeys(c.env) {
		b.WriteString("; export " + k + "='" + c.env[k] + "'")
	}
	b.WriteString(`; mw_kube_prompt` + args + ` > "$MW_OUT/p"`)
	b.WriteString(`; __mw_sp=$PATH; PATH='` + h.Path("empty") + `'`)
	b.WriteString(`; mw_kube_prompt` + args + ` > "$MW_OUT/q"; PATH=$__mw_sp`)
	return b.String()
}

func sortedKeys(m map[string]string) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// escapes matches the escape sequences a prompt may print: SGR sequences and
// fish's set_color extras (charset selection), plus the bash and zsh width
// markers.
var escapes = regexp.MustCompile("\x1b\\[[0-9;]*m|\x1b\\(B|\x01|\x02|%\\{|%\\}")

// checkPrompt compares one printed prompt with the case. bash and zsh are
// compared byte for byte; fish, whose set_color picks the terminal's own
// sequences, must print the text with the escapes removed and the color code.
func checkPrompt(t *testing.T, sh Shell, c promptCase, got string) {
	t.Helper()
	if c.sgr == "" {
		if got != c.text {
			t.Errorf("%s: prompt printed %q, want %q (no color)", c.name, got, c.text)
		}
		return
	}
	if sh == Fish {
		if plain := escapes.ReplaceAllString(got, ""); plain != c.text {
			t.Errorf("%s: prompt printed %q (text %q), want text %q", c.name, got, plain, c.text)
		}
		if !regexp.MustCompile("\x1b\\[(1;)?" + c.sgr + "m").MatchString(got) {
			t.Errorf("%s: prompt printed %q, want color code %s", c.name, got, c.sgr)
		}
		return
	}
	on, off := "\x1b["+c.sgr+"m", "\x1b[0m"
	if c.ps1 {
		if sh == Zsh {
			on, off = "%{"+on+"%}", "%{"+off+"%}"
		} else {
			on, off = "\x01"+on+"\x02", "\x01"+off+"\x02"
		}
	}
	if want := on + c.text + off; got != want {
		t.Errorf("%s: prompt printed %q, want %q", c.name, got, want)
	}
}

// kubeLiveHome is a home with the kube add-on enabled and nothing
// registered: two kubeconfig files under $HOME/kc (dev-us and staging), no
// kube.yaml, no prompt index and no ~/.kube/config. The live test builds the
// registry through the real commands.
func kubeLiveHome(t *testing.T) *Home {
	t.Helper()
	h := NewHome(t)
	h.WriteConfig("schema: 1\naddons:\n  kube:\n    enabled: true\n")
	for _, n := range []string{"dev-us", "staging"} {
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
	}
	return h
}

// TestKubePromptLive (KUBE-09, D-15, D-27, T-05-32): the prompt index is kept
// by the real commands. In a live shell, kube add and kube prod off then kc
// dev-us make mw_kube_prompt print [k8s:dev-us]; kube prod on shows PROD on
// the very next prompt without a switch; kc dev-us --global (typed name) and
// kc --unset show the global [k8s:PROD dev-us*]. With the state dir's kube
// folder read-only, a registry edit still succeeds, warns naming status, and
// leaves no stale index, so the prompt shows the red [k8s:?]; kube status
// heals it once the folder is writable again. kube color staging yellow then
// kc staging prints it in yellow, and NO_COLOR prints no escape. bash and
// fish run in lane latest, bash and zsh in lane min.
func TestKubePromptLive(t *testing.T) {
	RequireContainer(t)
	var shells []Shell
	switch Lane() {
	case "latest":
		shells = []Shell{Bash, Fish}
	case "min":
		shells = []Shell{Bash, Zsh}
	default:
		t.Skipf("lane %q: TestKubePromptLive runs in lanes min and latest", Lane())
	}
	t.Run(Lane(), func(t *testing.T) {
		for _, sh := range shells {
			t.Run(string(sh), func(t *testing.T) { kubePromptLiveIn(t, sh) })
		}
	})
}

// livePrompt runs mw_kube_prompt in s as the terminal is now (NO_COLOR set
// for that one call when noColor) and returns what it printed.
func livePrompt(t *testing.T, s *Session, h *Home, sh Shell, noColor bool) string {
	t.Helper()
	_ = os.Remove(h.Path("out/p"))
	line := `mw_kube_prompt > "$MW_OUT/p"`
	switch {
	case sh == Fish && noColor:
		line = `begin; set -lx TERM xterm-256color; set -lx NO_COLOR 1; ` + line + `; end`
	case sh == Fish:
		// The harness TERM is dumb; see promptLine.
		line = `begin; set -lx TERM xterm-256color; ` + line + `; end`
	case noColor:
		line = `(export NO_COLOR=1; ` + line + `)`
	}
	mark := len(s.Transcript())
	if r := s.Run(line); r.RC != 0 {
		t.Fatalf("mw_kube_prompt rc = %d\ntranscript:\n%s", r.RC, s.Transcript()[mark:])
	}
	got, err := os.ReadFile(h.Path("out/p"))
	if err != nil {
		t.Fatal(err)
	}
	return string(got)
}

func kubePromptLiveIn(t *testing.T, sh Shell) {
	h := kubeLiveHome(t)
	index := promptIndexPath(h)
	kubeDir := h.Path(".local/state/my-workspace/kube")
	s := Start(t, h, sh, Interactive, StartOpts{})
	run := func(cmdline string) string {
		t.Helper()
		mark := len(s.Transcript())
		if r := s.Run(cmdline); r.RC != 0 {
			t.Fatalf("%s: rc = %d\ntranscript:\n%s", cmdline, r.RC, s.Transcript()[mark:])
		}
		return s.Transcript()[mark:]
	}
	const red = "31"

	run("kube add dev-us '" + h.Path("kc/dev-us.yaml") + "'")
	run("kube prod off dev-us --yes")
	run("kc dev-us")
	checkPrompt(t, sh, promptCase{name: "after kc dev-us", text: "[k8s:dev-us]"}, livePrompt(t, s, h, sh, false))

	run("kube prod on dev-us")
	checkPrompt(t, sh, promptCase{name: "after kube prod on", text: "[k8s:PROD dev-us]", sgr: red}, livePrompt(t, s, h, sh, false))

	mark := len(s.Transcript())
	if r := s.RunKeys("kc dev-us --global", Key{WaitFor: "press Enter to cancel", Send: "dev-us\n"}); r.RC != 0 {
		t.Fatalf("kc dev-us --global rc = %d\ntranscript:\n%s", r.RC, s.Transcript()[mark:])
	}
	run("kc --unset")
	checkPrompt(t, sh, promptCase{name: "global after kc --unset", text: "[k8s:PROD dev-us*]", sgr: red}, livePrompt(t, s, h, sh, false))

	// A read-only kube folder: the edit happens, the old index does not stay.
	if err := os.Chmod(kubeDir, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(kubeDir, 0o700) })
	out := run("kube prod off dev-us --yes")
	if !strings.Contains(out, "prompt index not updated; run 'kube status' to retry") {
		t.Errorf("an index that cannot be written did not warn\ntranscript:\n%s", out)
	}
	if b, err := os.ReadFile(index); err == nil && len(b) != 0 {
		t.Errorf("the old index stayed after a failed write: %q", b)
	}
	checkPrompt(t, sh, promptCase{name: "index not written", text: "[k8s:?]", sgr: red}, livePrompt(t, s, h, sh, false))
	if err := os.Chmod(kubeDir, 0o700); err != nil {
		t.Fatal(err)
	}
	run("kube status")
	checkPrompt(t, sh, promptCase{name: "healed by kube status", text: "[k8s:dev-us*]"}, livePrompt(t, s, h, sh, false))

	// kube color (D-16): a non-production cluster shows its own color, and
	// NO_COLOR prints no escape at all.
	run("kube add staging '" + h.Path("kc/staging.yaml") + "'")
	run("kube prod off staging --yes")
	run("kube color staging yellow")
	run("kc staging")
	checkPrompt(t, sh, promptCase{name: "kube color staging yellow", text: "[k8s:staging]", sgr: "33"}, livePrompt(t, s, h, sh, false))
	if got := livePrompt(t, s, h, sh, true); strings.ContainsRune(got, '\x1b') || got != "[k8s:staging]" {
		t.Errorf("with NO_COLOR the prompt printed %q, want [k8s:staging] without escapes", got)
	}
}
