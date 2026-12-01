package shelltest

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"my-workspace/internal/kubeaddon"
)

// reviewfixOracle is the shared fixture of the Phase 05 review-fix oracles: the
// loopback hit server, a HOME whose ~/.kube/config is context ctx-a on tag "a",
// and the environment the real kubectl runs with there.
type reviewfixOracle struct {
	hs   *hitServer
	h    *Home
	home string
	env  []string
}

func newReviewfixOracle(t *testing.T) *reviewfixOracle {
	t.Helper()
	RequireContainer(t)
	requireRealKubectl(t)
	o := &reviewfixOracle{hs: newHitServer(t), h: NewHome(t)}
	o.home = o.h.Path("home-a")
	o.write(t, filepath.Join(o.home, ".kube", "config"),
		oracleKubeconfig(o.hs, "ctx-a", [][2]string{{"ctx-a", "cl-a"}}, [][2]string{{"cl-a", "a"}}))
	o.env = []string{"HOME=" + o.home, "PATH=/usr/bin:/bin"}
	return o
}

func (o *reviewfixOracle) write(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

// contacted runs the real kubectl with args (and extra env) and returns the
// one server tag it contacted ("" for none); several tags fail the test.
func (o *reviewfixOracle) contacted(t *testing.T, extra []string, args []string) string {
	t.Helper()
	o.hs.reset()
	r := runRealKubectl(t, o.home, append(append([]string{}, o.env...), extra...), args)
	got := tags(o.hs.seen())
	switch len(got) {
	case 0:
		return ""
	case 1:
		return got[0]
	}
	t.Fatalf("kubectl %q contacted several servers %v\noutput:\n%s", args, got, r.out)
	return ""
}

// TestKubeKubercOracle (A-CR-03, A-CR-04, D-29): the kuberc shapes the guard
// now reads, proved against the pinned real kubectl. For each kuberc the real
// kubectl contacts the server the kuberc picks (tag x), not the context's
// (tag a), and kubeaddon.Resolve on the same argv and environment flags the
// call as retargeted with no context to confirm (A-WR-07), so the guard never
// vouches for, or asks about, the context's cluster.
func TestKubeKubercOracle(t *testing.T) {
	o := newReviewfixOracle(t)
	x := o.hs.url("x")
	raw := []string{"get", "--raw", "/healthz"}
	for _, row := range []struct {
		name, body string
		args       []string
	}{
		{"v1beta1 default", "apiVersion: kubectl.config.k8s.io/v1beta1\nkind: Preference\ndefaults:\n- command: get\n  options:\n  - name: server\n    default: " + x + "\n", raw},
		{"v1alpha1 override", "apiVersion: kubectl.config.k8s.io/v1alpha1\nkind: Preference\noverrides:\n- command: get\n  flags:\n  - name: server\n    default: " + x + "\n", raw},
		{"Preference in the second document", "apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: x\n---\napiVersion: kubectl.config.k8s.io/v1beta1\nkind: Preference\ndefaults:\n- command: get\n  options:\n  - name: server\n    default: " + x + "\n", raw},
		{"alias option", "apiVersion: kubectl.config.k8s.io/v1beta1\nkind: Preference\naliases:\n- name: kg\n  command: get\n  options:\n  - name: server\n    default: " + x + "\n", []string{"kg", "--raw", "/healthz"}},
		{"alias prependArgs", "apiVersion: kubectl.config.k8s.io/v1beta1\nkind: Preference\naliases:\n- name: kg\n  command: get\n  prependArgs:\n  - --server=" + x + "\n", []string{"kg", "--raw", "/healthz"}},
	} {
		t.Run(row.name, func(t *testing.T) {
			kuberc := o.h.Path("kuberc-" + strings.ReplaceAll(row.name, " ", "-"))
			o.write(t, kuberc, row.body)
			extra := []string{"KUBERC=" + kuberc}
			if got := o.contacted(t, extra, row.args); got != "x" {
				t.Fatalf("kubectl %q with the kuberc contacted %q, want x", row.args, got)
			}
			env := append(append([]string{}, o.env...), extra...)
			tg := kubeaddon.Resolve(kubeaddon.Scan(row.args), func(k string) string { return envValue(env, k) }, o.home)
			if !tg.Retarget || tg.Server != "" || tg.Context != "" || !strings.Contains(tg.Why(), "kuberc") {
				t.Errorf("Resolve(%q): retarget=%v context %q server %q why %q; want a kuberc retarget with no context or server", row.args, tg.Retarget, tg.Context, tg.Server, tg.Why())
			}
		})
	}
}

// TestKubeKubercFlagOracle (A-WR-05): kubectl reads --kuberc from argv as
// text before it parses flags: the first one wins and a value is cut at its
// second =. With a retargeting kuberc first and a clean one last, or a
// retargeting /x behind --kuberc= with =ignored after it, the real kubectl
// contacts the kuberc's server (tag x), and Resolve retargets.
func TestKubeKubercFlagOracle(t *testing.T) {
	o := newReviewfixOracle(t)
	x := o.hs.url("x")
	moves := o.h.Path("k/moves")
	o.write(t, moves, "apiVersion: kubectl.config.k8s.io/v1beta1\nkind: Preference\ndefaults:\n- command: get\n  options:\n  - name: server\n    default: "+x+"\n")
	clean := o.h.Path("k/clean")
	o.write(t, clean, "apiVersion: kubectl.config.k8s.io/v1beta1\nkind: Preference\n")
	for _, args := range [][]string{
		{"--kuberc=" + moves, "get", "--raw", "/healthz", "--kuberc=" + clean},
		{"--kuberc", moves, "get", "--raw", "/healthz", "--kuberc", clean},
		{"--kuberc=" + moves + "=ignored", "get", "--raw", "/healthz"},
	} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			if got := o.contacted(t, nil, args); got != "x" {
				t.Fatalf("kubectl %q contacted %q, want x", args, got)
			}
			tg := kubeaddon.Resolve(kubeaddon.Scan(args), func(k string) string { return envValue(o.env, k) }, o.home)
			if !tg.Retarget || !strings.Contains(tg.Why(), "kuberc") {
				t.Errorf("Resolve(%q): retarget=%v why %q; want a kuberc retarget", args, tg.Retarget, tg.Why())
			}
		})
	}
}

// TestKubeDryRunBypassOracle (A-CR-01, D-11): the real kubectl ignores
// --dry-run for --raw (delete, create, replace) and reads --dry_run as
// --dry-run, so each row sends a write the server would persist (no dryRun
// All); the guard must never class such a call read-only.
func TestKubeDryRunBypassOracle(t *testing.T) {
	o := newReviewfixOracle(t)
	pod := o.h.Path("pod.json")
	o.write(t, pod, `{"apiVersion":"v1","kind":"Pod","metadata":{"name":"x"}}`)
	for _, row := range []struct {
		name, method, path string
		args               []string
	}{
		{"delete --raw", "DELETE", "/a/api/v1/namespaces/default/pods/x", []string{"delete", "--raw", "/api/v1/namespaces/default/pods/x", "--dry-run=server"}},
		{"create --raw", "POST", "/a/api/v1/namespaces/default/pods", []string{"create", "--raw", "/api/v1/namespaces/default/pods", "-f", pod, "--dry-run=server"}},
		{"replace --raw", "PUT", "/a/api/v1/namespaces/default/pods/x", []string{"replace", "--raw", "/api/v1/namespaces/default/pods/x", "-f", pod, "--dry-run=client"}},
		{"--dry_run=none last", "DELETE", "/a/api/v1/namespaces/default/pods/x", []string{"delete", "pod", "x", "--dry-run=server", "--dry_run=none", "--wait=false"}},
	} {
		t.Run(row.name, func(t *testing.T) {
			o.hs.reset()
			r := runRealKubectl(t, o.home, o.env, row.args)
			var found bool
			for _, hh := range o.hs.seen() {
				if hh.Method == row.method && hh.Path == row.path {
					found = true
					if hh.dryRun() {
						t.Errorf("kubectl %q sent %s as a dry run; the premise is gone", row.args, hh)
					}
				}
			}
			if !found {
				t.Fatalf("kubectl %q sent %v, want %s %s (rc=%d)\noutput:\n%s", row.args, o.hs.seen(), row.method, row.path, r.rc, r.out)
			}
			if _, class := kubeaddon.Classify(kubeaddon.Scan(row.args)); class == kubeaddon.ReadOnly {
				t.Errorf("Classify(Scan(%q)) = read-only; kubectl writes", row.args)
			}
		})
	}
}

// helpFlagLine is one flag line of `kubectl <cmd> --help` with a shorthand:
// "    -A, --all-namespaces=false:" (a string default is quoted).
var helpFlagLine = regexp.MustCompile(`(?m)^    -([A-Za-z]), --([a-z0-9-]+)=(.*):$`)

// helpCommandHeader starts a list of sub-commands in kubectl's help, such as
// "Available Commands:" or "Basic Commands (Beginner):".
var helpCommandHeader = regexp.MustCompile(`^[A-Z][A-Za-z ,()]*Commands( \([^)]*\))?:$`)

// helpCommandLine is one entry of such a list: "  create   Create a resource".
var helpCommandLine = regexp.MustCompile(`^  ([a-z][a-z0-9-]*)  +\S`)

// helpCommands lists the sub-commands a help text names.
func helpCommands(help string) []string {
	var out []string
	in := false
	for _, l := range strings.Split(help, "\n") {
		switch {
		case helpCommandHeader.MatchString(l):
			in = true
		case strings.TrimSpace(l) == "":
			in = false
		case in:
			if m := helpCommandLine.FindStringSubmatch(l); m != nil {
				out = append(out, m[1])
			}
		}
	}
	return out
}

// kubectlHelpTree is `kubectl <cmd> --help` of every kubectl command up to
// three words deep (help aside), keyed by the command path, read from the
// pinned kubectl with a HOME that has no kubeconfig.
func kubectlHelpTree(t *testing.T, o *reviewfixOracle) map[string]string {
	t.Helper()
	empty := o.h.Path("home-none")
	if err := os.MkdirAll(empty, 0o700); err != nil {
		t.Fatal(err)
	}
	help := func(path []string) string {
		t.Helper()
		r := runRealKubectl(t, empty, []string{"HOME=" + empty, "PATH=/usr/bin:/bin"}, append(append([]string{}, path...), "--help"))
		if r.rc != 0 {
			t.Fatalf("kubectl %q --help rc=%d\noutput:\n%s", path, r.rc, r.out)
		}
		return r.out
	}
	tree := map[string]string{}
	queue := [][]string{nil}
	for len(queue) > 0 {
		path := queue[0]
		queue = queue[1:]
		text := help(path)
		if len(path) > 0 {
			tree[strings.Join(path, " ")] = text
		}
		if len(path) == 3 {
			continue
		}
		for _, c := range helpCommands(text) {
			next := append(append([]string{}, path...), c)
			if _, done := tree[strings.Join(next, " ")]; !done && c != "help" {
				queue = append(queue, next)
			}
		}
	}
	return tree
}

// TestKubeShorthandOracle (A-CR-02): every shorthand letter of every kubectl
// command, read from the pinned kubectl's own help, is scanned as pflag reads
// it. For each command and letter, `<cmd> -<letter>s URL`: after a boolean
// letter the s is -s (the call is retargeted), after a value letter the s is
// that letter's value (no retarget, nothing ambiguous). A new letter or a
// changed kind in a kubectl bump fails here until shortKind follows. The real
// kubectl also proves the groups the review found: each row contacts the -s
// server (tag x), and the scan retargets.
func TestKubeShorthandOracle(t *testing.T) {
	o := newReviewfixOracle(t)
	cmds := kubectlHelpTree(t, o)
	letters := 0
	for key, text := range cmds {
		path := strings.Fields(key)
		for _, m := range helpFlagLine.FindAllStringSubmatch(text, -1) {
			letters++
			isBool := m[3] == "false" || m[3] == "true"
			args := append(append([]string{}, path...), "-"+m[1]+"s", "https://prod.example.test")
			sc := kubeaddon.Scan(args)
			switch {
			case isBool && !sc.Retarget:
				t.Errorf("kubectl %s: -%s (--%s) is a boolean, so -%ss is -s; Scan(%q) does not retarget", key, m[1], m[2], m[1], args)
			case !isBool && (sc.Retarget || sc.Ambiguous):
				t.Errorf("kubectl %s: -%s (--%s=%s) takes a value, so -%ss is its value; Scan(%q) = retarget %v ambiguous %v", key, m[1], m[2], m[3], m[1], args, sc.Retarget, sc.Ambiguous)
			}
		}
	}
	if len(cmds) < 60 || letters < 80 {
		t.Fatalf("read %d commands and %d shorthand flags from kubectl's help; the help format changed", len(cmds), letters)
	}

	x := o.hs.url("x")
	for _, args := range [][]string{
		{"delete", "-As", x, "pods", "--all", "--wait=false"},
		{"exec", "-is=" + x, "web", "--", "true"},
		{"logs", "-fs", x, "web"},
	} {
		t.Run(strings.Join(args[:2], " "), func(t *testing.T) {
			if got := o.contacted(t, nil, args); got != "x" {
				t.Fatalf("kubectl %q contacted %q, want x", args, got)
			}
			if sc := kubeaddon.Scan(args); !sc.Retarget {
				t.Errorf("Scan(%q) does not retarget", args)
			}
		})
	}
}

// usedCommand is the command path kubectl names in its help ("Usage:" and the
// next line "  kubectl rollout undo (TYPE NAME ...") or in a flag error
// ("See 'kubectl rollout --help' for usage."): the command cobra found.
var usedCommand = regexp.MustCompile(`(?:Usage:\n  kubectl|See 'kubectl)((?: [a-z][a-z0-9-]*)*)`)

// TestKubeCobraOracle (A-WR-04): the sub-verb the guard looks a policy up by
// is the one the pinned kubectl runs. For argv shapes with a flag or an empty
// word before the sub-verb, or a cobra alias, kubectl names the command it
// found (its help, or its flag error), and Scan's verb path is exactly that
// path; where Scan says the sub-verb is unsure, kubectl's path is in the same
// group. Every alias kubectl's help lists is read as its sub-verb, and no
// top-level verb has one.
func TestKubeCobraOracle(t *testing.T) {
	o := newReviewfixOracle(t)
	empty := o.h.Path("home-none")
	if err := os.MkdirAll(empty, 0o700); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{
		{"rollout", "--to-revision=2", "undo", "deploy/x"},
		{"rollout", "--to-revision", "2", "undo", "deploy/x"},
		{"rollout", "--timeout", "5s", "restart", "deploy/x"},
		{"rollout", "--watch", "undo", "deploy/x"},
		{"rollout", "-q", "undo", "deploy/x"},
		{"rollout", "-Rq", "undo", "deploy/x"},
		{"rollout", "", "undo", "deploy/x"},
		{"rollout", "--insecure-skip-tls-verify", "undo", "deploy/x"},
		{"", "delete", "pod", "x"},
		{"create", "deploy", "web", "--image=x"},
		{"top", "po"},
		{"set", "sa", "deploy/x", "default"},
		{"config", "use", "prod"},
		{"apply", "-f", "x.yaml", "view-last-applied"},
		{"apply", "--server-side", "edit-last-applied", "deploy/x"},
		{"create", "--save-config", "deploy", "web"},
	} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			r := runRealKubectl(t, empty, []string{"HOME=" + empty, "PATH=/usr/bin:/bin"}, append(append([]string{}, args...), "--help"))
			m := usedCommand.FindStringSubmatch(r.out)
			if m == nil {
				t.Fatalf("kubectl %q --help names no command (rc=%d)\noutput:\n%s", args, r.rc, r.out)
			}
			ran := strings.Fields(m[1])
			sc := kubeaddon.Scan(args)
			switch {
			case sc.SubUnsure:
				if len(ran) == 0 || len(sc.Verb) != 1 || ran[0] != sc.Verb[0] {
					t.Errorf("kubectl %q ran %q; Scan is unsure in group %q", args, ran, sc.Verb)
				}
			case strings.Join(sc.Verb, " ") != strings.Join(ran, " "):
				t.Errorf("kubectl %q ran %q; Scan found %q", args, ran, sc.Verb)
			}
		})
	}

	aliases := 0
	for key, text := range kubectlHelpTree(t, o) {
		path := strings.Fields(key)
		_, list, ok := strings.Cut(text, "\nAliases:\n")
		if !ok {
			continue
		}
		names := strings.Split(strings.SplitN(list, "\n", 2)[0], ", ")
		switch len(path) {
		case 1:
			t.Errorf("kubectl %s has aliases %q; the scan reads no alias of a top-level verb", key, names)
		case 2:
			for _, a := range names[1:] {
				aliases++
				if got := kubeaddon.Scan([]string{path[0], a}).Verb; strings.Join(got, " ") != key {
					t.Errorf("kubectl %s has the alias %q, but Scan(%q) found %q", key, a, []string{path[0], a}, got)
				}
			}
		}
	}
	if aliases < 10 {
		t.Fatalf("read %d sub-verb aliases from kubectl's help; the help format changed", aliases)
	}
}
