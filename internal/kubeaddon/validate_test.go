package kubeaddon

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"my-workspace/pkg/addonsdk"
	"my-workspace/pkg/protocol"
)

// validateKube runs Validate on kube.yaml with content ("" is a file that does
// not exist).
func validateKube(t *testing.T, content string) (protocol.ValidateAnswer, error) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "kube.yaml")
	if content != "" {
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return Validate(addonsdk.Context{}, protocol.ValidateRequest{Schema: 1, File: registryFileID, Path: path})
}

// cleanKube is a kube.yaml that breaks no rule: a global policy, a production
// cluster with overrides and a color, and a non-production one.
const cleanKube = `# my clusters
schema: 1
policy:
  scale: warn
  rollout restart: allow
clusters:
- name: prod-eu
  kubeconfig: /k/prod-eu.yaml
  context: prod-eu
  server: https://api.prod-eu.example.test
  production: true
  color: red
  policy:
    delete: block
    "rollout undo": confirm
- name: dev.us_1
  kubeconfig: /k/dev.yaml
  context: arn:aws:eks:eu-west-1:000000000000:cluster/dev
  production: false
  pinned: true
`

// TestValidate (KUBE-06, 03.2 D-15, D-16, T-05-38): `my-workspace config edit
// kube` checks kube.yaml with the rules the commands and the guard enforce, and
// names the line of each problem.
func TestValidate(t *testing.T) {
	t.Run("the manifest declares kube.yaml and the handler", func(t *testing.T) {
		found := false
		for _, f := range Manifest("t").Files {
			found = found || (f.ID == registryFileID && f.Path == "kube.yaml")
		}
		if !found {
			t.Errorf("Manifest.Files = %v, want kube.yaml under id %q", Manifest("t").Files, registryFileID)
		}
		if Handlers().Validate == nil {
			t.Error("Handlers().Validate is nil")
		}
	})

	t.Run("a clean file is ok", func(t *testing.T) {
		ans, err := validateKube(t, cleanKube)
		if err != nil || !ans.OK || len(ans.Problems) != 0 {
			t.Errorf("Validate = %+v, %v; want ok with no problems", ans, err)
		}
		if _, err := parseRegistry([]byte(cleanKube)); err != nil {
			t.Errorf("parseRegistry refuses the clean file: %v", err)
		}
	})

	t.Run("a missing file is ok", func(t *testing.T) {
		ans, err := validateKube(t, "")
		if err != nil || !ans.OK || len(ans.Problems) != 0 {
			t.Errorf("Validate = %+v, %v", ans, err)
		}
	})

	t.Run("an unknown file id is an error", func(t *testing.T) {
		if _, err := Validate(addonsdk.Context{}, protocol.ValidateRequest{Schema: 1, File: "nope", Path: "/x/kube.yaml"}); err == nil {
			t.Error("Validate accepted file id nope")
		}
		if _, err := Validate(addonsdk.Context{}, protocol.ValidateRequest{Schema: 1, File: registryFileID, Path: "kube.yaml"}); err == nil {
			t.Error("Validate accepted a relative path")
		}
	})

	// Each case breaks one rule; line is where the problem is, word a part of
	// its message.
	head := "schema: 1\nclusters:\n- name: a\n  kubeconfig: /k/a.yaml\n  context: a\n" // lines 1-5
	for _, c := range []struct {
		name, body string
		line       int
		word       string
	}{
		{"bad schema", "schema: 2\nclusters: []\n", 1, "schema 2"},
		{"schema missing", "clusters: []\n", 1, "schema"},
		{"schema not a number", "schema: one\nclusters: []\n", 1, "schema"},
		{"duplicate name", head + "- name: a\n  kubeconfig: /k/b.yaml\n  context: b\n", 6, "listed twice"},
		{"bad name", "schema: 1\nclusters:\n- name: Bad Name\n  kubeconfig: /k/a.yaml\n  context: a\n", 3, "name"},
		{"name missing", "schema: 1\nclusters:\n- kubeconfig: /k/a.yaml\n  context: a\n", 3, "name"},
		{"relative kubeconfig", "schema: 1\nclusters:\n- name: a\n  kubeconfig: k/a.yaml\n  context: a\n", 4, "absolute"},
		{"kubeconfig missing", "schema: 1\nclusters:\n- name: a\n  context: a\n", 3, "absolute"},
		{"control character in kubeconfig", "schema: 1\nclusters:\n- name: a\n  kubeconfig: \"/k/a\\tb.yaml\"\n  context: a\n", 4, "control character"},
		{"missing context", "schema: 1\nclusters:\n- name: a\n  kubeconfig: /k/a.yaml\n", 3, "context"},
		{"empty context", "schema: 1\nclusters:\n- name: a\n  kubeconfig: /k/a.yaml\n  context: ''\n", 5, "context"},
		{"production not a bool", head + "  production: maybe\n", 6, "production"},
		{"pinned not a bool", head + "  pinned: yes please\n", 6, "pinned"},
		{"unknown color", head + "  color: pink\n", 6, "color"},
		{"policy value deny", "schema: 1\npolicy:\n  delete: deny\nclusters: []\n", 3, "must be allow, warn, confirm or block"},
		{"cluster policy value deny", head + "  policy:\n    delete: deny\n", 7, "must be allow, warn, confirm or block"},
		{"policy key Delete", "schema: 1\npolicy:\n  Delete: block\nclusters: []\n", 3, "verb path"},
		{"policy key with three words", head + "  policy:\n    rollout restart now: block\n", 7, "verb path"},
		{"policy key with two spaces", "schema: 1\npolicy:\n  \"rollout  restart\": block\n", 3, "verb path"},
		{"policy not a map", "schema: 1\npolicy: block\n", 2, "policy"},
		// A-IN-03: a misspelled key never silently drops a rule.
		{"misspelled cluster policy", head + "  polcy:\n    delete: block\n", 6, `unknown key "polcy"`},
		{"cluster key in the wrong case", head + "  Policy:\n    delete: block\n", 6, `unknown key "Policy"`},
		{"misspelled top-level key", "schema: 1\npolicies:\n  delete: block\nclusters: []\n", 2, `unknown key "policies"`},
		{"policy value not a word", "schema: 1\npolicy:\n  delete: [block]\n", 3, "must be allow, warn, confirm or block"},
		{"clusters not a list", "schema: 1\nclusters: prod-eu\n", 2, "clusters"},
		{"cluster not a map", "schema: 1\nclusters:\n- prod-eu\n", 3, "cluster"},
		{"top level not a map", "- schema: 1\n", 1, "mapping"},
		{"duplicate top-level key", "schema: 1\nclusters: []\nclusters: []\n", 3, "already defined"},
	} {
		t.Run(c.name, func(t *testing.T) {
			ans, err := validateKube(t, c.body)
			if err != nil {
				t.Fatalf("Validate error %v", err)
			}
			if ans.OK || len(ans.Problems) != 1 {
				t.Fatalf("Validate = %+v; want not ok with one problem\n%s", ans, c.body)
			}
			p := ans.Problems[0]
			if p.Line != c.line || !strings.Contains(p.Message, c.word) {
				t.Errorf("problem = line %d %q; want line %d naming %q\n%s", p.Line, p.Message, c.line, c.word, c.body)
			}
			// The core prints `my-workspace: kube.yaml line N: <message>`.
			if w := len([]rune("my-workspace: kube.yaml line 99: " + p.Message)); w > 80 {
				t.Errorf("problem %q prints %d columns, want at most 80", p.Message, w)
			}
			if strings.Contains(p.Message, "kube.yaml") {
				t.Errorf("problem %q repeats the file name; the core adds it", p.Message)
			}
			// The same rules hold when the add-on reads the file (shared with
			// editRegistry and the guard).
			if _, err := parseRegistry([]byte(c.body)); err == nil {
				t.Errorf("parseRegistry accepted what Validate refuses:\n%s", c.body)
			}
		})
	}

	t.Run("every problem is listed", func(t *testing.T) {
		body := "schema: 1\npolicy:\n  Delete: deny\nclusters:\n- name: Bad\n  kubeconfig: rel\n  context: a\n  color: pink\n"
		ans, err := validateKube(t, body)
		if err != nil || ans.OK {
			t.Fatalf("Validate = %+v, %v", ans, err)
		}
		var lines []int
		for _, p := range ans.Problems {
			lines = append(lines, p.Line)
		}
		if want := []int{3, 3, 5, 6, 8}; !equalInts(lines, want) {
			t.Errorf("problem lines = %v, want %v (%+v)", lines, want, ans.Problems)
		}
	})

	t.Run("an unparsable file gives the parser's line", func(t *testing.T) {
		ans, err := validateKube(t, "schema: 1\nclusters:\n- name: a\n  kubeconfig: [x\n")
		if err != nil || ans.OK || len(ans.Problems) != 1 {
			t.Fatalf("Validate = %+v, %v", ans, err)
		}
		if p := ans.Problems[0]; p.Line == 0 || p.Message == "" || strings.Contains(p.Message, "yaml:") {
			t.Errorf("problem = %+v; want the parser's line and a message without the yaml: prefix", p)
		}
	})

	t.Run("an unreadable file is not ok", func(t *testing.T) {
		ans, err := Validate(addonsdk.Context{}, protocol.ValidateRequest{Schema: 1, File: registryFileID, Path: t.TempDir()})
		if err != nil || ans.OK || len(ans.Problems) != 1 {
			t.Errorf("Validate of a directory = %+v, %v", ans, err)
		}
	})
}

func equalInts(a, b []int) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}
