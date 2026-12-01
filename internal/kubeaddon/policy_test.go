package kubeaddon

import (
	"slices"
	"strings"
	"testing"
)

// words splits a test argv written as one string; a word made of two single
// quotes stands for an empty word.
func words(argv string) []string {
	out := []string{}
	for _, w := range strings.Fields(argv) {
		if w == "''" {
			w = ""
		}
		out = append(out, w)
	}
	return out
}

// TestClassify (D-09, D-10, D-11, D-24, D-30, ROADMAP SC3): each argv lands in
// the class the decisions give it, with the verb path the built-in table and
// the user policy are looked up by.
func TestClassify(t *testing.T) {
	for _, c := range []struct {
		class Class
		argvs []string
	}{
		{ReadOnly, []string{
			"get pods", "describe pod x", "logs -f web", "top node", "top pod", "top",
			"explain pods", "api-resources", "api-versions", "version", "cluster-info",
			"diff -f x.yaml", "events", "wait --for=condition=Ready pod/x", "kustomize dir",
			"completion bash", "completion", "options", "help", "help delete",
			"auth can-i delete pods", "auth whoami", "config view", "config get-contexts",
			"config get-clusters", "config get-users", "config current-context",
			"plugin list", "kuberc view", "apply view-last-applied deploy/x",
			"rollout history deploy/x", "rollout status deploy/x",
			"__complete get po", "__completeNoDesc ''", "-n x __complete delete",
			"delete pod x -h", "--help", "-n x -h", "",
			"delete pod x --dry-run=server", "delete pod x --dry-run=client",
			"apply -f x --dry-run=none --dry-run=server", "-n x get pods -o wide --chunk-size 5",
			"get pods --context=other", "rollout --dry-run=server restart deploy/x",
		}},
		{Allowed, []string{"port-forward svc/web 8080:80", "proxy", "-n x port-forward pod/x 1:1"}},
		{LocalEdit, []string{
			"config set users.x.token fake-token-for-tests", "config set-cluster c --server=https://x",
			"config set-context c", "config set-credentials u", "config unset users.x",
			"config use-context b", "config rename-context a b", "config delete-cluster c",
			"config delete-context c", "config delete-user u", "kuberc set --section=defaults",
		}},
		{Write, []string{
			// D-09
			"delete pod x", "drain node-1", "scale deploy/x --replicas=2", "rollout restart deploy/x",
			"rollout undo deploy/x", "cordon node-1", "uncordon node-1", "taint nodes n k=v:NoSchedule",
			"replace -f x", "patch pod x -p {}", "edit deploy/x", "apply -f x", "create -f x",
			"create deployment web --image=x", "set image deploy/x c=y", "set", "label pod x a=b",
			"annotate pod x a=b", "exec pod -- sh", "cp a pod:/b", "attach pod", "debug pod",
			// D-24
			"run x --image=y", "expose deploy/x", "autoscale deploy/x --max=3", "rollout pause deploy/x",
			"rollout resume deploy/x", "certificate approve csr", "certificate deny csr",
			"auth reconcile -f x", "apply edit-last-applied deploy/x", "apply set-last-applied -f x",
			// ROADMAP SC3 and the layouts that hide the sub-verb.
			"-n x delete pod y", "rollout --namespace x restart deploy/y",
			"rollout --timeout 5s restart", "rollout", "apply --server-side -f x",
			// --dry-run forms that write.
			"delete --dry-run pod x", "delete pod x --dry-run=none", "delete pod x --dry-run=true",
			"delete pod x --dry-run=false", "delete pod x --dry-run=server --dry-run",
			"apply -f x --field-manager --dry-run=server", "delete pod -l -h",
		}},
		{Unknown, []string{
			"myplugin arg", "-n x myplugin", "myplugin -h", "myplugin --dry-run=server",
			"--kubeconf=a get", "--foo -h delete", "-n x -- get", "-- delete", "-v get",
			"config frobnicate", "config", "auth", "certificate", "kuberc", "plugin",
			"--insecure-skip-tls-verify false get",
		}},
	} {
		for _, argv := range c.argvs {
			t.Run(c.class.String()+"/"+argv, func(t *testing.T) {
				s := Scan(words(argv))
				path, class := Classify(s)
				if class != c.class {
					t.Errorf("Classify(Scan(%q)) = %v %q, want %v", words(argv), class, path, c.class)
				}
			})
		}
	}
}

// TestClassifyPath: the path is the scanned verb path (the typed word for
// completion), nil for an unknown verb.
func TestClassifyPath(t *testing.T) {
	for _, c := range []struct {
		argv string
		want []string
	}{
		{"-n x delete pod y", []string{"delete"}},
		{"rollout --namespace x restart deploy/y", []string{"rollout", "restart"}},
		{"rollout --timeout 5s restart", []string{"rollout"}},
		{"config frobnicate", []string{"config"}},
		{"__complete get", []string{"__complete"}},
		{"myplugin", nil},
		{"--kubeconf=a delete", nil},
	} {
		if path, _ := Classify(Scan(words(c.argv))); !slices.Equal(path, c.want) || (path == nil) != (c.want == nil) {
			t.Errorf("Classify(Scan(%q)) path = %q, want %q", words(c.argv), path, c.want)
		}
	}
}

// TestDefaultAction (D-09, D-11, D-24): with no user policy, read-only, allowed
// and local-edit calls are allowed; every D-09 and D-24 verb path confirms; an
// unknown verb or a write the table does not list confirms; nothing defaults
// to warn or block.
func TestDefaultAction(t *testing.T) {
	confirm := []string{
		"delete", "drain", "scale", "rollout restart", "rollout undo", "cordon", "uncordon",
		"taint", "replace", "patch", "edit", "apply", "create", "set", "label", "annotate",
		"exec", "cp", "attach", "debug",
		"run", "expose", "autoscale", "rollout pause", "rollout resume", "certificate approve",
		"certificate deny", "auth reconcile", "apply edit-last-applied", "apply set-last-applied",
		"create deployment", "set image", "rollout", "frobnicate",
	}
	for _, p := range confirm {
		if got := defaultAction(strings.Fields(p), Write); got != Confirm {
			t.Errorf("defaultAction(%q, Write) = %v, want confirm", p, got)
		}
		if got := defaultAction(strings.Fields(p), Unknown); got != Confirm {
			t.Errorf("defaultAction(%q, Unknown) = %v, want confirm", p, got)
		}
	}
	if got := defaultAction(nil, Unknown); got != Confirm {
		t.Errorf("defaultAction(nil, Unknown) = %v, want confirm", got)
	}
	for _, c := range []struct {
		path  string
		class Class
	}{
		{"get", ReadOnly}, {"__complete", ReadOnly}, {"delete", ReadOnly},
		{"port-forward", Allowed}, {"proxy", Allowed}, {"config use-context", LocalEdit},
	} {
		if got := defaultAction(strings.Fields(c.path), c.class); got != Allow {
			t.Errorf("defaultAction(%q, %v) = %v, want allow", c.path, c.class, got)
		}
	}
	for k, act := range defaultPolicy {
		if act == Warn || act == Block {
			t.Errorf("built-in table has %q: %v; D-09 has no default warn or block", k, act)
		}
	}
}

// TestLongestMatch: the two-word path wins over its group word, and the group
// word answers for any other sub-verb.
func TestLongestMatch(t *testing.T) {
	table := map[string]Action{"rollout": Block, "rollout restart": Allow}
	for _, c := range []struct {
		path string
		want Action
		ok   bool
	}{
		{"rollout restart", Allow, true}, {"rollout undo", Block, true}, {"rollout", Block, true},
		{"delete", Confirm, false},
	} {
		got, ok := longestMatch(table, strings.Fields(c.path))
		if got != c.want || ok != c.ok {
			t.Errorf("longestMatch(%q) = %v, %v; want %v, %v", c.path, got, ok, c.want, c.ok)
		}
	}
	if _, ok := longestMatch(table, nil); ok {
		t.Error("longestMatch(nil) found an entry")
	}
}

// TestClassTablesMatchTree: every path the classification tables name is in
// the generated verb tree, so a typo cannot leave a verb unclassified.
func TestClassTablesMatchTree(t *testing.T) {
	inTree := func(p string) bool {
		group, sub, two := strings.Cut(p, " ")
		if !knownVerb(group) {
			return false
		}
		if !two {
			return true
		}
		_, ok := slices.BinarySearch(kubectlGroups[group], sub)
		return ok
	}
	for name, set := range map[string]map[string]bool{"readOnlyPaths": readOnlyPaths, "allowedPaths": allowedPaths, "localEditPaths": localEditPaths} {
		for p := range set {
			if !inTree(p) {
				t.Errorf("%s lists %q, which is not in kubectl %s's verb tree", name, p, kubectlOracleVersion)
			}
		}
	}
	for p := range defaultPolicy {
		if !inTree(p) {
			t.Errorf("defaultPolicy lists %q, which is not in kubectl %s's verb tree", p, kubectlOracleVersion)
		}
	}
	for g := range writeGroups {
		if _, ok := kubectlGroups[g]; !ok {
			t.Errorf("writeGroups lists %q, which is not a group verb", g)
		}
	}
}
