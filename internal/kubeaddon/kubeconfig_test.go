package kubeaddon

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestKubeconfigSubset: only current-context, the contexts' clusters and the
// clusters' servers are kept; the first definition of a name wins, as kubectl
// merges; users are never decoded.
func TestKubeconfigSubset(t *testing.T) {
	k, err := ParseKubeconfig([]byte(`apiVersion: v1
kind: Config
current-context: prod-eu
contexts:
- name: prod-eu
  context:
    cluster: eu
    user: admin
    namespace: shop
- name: prod-eu
  context:
    cluster: other
- name: dev
  context:
    cluster: dev
clusters:
- name: eu
  cluster:
    server: https://api.prod-eu.example.test
    certificate-authority-data: ZmFrZS1jYS1mb3ItdGVzdHM=
- name: eu
  cluster:
    server: https://second.example.test
- name: dev
  cluster:
    server: https://dev.example.test
users:
- name: admin
  user:
    token: fake-token-for-tests
    exec:
      command: should-never-run
`))
	if err != nil {
		t.Fatal(err)
	}
	if k.CurrentContext != "prod-eu" {
		t.Errorf("CurrentContext = %q", k.CurrentContext)
	}
	if got := k.Contexts["prod-eu"]; got != "eu" {
		t.Errorf("context prod-eu -> cluster %q, want eu (first definition wins)", got)
	}
	if got := k.Servers["eu"]; got != "https://api.prod-eu.example.test" {
		t.Errorf("cluster eu -> server %q, want the first definition", got)
	}
	if got, ok := k.ServerOf("prod-eu"); !ok || got != "https://api.prod-eu.example.test" {
		t.Errorf("ServerOf(prod-eu) = %q, %v", got, ok)
	}
	if got, ok := k.ServerOf("dev"); !ok || got != "https://dev.example.test" {
		t.Errorf("ServerOf(dev) = %q, %v", got, ok)
	}
	if got, ok := k.ServerOf("nope"); ok || got != "" {
		t.Errorf("ServerOf(nope) = %q, %v; want empty and not defined", got, ok)
	}
}

// TestKubeconfigEdges: an empty file is an empty config; a file that is not a
// kubeconfig is an error; the reader refuses a directory and an oversized file.
func TestKubeconfigEdges(t *testing.T) {
	k, err := ParseKubeconfig(nil)
	if err != nil || k.CurrentContext != "" || len(k.Contexts) != 0 {
		t.Errorf("ParseKubeconfig(empty) = %+v, %v; want an empty config", k, err)
	}
	for _, bad := range []string{"current-context: [a\n", "contexts: 5\n", "clusters:\n  name: x\n"} {
		if _, err := ParseKubeconfig([]byte(bad)); err == nil {
			t.Errorf("ParseKubeconfig accepted %q", bad)
		}
	}

	dir := t.TempDir()
	if _, err := readKubeconfig(dir); err == nil {
		t.Error("readKubeconfig of a directory succeeded")
	}
	big := filepath.Join(dir, "big.yaml")
	if err := os.WriteFile(big, []byte(strings.Repeat("#", KubeconfigMax+1)), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := readKubeconfig(big); err == nil {
		t.Error("readKubeconfig of an oversized file succeeded")
	}
	small := filepath.Join(dir, "k.yaml")
	if err := os.WriteFile(small, []byte("current-context: a\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "link.yaml")
	if err := os.Symlink(small, link); err != nil {
		t.Fatal(err)
	}
	if data, err := readKubeconfig(link); err != nil || string(data) != "current-context: a\n" {
		t.Errorf("readKubeconfig through a symlink = %q, %v", data, err)
	}
}
