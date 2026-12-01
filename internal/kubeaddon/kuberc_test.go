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
		if !got.Retarget || got.Context != "ctx-a" || got.Why() == "" || (got.Problem != "") != wantProblem {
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
