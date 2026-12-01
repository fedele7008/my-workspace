package kubeaddon

import (
	"encoding/json"
	"os"
	"slices"
	"sort"
	"strings"
	"testing"
)

// The oracle: testdata/oracle/kubectl-v1.37.3.json and optable_gen.go are
// generated from the real kubectl v1.37.3 by `make gen-kube-oracle`
// (tools/kube-oracle). These tests need no Docker and no kubectl; they pin that
// the generated Go tables equal the committed JSON and that the facts the
// scanner relies on hold (KUBE-05).

type oracleFlag struct {
	Long       string `json:"long"`
	Short      string `json:"short"`
	TakesValue bool   `json:"takes_value"`
}

type oracleDoc struct {
	Schema  int                 `json:"schema"`
	Kubectl string              `json:"kubectl"`
	Flags   []oracleFlag        `json:"flags"`
	Verbs   []string            `json:"verbs"`
	Groups  map[string][]string `json:"groups"`
	Raw     map[string]string   `json:"raw"`
}

func loadOracle(t *testing.T) oracleDoc {
	t.Helper()
	data, err := os.ReadFile("testdata/oracle/kubectl-v1.37.3.json")
	if err != nil {
		t.Fatal(err)
	}
	var d oracleDoc
	if err := json.Unmarshal(data, &d); err != nil {
		t.Fatalf("kubectl-v1.37.3.json: %v", err)
	}
	return d
}

func globalFlag(long string) (flagSpec, bool) {
	for _, f := range kubectlGlobalFlags {
		if f.Long == long {
			return f, true
		}
	}
	return flagSpec{}, false
}

// TestOracleDrift fails when optable_gen.go and testdata/oracle/kubectl-v1.37.3.json
// disagree, in either direction. Regenerate with `make gen-kube-oracle`; never
// edit either by hand.
func TestOracleDrift(t *testing.T) {
	d := loadOracle(t)
	if d.Schema != 1 {
		t.Fatalf("kubectl-v1.37.3.json schema = %d, want 1", d.Schema)
	}
	if d.Kubectl != kubectlOracleVersion || kubectlOracleVersion != "v1.37.3" {
		t.Errorf("version: json %q, optable_gen.go %q, want v1.37.3", d.Kubectl, kubectlOracleVersion)
	}
	jsonFlags := make([]flagSpec, len(d.Flags))
	for i, f := range d.Flags {
		jsonFlags[i] = flagSpec{Long: f.Long, Short: f.Short, TakesValue: f.TakesValue}
	}
	if !slices.Equal(jsonFlags, kubectlGlobalFlags) {
		t.Errorf("global flags:\n json %+v\n go   %+v", jsonFlags, kubectlGlobalFlags)
	}
	if !slices.Equal(d.Verbs, kubectlVerbs) {
		t.Errorf("verbs:\n json %v\n go   %v", d.Verbs, kubectlVerbs)
	}
	if len(d.Groups) != len(kubectlGroups) {
		t.Errorf("groups: json has %d, go %d", len(d.Groups), len(kubectlGroups))
	}
	for g, subs := range d.Groups {
		if !slices.Equal(subs, kubectlGroups[g]) {
			t.Errorf("group %s: json %v, go %v", g, subs, kubectlGroups[g])
		}
	}
	for g := range kubectlGroups {
		if _, ok := d.Groups[g]; !ok {
			t.Errorf("group %s is in optable_gen.go but not in the json", g)
		}
	}
	if len(d.Raw) == 0 || !strings.Contains(d.Raw["options"], "--kubeconfig=''") {
		t.Errorf("the json lost the raw kubectl options capture")
	}
}

// TestOracleExpectations pins the kubectl facts the guard's scanner depends on;
// a regenerated table that changes one of them must be looked at, not accepted.
func TestOracleExpectations(t *testing.T) {
	// Booleans never take the next token (`--insecure-skip-tls-verify false get`
	// makes "false" the verb, 05-RESEARCH Pattern 1).
	for _, long := range []string{"--disable-compression", "--insecure-skip-tls-verify", "--match-server-version", "--warnings-as-errors"} {
		f, ok := globalFlag(long)
		if !ok || f.TakesValue || f.Short != "" {
			t.Errorf("%s = %+v (found %v), want a boolean without a short form", long, f, ok)
		}
	}
	// Value flags take `--flag=value` or the next token; the short forms too.
	for _, c := range []struct{ long, short string }{
		{"--kubeconfig", ""}, {"--context", ""}, {"--cluster", ""},
		{"--server", "-s"}, {"--namespace", "-n"}, {"--v", "-v"},
		{"--kuberc", ""}, {"--as", ""}, {"--user", ""}, {"--token", ""},
	} {
		f, ok := globalFlag(c.long)
		if !ok || !f.TakesValue || f.Short != c.short {
			t.Errorf("%s = %+v (found %v), want a value flag with short form %q", c.long, f, ok, c.short)
		}
	}

	for _, w := range []string{"history", "pause", "restart", "resume", "status", "undo"} {
		if !slices.Contains(kubectlGroups["rollout"], w) {
			t.Errorf("rollout sub-verbs %v lack %s", kubectlGroups["rollout"], w)
		}
	}
	for _, w := range []string{"edit-last-applied", "set-last-applied", "view-last-applied"} {
		if !slices.Contains(kubectlGroups["apply"], w) {
			t.Errorf("apply sub-verbs %v lack %s", kubectlGroups["apply"], w)
		}
	}
	for _, v := range []string{"port-forward", "proxy", "debug", "events"} {
		if !slices.Contains(kubectlVerbs, v) {
			t.Errorf("%s is not a top-level verb in %v", v, kubectlVerbs)
		}
	}
	if len(kubectlVerbs) != 45 || !sort.StringsAreSorted(kubectlVerbs) {
		t.Errorf("kubectlVerbs: %d entries (sorted %v), want 45 sorted", len(kubectlVerbs), sort.StringsAreSorted(kubectlVerbs))
	}
	for g, subs := range kubectlGroups {
		if !slices.Contains(kubectlVerbs, g) {
			t.Errorf("group %s is not a top-level verb", g)
		}
		if len(subs) == 0 || !sort.StringsAreSorted(subs) {
			t.Errorf("group %s sub-verbs %v are empty or unsorted", g, subs)
		}
	}

	// kubectl accepts no abbreviation (`--kubeconf=x`, `--cont=b` are unknown
	// flags), so the table holds exact spellings only: every Long and Short is a
	// distinct complete name, and names that are prefixes of others stay separate
	// entries a scanner must match exactly (a prefix match would read --user as
	// --username or --profile as --profile-output).
	seen := map[string]bool{}
	for i, f := range kubectlGlobalFlags {
		if !strings.HasPrefix(f.Long, "--") || len(f.Long) < 3 {
			t.Errorf("flag %+v: Long is not a --name spelling", f)
		}
		if f.Short != "" && (len(f.Short) != 2 || f.Short[0] != '-' || f.Short[1] == '-') {
			t.Errorf("flag %+v: Short is not a -x spelling", f)
		}
		for _, n := range []string{f.Long, f.Short} {
			if n == "" {
				continue
			}
			if seen[n] {
				t.Errorf("spelling %s appears twice", n)
			}
			seen[n] = true
		}
		if i > 0 && kubectlGlobalFlags[i-1].Long >= f.Long {
			t.Errorf("flags are not sorted by Long at %s", f.Long)
		}
	}
	for _, pair := range [][2]string{{"--as", "--as-group"}, {"--user", "--username"}, {"--profile", "--profile-output"}} {
		a, okA := globalFlag(pair[0])
		b, okB := globalFlag(pair[1])
		if !okA || !okB || a == b {
			t.Errorf("%s and %s must be separate exact entries (found %v %v)", pair[0], pair[1], okA, okB)
		}
	}
}
