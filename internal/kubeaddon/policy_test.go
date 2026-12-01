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
			// A-CR-01: kubectl ignores --dry-run with --raw or --edit.
			"delete --raw /api/v1/namespaces/prod --dry-run=server",
			"create --raw /api/v1/namespaces/x/pods -f p.json --dry-run=server",
			"replace --raw /api/v1/namespaces/x/pods/y -f p.json --dry-run=client",
			"create --edit -f x.yaml --dry-run=client", "delete pod x --dry-run=server --dry_run=none",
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
		{"rollout --timeout 5s restart", []string{"rollout", "restart"}},
		{"rollout --watch restart", []string{"rollout"}},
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

// TestEffectiveAction (KUBE-06, D-12, T-05-37): on a production cluster the
// action is the longest match in the cluster's own policy, else the longest
// match in kube.yaml's global policy, else the built-in table; an unknown
// target (nil cluster) skips straight to the global policy. Help, Tab
// completion and --dry-run=client|server stay read-only whatever the policy
// says, and a user policy may tighten a read-only verb path by its own key.
func TestEffectiveAction(t *testing.T) {
	prodEU := &Cluster{Name: "prod-eu", Policy: map[string]string{
		"delete": "block", "rollout": "block", "rollout restart": "allow", "drain": "warn",
	}}
	prodUS := &Cluster{Name: "prod-us"}
	reg := Registry{Schema: 1, Policy: map[string]string{
		"scale": "warn", "delete": "allow", "drain": "block", "get": "confirm", "rollout undo": "allow",
	}}
	act := func(c *Cluster, argv string) Action {
		s := Scan(words(argv))
		path, class := Classify(s)
		return effectiveAction(reg, c, path, class, s)
	}
	for _, c := range []struct {
		name    string
		cluster *Cluster
		argv    string
		want    Action
	}{
		// The cluster's own layer wins over the global one, both ways.
		{"cluster block over global allow", prodEU, "delete pod x", Block},
		{"cluster warn over global block", prodEU, "drain node-1", Warn},
		// Longest match inside the cluster layer.
		{"two-word key in the cluster layer", prodEU, "rollout restart deploy/x", Allow},
		{"group word in the cluster layer", prodEU, "rollout undo deploy/x", Block},
		{"group word alone in the cluster layer", prodEU, "rollout", Block},
		// The cluster layer is consulted whole before the global one: its group
		// word beats the global two-word key.
		{"cluster group word over global two-word key", prodEU, "rollout undo deploy/x", Block},
		// The global layer answers what the cluster does not list.
		{"global warn", prodEU, "scale deploy/x --replicas=2", Warn},
		{"global allow without cluster overrides", prodUS, "delete pod x", Allow},
		{"global block without cluster overrides", prodUS, "drain node-1", Block},
		{"global two-word key", prodUS, "rollout undo deploy/x", Allow},
		// The built-in table answers the rest.
		{"built-in confirm", prodUS, "rollout restart deploy/x", Confirm},
		{"built-in confirm for an unlisted write", prodEU, "label pod x a=b", Confirm},
		{"built-in confirm for an unknown verb", prodEU, "myplugin arg", Confirm},
		{"built-in allow", prodEU, "port-forward svc/web 1:1", Allow},
		// An unknown target uses the global policy and the built-in table, never
		// a cluster's.
		{"unknown target global allow", nil, "delete pod x", Allow},
		{"unknown target global warn", nil, "scale deploy/x", Warn},
		{"unknown target built-in", nil, "rollout restart deploy/x", Confirm},
		// A user policy may tighten a read-only verb path by its own key.
		{"tightened read-only verb", prodUS, "get pods", Confirm},
		{"tightened read-only verb on an unknown target", nil, "get pods -o wide", Confirm},
		{"untouched read-only verb", prodUS, "describe pod x", Allow},
		// Help, completion and dry-run client/server are read-only whatever
		// the policy says.
		{"help", prodEU, "delete pod x -h", Allow},
		{"help of a tightened verb", prodUS, "get -h", Allow},
		{"completion", prodEU, "__complete delete pod ''", Allow},
		{"completion of a tightened verb", prodUS, "__complete get ''", Allow},
		{"dry-run server", prodEU, "delete pod x --dry-run=server", Allow},
		{"dry-run client", prodUS, "drain node-1 --dry-run=client", Allow},
		{"dry-run of a tightened read-only verb", prodUS, "get pods --dry-run=client", Allow},
		// A bare --dry-run is a write, and help means nothing to a plugin.
		{"bare dry-run", prodEU, "delete --dry-run pod x", Block},
		{"plugin help", prodEU, "myplugin -h", Confirm},
		{"plugin dry-run", prodEU, "myplugin --dry-run=server", Confirm},
	} {
		t.Run(c.name, func(t *testing.T) {
			if got := act(c.cluster, c.argv); got != c.want {
				t.Errorf("effectiveAction(%q) = %v, want %v", c.argv, got, c.want)
			}
		})
	}
}

// TestEffectiveActionGroupWord: a group word in a user policy covers the
// group's writes and the sub-verbs the guard cannot vouch for, never its
// read-only, allowed or local-edit sub-verbs, which answer only to their own
// two-word key (rollout: block leaves rollout status alone).
func TestEffectiveActionGroupWord(t *testing.T) {
	c := &Cluster{Name: "prod-eu", Policy: map[string]string{
		"rollout": "block", "config": "block", "auth": "block", "apply": "block", "top node": "block",
	}}
	for _, x := range []struct {
		argv string
		want Action
	}{
		{"rollout status deploy/x", Allow}, {"rollout history deploy/x", Allow},
		{"rollout pause deploy/x", Block},
		{"config view", Allow}, {"config use-context b", Allow}, {"config frobnicate", Block},
		{"auth can-i get pods", Allow}, {"auth reconcile -f x", Block},
		{"apply view-last-applied deploy/x", Allow}, {"apply -f x", Block},
		{"top node", Block}, {"top pod", Allow},
	} {
		s := Scan(words(x.argv))
		path, class := Classify(s)
		if got := effectiveAction(Registry{}, c, path, class, s); got != x.want {
			t.Errorf("effectiveAction(%q) = %v, want %v", x.argv, got, x.want)
		}
	}
}

// TestEffectiveActionNoPolicy: with no user policy at all the effective
// action is the built-in one for every class.
func TestEffectiveActionNoPolicy(t *testing.T) {
	for _, argv := range []string{
		"delete pod x", "rollout restart deploy/x", "get pods", "port-forward svc/x 1:1",
		"config use-context b", "myplugin", "frobnicate", "set image deploy/x c=y",
	} {
		s := Scan(words(argv))
		path, class := Classify(s)
		for _, c := range []*Cluster{nil, {Name: "prod-eu"}} {
			if got, want := effectiveAction(Registry{}, c, path, class, s), defaultAction(path, class); got != want {
				t.Errorf("effectiveAction(%q, cluster %v) = %v, want built-in %v", argv, c != nil, got, want)
			}
		}
	}
}

// TestEffectiveActionPastFlags (A-WR-04): a flag between the group word and
// its sub-verb never drops a sub-verb key: rollout undo is found past
// --to-revision=2, and when the scan cannot tell the sub-verb for sure (a
// flag of apply's own it does not know), the strictest of the group word and
// every sub-verb key of the layer decides.
func TestEffectiveActionPastFlags(t *testing.T) {
	c := &Cluster{Name: "prod-eu", Policy: map[string]string{
		"rollout": "allow", "rollout undo": "block",
		"apply": "allow", "apply edit-last-applied": "block",
		"create": "warn", "create deployment": "block",
	}}
	for _, x := range []struct {
		argv string
		want Action
	}{
		{"rollout undo deploy/x", Block},
		{"rollout --to-revision=2 undo deploy/x", Block},
		{"rollout --to-revision 3 undo deploy/x", Block},
		{"rollout restart deploy/x", Allow},
		{"rollout --timeout 5s restart deploy/x", Allow},
		{"apply --server-side edit-last-applied deploy/x", Block},
		{"apply --server-side -f x.yaml", Allow},
		{"create deploy web --image=x", Block},
		{"create --save-config deploy web", Block},
		{"create configmap x", Warn},
		{"rollout --foo -- undo deploy/x", Block},
		{"'' delete pod x", Confirm},
	} {
		s := Scan(words(x.argv))
		path, class := Classify(s)
		if got := effectiveAction(Registry{}, c, path, class, s); got != x.want {
			t.Errorf("effectiveAction(%q) = %v (path %q), want %v", x.argv, got, path, x.want)
		}
	}
	// The global layer and the built-in table follow the same rule.
	reg := Registry{Policy: map[string]string{"apply": "allow", "apply set-last-applied": "block"}}
	for _, x := range []struct {
		argv string
		want Action
	}{
		{"apply --force set-last-applied -f x", Block},
		{"apply --force -f x", Allow},
	} {
		s := Scan(words(x.argv))
		path, class := Classify(s)
		if got := effectiveAction(reg, nil, path, class, s); got != x.want {
			t.Errorf("unknown target: effectiveAction(%q) = %v, want %v", x.argv, got, x.want)
		}
	}
	s := Scan(words("apply --force edit-last-applied deploy/x"))
	path, class := Classify(s)
	if got := effectiveAction(Registry{}, nil, path, class, s); got != Confirm {
		t.Errorf("built-in: effectiveAction(apply --force edit-last-applied) = %v, want confirm", got)
	}
	dp := map[string]string{"delete": "block"}
	s = Scan([]string{"", "delete", "pod", "x"})
	path, class = Classify(s)
	if got := effectiveAction(Registry{Policy: dp}, nil, path, class, s); got != Block {
		t.Errorf("an empty first word: effectiveAction = %v, want block", got)
	}
}

// TestEffectiveActionUnsureStrictest: when the sub-verb is unsure, a layer
// that names one sub-verb does not decide for the whole group. The strictest
// action of every layer and of the built-in table wins, so a relaxing key for
// one sub-verb never relaxes a call that may be another sub-verb.
func TestEffectiveActionUnsureStrictest(t *testing.T) {
	for _, x := range []struct {
		name    string
		cluster map[string]string
		global  map[string]string
		argv    string
		want    Action
	}{
		{"global relaxes one sub-verb", nil, map[string]string{"rollout pause": "allow"}, "rollout --foo -- restart deploy/x", Confirm},
		{"cluster relaxes one sub-verb", map[string]string{"rollout pause": "allow"}, nil, "rollout --foo -- restart deploy/x", Confirm},
		{"cluster allows, global blocks", map[string]string{"rollout": "allow"}, map[string]string{"rollout undo": "block"}, "rollout --foo -- undo deploy/x", Block},
		{"apply flag relaxed", nil, map[string]string{"apply": "allow", "apply view-last-applied": "allow"}, "apply --server-side edit-last-applied deploy/x", Confirm},
		{"stricter user key kept", nil, map[string]string{"rollout status": "block"}, "rollout --foo -- restart deploy/x", Block},
	} {
		t.Run(x.name, func(t *testing.T) {
			s := Scan(words(x.argv))
			if !s.SubUnsure {
				t.Fatalf("Scan(%q) is not SubUnsure; the case does not test the branch", x.argv)
			}
			path, class := Classify(s)
			var c *Cluster
			if x.cluster != nil {
				c = &Cluster{Name: "prod-eu", Policy: x.cluster}
			}
			if got := effectiveAction(Registry{Policy: x.global}, c, path, class, s); got != x.want {
				t.Errorf("effectiveAction(%q) = %v, want %v", x.argv, got, x.want)
			}
		})
	}
}
