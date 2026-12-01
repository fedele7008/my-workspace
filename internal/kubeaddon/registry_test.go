package kubeaddon

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"my-workspace/internal/yamlio"
)

// writeRegistry writes body as kube.yaml in a fresh temp dir and returns its
// path.
func writeRegistry(t *testing.T, body string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "kube.yaml")
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

// TestRegistryProduction (KUBE-01): an entry with no production key, or a null
// one, is production; only production: false is not.
func TestRegistryProduction(t *testing.T) {
	r, err := LoadRegistry(writeRegistry(t, `schema: 1
clusters:
- name: absent
  kubeconfig: /k/a.yaml
  context: a
- name: null-value
  kubeconfig: /k/n.yaml
  context: n
  production:
- name: explicit-true
  kubeconfig: /k/t.yaml
  context: t
  production: true
- name: dev-us
  kubeconfig: /k/d.yaml
  context: d
  production: false
  color: yellow
  policy:
    delete: block
`))
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]bool{"absent": true, "null-value": true, "explicit-true": true, "dev-us": false}
	if len(r.Clusters) != len(want) {
		t.Fatalf("got %d clusters, want %d", len(r.Clusters), len(want))
	}
	for _, c := range r.Clusters {
		if got := c.IsProduction(); got != want[c.Name] {
			t.Errorf("%s: IsProduction = %v, want %v", c.Name, got, want[c.Name])
		}
	}
	d := r.Clusters[3]
	if d.Kubeconfig != "/k/d.yaml" || d.Context != "d" || d.Color != "yellow" || d.Policy["delete"] != "block" {
		t.Errorf("dev-us decoded as %+v", d)
	}
	if (Cluster{}).IsProduction() != true {
		t.Error("the zero Cluster is not production")
	}
}

// TestRegistryMissing: no kube.yaml is an empty registry, not an error.
func TestRegistryMissing(t *testing.T) {
	r, err := LoadRegistry(filepath.Join(t.TempDir(), "kube.yaml"))
	if err != nil {
		t.Fatalf("LoadRegistry of a missing file: %v", err)
	}
	if r.Schema != 1 || len(r.Clusters) != 0 {
		t.Errorf("LoadRegistry of a missing file = %+v, want an empty schema 1 registry", r)
	}
}

// TestRegistryRules: a bad schema, name, kubeconfig path or policy action, or a
// file that is not YAML, is an error the guard turns into an unknown target.
func TestRegistryRules(t *testing.T) {
	entry := func(name, kc, extra string) string {
		return "schema: 1\nclusters:\n- name: " + name + "\n  kubeconfig: " + kc + "\n  context: c\n" + extra
	}
	for _, c := range []struct{ name, body, want string }{
		{"schema missing", "clusters: []\n", "schema 0"},
		{"schema 2", "schema: 2\nclusters: []\n", "schema 2"},
		{"upper-case name", entry("Prod-EU", "/k/a.yaml", ""), "must match"},
		{"name with a space", entry("'prod eu'", "/k/a.yaml", ""), "must match"},
		{"leading dash", entry("-prod", "/k/a.yaml", ""), "must match"},
		{"empty name", entry("''", "/k/a.yaml", ""), "must match"},
		{"name too long", entry(strings.Repeat("a", 65), "/k/a.yaml", ""), "must match"},
		{"duplicate name", entry("a", "/k/a.yaml", "- name: a\n  kubeconfig: /k/b.yaml\n  context: c\n"), "listed twice"},
		{"relative kubeconfig", entry("a", "k/a.yaml", ""), "absolute"},
		{"empty kubeconfig", entry("a", "''", ""), "absolute"},
		{"bad cluster policy", entry("a", "/k/a.yaml", "  policy:\n    delete: maybe\n"), "must be allow, warn, confirm or block"},
		{"bad global policy", "schema: 1\npolicy:\n  delete: nope\nclusters: []\n", "must be allow, warn, confirm or block"},
		{"production not a bool", entry("a", "/k/a.yaml", "  production: maybe\n"), "kube.yaml"},
		{"not yaml", "schema: [1\n", "kube.yaml"},
	} {
		t.Run(c.name, func(t *testing.T) {
			_, err := LoadRegistry(writeRegistry(t, c.body))
			if err == nil {
				t.Fatalf("LoadRegistry accepted:\n%s", c.body)
			}
			if !strings.Contains(err.Error(), c.want) {
				t.Errorf("error %q lacks %q", err, c.want)
			}
		})
	}
	t.Run("a directory", func(t *testing.T) {
		if _, err := LoadRegistry(t.TempDir()); err == nil {
			t.Error("LoadRegistry of a directory succeeded")
		}
	})
}

// TestRegistryEditCreates (T-05-07): the first edit creates kube.yaml with mode
// 0600 and schema 1, takes the lock file next to it, and the result reads back.
func TestRegistryEditCreates(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "sub", "kube.yaml")
	err := editRegistryFile(path, func(r *Registry, root *yamlio.Node) error {
		if len(r.Clusters) != 0 {
			t.Errorf("fresh registry has %d clusters", len(r.Clusters))
		}
		appendCluster(root, Cluster{Name: "dev-us", Kubeconfig: "/k/dev-us.yaml", Context: "dev-us", Server: "https://api.dev-us.example.test"})
		return nil
	})
	if err != nil {
		t.Fatalf("editRegistry: %v", err)
	}
	fi, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := fi.Mode().Perm(); got != 0o600 {
		t.Errorf("kube.yaml mode = %o, want 600", got)
	}
	if _, err := os.Stat(filepath.Join(dir, "sub", ".kube.yaml.lock")); err != nil {
		t.Errorf("no lock file next to kube.yaml: %v", err)
	}
	r, err := LoadRegistry(path)
	if err != nil {
		t.Fatalf("LoadRegistry after the edit: %v", err)
	}
	if len(r.Clusters) != 1 {
		t.Fatalf("got %d clusters, want 1", len(r.Clusters))
	}
	c := r.Clusters[0]
	if c.Name != "dev-us" || c.Kubeconfig != "/k/dev-us.yaml" || c.Context != "dev-us" || c.Server != "https://api.dev-us.example.test" || c.Pinned {
		t.Errorf("cluster read back as %+v", c)
	}
	if !c.IsProduction() {
		t.Error("a new entry is not production")
	}
	data, _ := os.ReadFile(path)
	if strings.Contains(string(data), "production") {
		t.Errorf("a new entry carries a production key:\n%s", data)
	}
}

// TestRegistryEditKeepsComments: a hand-written comment survives an edit.
func TestRegistryEditKeepsComments(t *testing.T) {
	path := writeRegistry(t, `# my clusters, by hand
schema: 1
clusters:
# the shared EU cluster
- name: prod-eu
  kubeconfig: /k/prod-eu.yaml
  context: prod-eu # pinned later
`)
	err := editRegistryFile(path, func(r *Registry, root *yamlio.Node) error {
		setProduction(clusterNode(root, "prod-eu"), false)
		return nil
	})
	if err != nil {
		t.Fatalf("editRegistry: %v", err)
	}
	data, _ := os.ReadFile(path)
	for _, want := range []string{"# my clusters, by hand", "# the shared EU cluster", "# pinned later", "production: false"} {
		if !strings.Contains(string(data), want) {
			t.Errorf("kube.yaml lacks %q after the edit:\n%s", want, data)
		}
	}
}

// TestRegistryEditRefuses: an edit that would leave a second entry with the
// same name, a bad path or a bad color is refused and the file is unchanged; a
// file that already breaks a rule is never rewritten.
func TestRegistryEditRefuses(t *testing.T) {
	body := "schema: 1\nclusters:\n- name: dev-us\n  kubeconfig: /k/dev-us.yaml\n  context: dev-us\n"
	for _, c := range []struct {
		name string
		add  Cluster
		want string
	}{
		{"duplicate name", Cluster{Name: "dev-us", Kubeconfig: "/k/other.yaml", Context: "x"}, "listed twice"},
		{"newline in path", Cluster{Name: "b", Kubeconfig: "/k/a\nb.yaml", Context: "x"}, "control character"},
		{"tab in path", Cluster{Name: "b", Kubeconfig: "/k/a\tb.yaml", Context: "x"}, "control character"},
		{"bad color", Cluster{Name: "b", Kubeconfig: "/k/b.yaml", Context: "x", Color: "pink"}, "color"},
		{"empty context", Cluster{Name: "b", Kubeconfig: "/k/b.yaml"}, "context"},
	} {
		t.Run(c.name, func(t *testing.T) {
			path := writeRegistry(t, body)
			err := editRegistryFile(path, func(r *Registry, root *yamlio.Node) error {
				appendCluster(root, c.add)
				if c.add.Color != "" {
					yamlio.MapSetScalar(clusterNode(root, c.add.Name), "color", c.add.Color)
				}
				return nil
			})
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Errorf("editRegistry error = %v, want one naming %q", err, c.want)
			}
			if data, _ := os.ReadFile(path); string(data) != body {
				t.Errorf("a refused edit changed kube.yaml:\n%s", data)
			}
		})
	}
	t.Run("broken file", func(t *testing.T) {
		broken := "schema: 1\nclusters:\n- name: Bad Name\n  kubeconfig: /k/a.yaml\n  context: a\n"
		path := writeRegistry(t, broken)
		called := false
		err := editRegistryFile(path, func(*Registry, *yamlio.Node) error { called = true; return nil })
		if err == nil || called {
			t.Errorf("editRegistry on a broken file: err %v, fn called %v", err, called)
		}
		if data, _ := os.ReadFile(path); string(data) != broken {
			t.Errorf("a broken kube.yaml was rewritten:\n%s", data)
		}
	})
}

// TestKubeconfigServerOf: context to cluster to server; an unknown context or
// a context whose cluster is not defined is not found.
func TestKubeconfigServerOf(t *testing.T) {
	k, err := ParseKubeconfig([]byte(`contexts:
- name: dev
  context: {cluster: c1}
- name: orphan
  context: {cluster: gone}
clusters:
- name: c1
  cluster: {server: https://c1.example.test}
`))
	if err != nil {
		t.Fatal(err)
	}
	if s, ok := k.ServerOf("dev"); !ok || s != "https://c1.example.test" {
		t.Errorf("ServerOf(dev) = %q, %v", s, ok)
	}
	for _, ctx := range []string{"orphan", "nope", ""} {
		if s, ok := k.ServerOf(ctx); ok {
			t.Errorf("ServerOf(%q) = %q, true; want not found", ctx, s)
		}
	}
}
