package kubeaddon

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// kubercRetargeting is a kuberc whose defaults pick another context for get.
const kubercRetargeting = `apiVersion: kubectl.config.k8s.io/v1beta1
kind: Preference
defaults:
- command: get
  options:
  - name: context
    default: b
`

// kubercClean is a kuberc with a namespace default and an alias only.
const kubercClean = `apiVersion: kubectl.config.k8s.io/v1beta1
kind: Preference
defaults:
- command: get
  options:
  - name: namespace
    default: shop
aliases:
- name: getn
  command: get
  options:
  - name: output
    default: wide
`

// TestKuberc (D-29, T-05-27, RESEARCH Pitfall 2): the kuberc kubectl would
// read is found as kubectl finds it (--kuberc, else KUBERC unless off, else
// $HOME/.kube/kuberc); a default naming a target option retargets, and a file
// that cannot be read or parsed retargets with a problem. A missing file is no
// kuberc.
func TestKuberc(t *testing.T) {
	type files map[string]string // path relative to the temp root -> body ("" = a directory)
	for _, c := range []struct {
		name     string
		files    files
		env      map[string]string // values may start with "@/" for the temp root
		args     []string          // ditto
		noHome   bool
		retarget bool
		problem  bool
	}{
		{name: "no kuberc anywhere"},
		{name: "home kuberc retargets", files: files{"home/.kube/kuberc": kubercRetargeting}, retarget: true},
		{name: "namespace default only", files: files{"home/.kube/kuberc": "defaults:\n- command: get\n  options:\n  - name: namespace\n    default: shop\n"}},
		{name: "aliases only", files: files{"home/.kube/kuberc": "aliases:\n- name: nuke\n  command: delete\n  options:\n  - name: context\n    default: b\n"}},
		{name: "alias and namespace default", files: files{"home/.kube/kuberc": kubercClean}},
		{name: "unparsable", files: files{"home/.kube/kuberc": "defaults: [this is: not: yaml\n"}, retarget: true, problem: true},
		{name: "defaults has the wrong shape", files: files{"home/.kube/kuberc": "defaults: get\n"}, retarget: true, problem: true},
		{name: "kuberc is a directory", files: files{"home/.kube/kuberc": ""}, retarget: true, problem: true},
		{name: "KUBERC=off ignores the home file", files: files{"home/.kube/kuberc": kubercRetargeting}, env: map[string]string{"KUBERC": "off"}},
		{name: "KUBERC empty reads the home file", files: files{"home/.kube/kuberc": kubercRetargeting}, env: map[string]string{"KUBERC": ""}, retarget: true},
		{name: "KUBERC picks its file", files: files{"k/x": kubercRetargeting}, env: map[string]string{"KUBERC": "@/k/x"}, retarget: true},
		{name: "KUBERC file replaces the home file", files: files{"k/x": kubercClean, "home/.kube/kuberc": kubercRetargeting}, env: map[string]string{"KUBERC": "@/k/x"}},
		{name: "KUBERC missing file", files: files{"home/.kube/kuberc": kubercRetargeting}, env: map[string]string{"KUBERC": "@/k/missing"}},
		{name: "--kuberc wins over KUBERC", files: files{"k/x": kubercRetargeting, "k/y": kubercClean}, env: map[string]string{"KUBERC": "@/k/x"}, args: []string{"--kuberc", "@/k/y"}},
		{name: "--kuberc picks a retargeting file", files: files{"k/x": kubercClean, "k/y": kubercRetargeting}, env: map[string]string{"KUBERC": "@/k/x"}, args: []string{"--kuberc=@/k/y"}, retarget: true},
		{name: "--kuberc wins over KUBERC=off", files: files{"k/y": kubercRetargeting}, env: map[string]string{"KUBERC": "off"}, args: []string{"--kuberc", "@/k/y"}, retarget: true},
		{name: "HOME unset", files: files{"home/.kube/kuberc": kubercRetargeting}, noHome: true},
	} {
		t.Run(c.name, func(t *testing.T) {
			root := t.TempDir()
			home := filepath.Join(root, "home")
			if err := os.MkdirAll(home, 0o700); err != nil {
				t.Fatal(err)
			}
			for rel, body := range c.files {
				p := filepath.Join(root, rel)
				if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
					t.Fatal(err)
				}
				if body == "" {
					if err := os.Mkdir(p, 0o700); err != nil {
						t.Fatal(err)
					}
					continue
				}
				if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			at := func(v string) string { return strings.Replace(v, "@/", root+"/", 1) }
			getenv := func(k string) string { return at(c.env[k]) }
			args := []string{"delete", "pod", "x"}
			for _, a := range c.args {
				args = append(args, at(a))
			}
			if c.noHome {
				home = ""
			}
			retarget, problem := kubercRetargets(Scan(args), getenv, home)
			if retarget != c.retarget || (problem != "") != c.problem {
				t.Errorf("kubercRetargets = %v, %q; want %v, problem set: %v", retarget, problem, c.retarget, c.problem)
			}
		})
	}
	for _, opt := range []string{"context", "cluster", "user", "server", "s", "kubeconfig", "--context"} {
		t.Run("option "+opt, func(t *testing.T) {
			home := t.TempDir()
			if err := os.MkdirAll(filepath.Join(home, ".kube"), 0o700); err != nil {
				t.Fatal(err)
			}
			body := "defaults:\n- command: delete\n  options:\n  - name: wait\n    default: \"false\"\n  - name: \"" + opt + "\"\n    default: b\n"
			if err := os.WriteFile(filepath.Join(home, ".kube", "kuberc"), []byte(body), 0o600); err != nil {
				t.Fatal(err)
			}
			if retarget, problem := kubercRetargets(Scan([]string{"delete", "pod", "x"}), func(string) string { return "" }, home); !retarget || problem != "" {
				t.Errorf("default %q: kubercRetargets = %v, %q; want true and no problem", opt, retarget, problem)
			}
		})
	}
}

// TestResolveKuberc (D-29): a retargeting or unreadable kuberc makes a
// registered file and context unknown; a clean one changes nothing.
func TestResolveKuberc(t *testing.T) {
	dir := resolveFiles(t)
	home := homeWith(t, filepath.Join(dir, "a.yaml"))
	reg := Registry{Schema: 1, Clusters: []Cluster{{Name: "dev-a", Kubeconfig: filepath.Join(home, ".kube", "config"), Context: "ctx-a"}}}
	getenv := func(string) string { return "" }
	s := Scan([]string{"delete", "pod", "x"})
	if _, ok := reg.Match(Resolve(s, getenv, home)); !ok {
		t.Fatal("without a kuberc the registered target does not match")
	}
	kuberc := filepath.Join(home, ".kube", "kuberc")
	for body, wantProblem := range map[string]bool{kubercRetargeting: false, "defaults: [bad: yaml: here\n": true} {
		if err := os.WriteFile(kuberc, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		got := Resolve(s, getenv, home)
		// A-WR-07: kubectl may use another context than the file names, so
		// none is offered for a confirm.
		if !got.Retarget || got.Context != "" || got.Why() == "" || (got.Problem != "") != wantProblem {
			t.Errorf("kuberc %q: Retarget %v, Context %q, Why %q, Problem %q", body, got.Retarget, got.Context, got.Why(), got.Problem)
		}
		if !strings.Contains(got.Why(), "kuberc") {
			t.Errorf("reason %q does not name the kuberc", got.Why())
		}
		if _, ok := reg.Match(got); ok {
			t.Errorf("kuberc %q: the target still matches the registry", body)
		}
	}
	if err := os.WriteFile(kuberc, []byte(kubercClean), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, ok := reg.Match(Resolve(s, getenv, home)); !ok {
		t.Error("a clean kuberc made the registered target unknown")
	}
}

// writeKuberc writes body as $HOME/.kube/kuberc of a fresh temp HOME.
func writeKuberc(t *testing.T, body string) string {
	t.Helper()
	home := t.TempDir()
	if err := os.MkdirAll(filepath.Join(home, ".kube"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, ".kube", "kuberc"), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return home
}

// TestKubercSchemas (A-CR-04): kubectl v1.37.3 still reads the v1alpha1
// schema (overrides/flags) and uses the first document of a multi-document
// file that is a Preference; the guard checks every document in both schemas.
// A document that does not parse may hide a default, so it retargets with a
// problem.
func TestKubercSchemas(t *testing.T) {
	noEnv := func(string) string { return "" }
	for _, c := range []struct {
		name, body        string
		retarget, problem bool
	}{
		{name: "v1alpha1 overrides with a context flag", body: "apiVersion: kubectl.config.k8s.io/v1alpha1\nkind: Preference\noverrides:\n- command: apply\n  flags:\n  - name: context\n    default: prod-eu\n", retarget: true},
		{name: "v1alpha1 overrides with a namespace flag", body: "apiVersion: kubectl.config.k8s.io/v1alpha1\nkind: Preference\noverrides:\n- command: apply\n  flags:\n  - name: namespace\n    default: shop\n"},
		{name: "Preference in the second document", body: "apiVersion: v1\nkind: ConfigMap\ndata: {}\n---\n" + kubercRetargeting, retarget: true},
		{name: "empty first document", body: "---\n---\n" + kubercRetargeting, retarget: true},
		{name: "clean documents", body: kubercClean + "---\n" + kubercClean},
		{name: "a later document does not parse", body: kubercClean + "---\ndefaults: [bad: yaml: here\n", retarget: true, problem: true},
		{name: "a later document has the wrong shape", body: kubercClean + "---\noverrides: apply\n", retarget: true, problem: true},
	} {
		t.Run(c.name, func(t *testing.T) {
			home := writeKuberc(t, c.body)
			retarget, problem := kubercRetargets(Scan([]string{"apply", "-f", "x.yaml"}), noEnv, home)
			if retarget != c.retarget || (problem != "") != c.problem {
				t.Errorf("kubercRetargets = %v, %q; want %v, problem set: %v", retarget, problem, c.retarget, c.problem)
			}
		})
	}
}

// TestKubercAliases (A-CR-03): a kuberc alias can set a target option
// (options, or flags in v1alpha1) or carry a target flag in its command,
// prependArgs or appendArgs, and kubectl applies it only to a word that is not
// a built-in verb. Such an alias retargets every call whose verb the scan does
// not know (the alias, a plugin, an unknown leading flag); a built-in verb is
// never aliased, and an alias without a target flag retargets nothing.
func TestKubercAliases(t *testing.T) {
	noEnv := func(string) string { return "" }
	alias := func(fields string) string {
		return "apiVersion: kubectl.config.k8s.io/v1beta1\nkind: Preference\naliases:\n- name: kdp\n  command: delete\n" + fields
	}
	for _, c := range []struct {
		name, body string
		args       []string
		retarget   bool
	}{
		{name: "option context", body: alias("  options:\n  - name: context\n    default: prod-eu\n"), args: []string{"kdp", "web-0"}, retarget: true},
		{name: "option kubeconfig", body: alias("  options:\n  - name: kubeconfig\n    default: /x\n"), args: []string{"kdp", "web-0"}, retarget: true},
		{name: "v1alpha1 flags server", body: "apiVersion: kubectl.config.k8s.io/v1alpha1\nkind: Preference\naliases:\n- name: kdp\n  command: delete\n  flags:\n  - name: server\n    default: https://x\n", args: []string{"kdp"}, retarget: true},
		{name: "prependArgs --server=", body: alias("  prependArgs: [\"--server=https://x\"]\n"), args: []string{"kdp", "pod", "x"}, retarget: true},
		{name: "appendArgs -s", body: alias("  appendArgs: [\"-s\", \"https://x\"]\n"), args: []string{"kdp"}, retarget: true},
		{name: "appendArgs combined -As", body: alias("  appendArgs: [\"-As\", \"https://x\"]\n"), args: []string{"kdp"}, retarget: true},
		{name: "prependArgs --context value", body: alias("  prependArgs: [\"--context\", \"prod-eu\"]\n"), args: []string{"kdp"}, retarget: true},
		{name: "prependArgs --user", body: alias("  prependArgs: [\"--user=admin\"]\n"), args: []string{"kdp"}, retarget: true},
		{name: "a flag in the command", body: "aliases:\n- name: kdp\n  command: delete --context=prod-eu\n", args: []string{"kdp"}, retarget: true},
		{name: "after a leading global flag", body: alias("  options:\n  - name: context\n    default: prod-eu\n"), args: []string{"-n", "shop", "kdp"}, retarget: true},
		{name: "any unknown verb", body: alias("  options:\n  - name: context\n    default: prod-eu\n"), args: []string{"myplugin"}, retarget: true},
		{name: "a built-in verb is never aliased", body: alias("  options:\n  - name: context\n    default: prod-eu\n"), args: []string{"delete", "pod", "x"}},
		{name: "output option only", body: alias("  options:\n  - name: output\n    default: wide\n  prependArgs: [\"pod\"]\n"), args: []string{"kdp"}},
		{name: "a namespace in the args", body: alias("  prependArgs: [\"-n\", \"shop\", \"--namespace=shop\"]\n"), args: []string{"kdp"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			home := writeKuberc(t, c.body)
			retarget, problem := kubercRetargets(Scan(c.args), noEnv, home)
			if retarget != c.retarget || problem != "" {
				t.Errorf("kubercRetargets(%q) = %v, %q; want %v and no problem", c.args, retarget, problem, c.retarget)
			}
		})
	}
	// Resolve names the alias as the reason, so the user can tell it from a
	// default.
	home := writeKuberc(t, alias("  options:\n  - name: context\n    default: prod-eu\n"))
	kc := "current-context: dev\ncontexts:\n- name: dev\n  context:\n    cluster: dev\nclusters:\n- name: dev\n  cluster:\n    server: https://dev.example.test\n"
	if err := os.WriteFile(filepath.Join(home, ".kube", "config"), []byte(kc), 0o600); err != nil {
		t.Fatal(err)
	}
	got := Resolve(Scan([]string{"kdp", "web-0"}), noEnv, home)
	if !got.Retarget || !strings.Contains(got.Why(), "kuberc alias") {
		t.Errorf("Resolve(kdp): Retarget %v, Why %q; want a retarget naming the kuberc alias", got.Retarget, got.Why())
	}
}
