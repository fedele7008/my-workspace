package kubeaddon

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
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
