package kubeaddon

import "strings"

// Action is what the guard does with a kubectl call on a production (or
// unknown) target.
type Action int

// The guard's actions. The zero value is Allow; a lookup that finds nothing
// returns Confirm, never the zero value.
const (
	// Allow runs kubectl at once.
	Allow Action = iota
	// Warn prints a warning on stderr and runs kubectl.
	Warn
	// Confirm runs kubectl only after the user typed the cluster name on the
	// terminal (D-13, D-26).
	Confirm
	// Block refuses with status 1.
	Block
)

// String is the action's word in kube.yaml.
func (a Action) String() string {
	switch a {
	case Allow:
		return "allow"
	case Warn:
		return "warn"
	case Confirm:
		return "confirm"
	case Block:
		return "block"
	}
	return "unknown"
}

// parseAction reads an action word of kube.yaml.
func parseAction(s string) (Action, bool) {
	switch s {
	case "allow":
		return Allow, true
	case "warn":
		return Warn, true
	case "confirm":
		return Confirm, true
	case "block":
		return Block, true
	}
	return Confirm, false
}

// defaultPolicy is the built-in table for writes and unknown verbs, keyed by
// verb path (a verb, or a group word and its sub-verb separated by one space)
// and looked up by longest match. A path it does not list is Confirm (D-11).
// There is no default warn or block (D-09).
var defaultPolicy = map[string]Action{
	// D-09: the default confirm verbs.
	"delete": Confirm, "drain": Confirm, "scale": Confirm,
	"rollout restart": Confirm, "rollout undo": Confirm,
	"cordon": Confirm, "uncordon": Confirm, "taint": Confirm,
	"replace": Confirm, "patch": Confirm, "edit": Confirm, "apply": Confirm,
	"create": Confirm, "set": Confirm, "label": Confirm, "annotate": Confirm,
	"exec": Confirm, "cp": Confirm, "attach": Confirm, "debug": Confirm,
	// D-24: known writes added to the confirm set.
	"run": Confirm, "expose": Confirm, "autoscale": Confirm,
	"rollout pause": Confirm, "rollout resume": Confirm,
	"certificate approve": Confirm, "certificate deny": Confirm,
	"auth reconcile":          Confirm,
	"apply edit-last-applied": Confirm, "apply set-last-applied": Confirm,
	// D-09: allowed on production.
	"port-forward": Allow, "proxy": Allow,
}

// Class is what a kubectl call does, as far as the scan can tell.
type Class int

// The classes. Only Write and Unknown are guarded on a production target.
const (
	// ReadOnly changes nothing anywhere: it runs at once on any cluster,
	// before any file is read (D-10, Pitfall 1).
	ReadOnly Class = iota
	// Allowed talks to the cluster but is allowed on production (D-09).
	Allowed
	// LocalEdit changes a local kubeconfig or kuberc and no cluster; the next
	// call resolves its target afresh.
	LocalEdit
	// Write is a known verb that may change the cluster.
	Write
	// Unknown is a call whose verb the scan cannot vouch for (D-11).
	Unknown
)

// String is the class name for messages and tests.
func (c Class) String() string {
	switch c {
	case ReadOnly:
		return "read-only"
	case Allowed:
		return "allowed"
	case LocalEdit:
		return "local-edit"
	case Write:
		return "write"
	case Unknown:
		return "unknown"
	}
	return "invalid"
}

// readOnlyPaths are the verb paths that change nothing (D-10). Only an exact
// match counts: a group word alone is read-only only when every one of its
// sub-verbs is (top, completion).
var readOnlyPaths = setOf(
	"get", "describe", "logs", "top", "top node", "top pod", "explain",
	"api-resources", "api-versions", "version", "cluster-info", "diff", "events",
	"wait", "kustomize", "options", "help",
	"completion", "completion bash", "completion fish", "completion powershell", "completion zsh",
	"auth can-i", "auth whoami",
	"config view", "config get-contexts", "config get-clusters", "config get-users", "config current-context",
	"plugin list", "kuberc view", "apply view-last-applied", "rollout history", "rollout status",
)

// allowedPaths reach the cluster but are allowed on production (D-09).
var allowedPaths = setOf("port-forward", "proxy")

// localEditPaths edit a local kubeconfig or kuberc only.
var localEditPaths = setOf(
	"config set", "config set-cluster", "config set-context", "config set-credentials",
	"config unset", "config use-context", "config rename-context",
	"config delete-cluster", "config delete-context", "config delete-user",
	"kuberc set",
)

// writeGroups are the group verbs whose own rule is write: left without a
// recognised sub-verb (a per-verb flag first, or an unknown sub-verb) they are
// Write. Any other group word alone is Unknown.
var writeGroups = setOf("apply", "create", "rollout", "set")

func setOf(paths ...string) map[string]bool {
	m := make(map[string]bool, len(paths))
	for _, p := range paths {
		m[p] = true
	}
	return m
}

// Classify maps a scan to the verb path the policy is looked up by and the
// call's class (D-09, D-10, D-11, D-24, D-30). Tab completion, help for a known
// verb or for kubectl itself, and a known verb whose last --dry-run is client
// or server are read-only (alwaysReadOnly). An unknown flag before the verb, a
// -- before it, a word outside the verb tree (help and --dry-run mean nothing
// to a plugin) and a non-write group word alone are Unknown. path is nil for an
// unknown verb.
func Classify(s ScanResult) (path []string, class Class) {
	switch {
	case s.Complete:
		return []string{s.Word}, ReadOnly
	case alwaysReadOnly(s):
		return s.Verb, ReadOnly
	case s.UnknownPre || s.NoVerb || s.Verb == nil:
		return nil, Unknown
	}
	key := strings.Join(s.Verb, " ")
	switch {
	case readOnlyPaths[key]:
		return s.Verb, ReadOnly
	case allowedPaths[key]:
		return s.Verb, Allowed
	case localEditPaths[key]:
		return s.Verb, LocalEdit
	}
	if _, group := kubectlGroups[key]; group && !writeGroups[key] {
		return s.Verb, Unknown
	}
	return s.Verb, Write
}

// policyKeys are the lookup keys for a verb path, longest first: the whole
// path, then its group word.
func policyKeys(path []string) []string {
	switch len(path) {
	case 0:
		return nil
	case 1:
		return []string{path[0]}
	}
	return []string{strings.Join(path[:2], " "), path[0]}
}

// longestMatch looks path up in table, the two-word path before its group word.
func longestMatch(table map[string]Action, path []string) (Action, bool) {
	for _, k := range policyKeys(path) {
		if act, ok := table[k]; ok {
			return act, true
		}
	}
	return Confirm, false
}

// defaultAction is the built-in action for a call on a production or unknown
// target: ReadOnly, Allowed and LocalEdit are allowed; Write and Unknown are
// looked up in the built-in table by longest match, and Confirm when it does
// not list them (D-11).
func defaultAction(path []string, class Class) Action {
	switch class {
	case ReadOnly, Allowed, LocalEdit:
		return Allow
	}
	act, _ := longestMatch(defaultPolicy, path)
	return act
}

// alwaysReadOnly reports whether a call is read-only whatever any policy says
// (D-10, D-11, D-30): Tab completion, help for a known verb or for kubectl
// itself, and a known verb whose last --dry-run is client or server unless a
// flag that makes kubectl ignore it is in play (DryRunBypass, A-CR-01). Help
// and --dry-run mean nothing to a plugin, a word after an unknown leading flag
// or after --, so those stay guarded.
func alwaysReadOnly(s ScanResult) bool {
	switch {
	case s.Complete:
		return true
	case s.UnknownPre || s.NoVerb:
		return false
	case s.Help && (s.Verb != nil || s.Word == ""):
		return true
	case s.Verb == nil:
		return false
	}
	return !s.DryRunBypass && (s.DryRun == "client" || s.DryRun == "server")
}

// userKeys are the keys a user policy map is searched by for a call, longest
// first. A group word covers the group's writes and the sub-verbs the guard
// cannot vouch for; a read-only, allowed or local-edit sub-verb answers only to
// its own two-word key, so rollout: block leaves rollout status alone.
func userKeys(path []string, class Class) []string {
	keys := policyKeys(path)
	if class != Write && class != Unknown && len(keys) > 1 {
		keys = keys[:1]
	}
	return keys
}

// effectiveAction is the action for a call on a production cluster c, or on an
// unknown target when c is nil (KUBE-06, D-12). Help, Tab completion and
// --dry-run=client|server are allowed whatever the policy says. Otherwise the
// verb path is looked up by longest match in the cluster's own policy map,
// then in kube.yaml's global map, then in the built-in table (defaultAction):
// the first layer that names the path decides. When the sub-verb of a group
// is unsure (ScanResult.SubUnsure), no layer decides alone: the strictest
// action across every layer and the built-in table wins. An unknown target uses the
// global map and the built-in table, never a cluster's overrides (T-05-37). A
// user map may tighten or relax any verb path, read-only ones included; an
// unknown verb (nil path) cannot be named, so it stays Confirm. The maps were
// validated when kube.yaml was read; a value that still does not parse counts
// as Confirm. A non-production cluster never gets here: it is not guarded.
func effectiveAction(reg Registry, c *Cluster, path []string, class Class, s ScanResult) Action {
	if alwaysReadOnly(s) {
		return Allow
	}
	layers := []map[string]string{reg.Policy}
	if c != nil {
		layers = []map[string]string{c.Policy, reg.Policy}
	}
	if s.SubUnsure && len(path) == 1 {
		// A-WR-04: the sub-verb cannot be told for sure, so no layer
		// decides alone: the strictest action any layer or the built-in
		// table gives the group word or any of its sub-verbs wins. A key
		// that relaxes one sub-verb then never relaxes a call that may be
		// another one.
		keys := groupKeys(path[0])
		best := defaultAction(path, class)
		for _, layer := range layers {
			if act, ok := strictest(layer, keys); ok {
				best = max(best, act)
			}
		}
		builtin := map[string]string{}
		for k, act := range defaultPolicy {
			builtin[k] = act.String()
		}
		if act, ok := strictest(builtin, keys); ok {
			best = max(best, act)
		}
		return best
	}
	for _, layer := range layers {
		for _, k := range userKeys(path, class) {
			if v, ok := layer[k]; ok {
				act, _ := parseAction(v)
				return act
			}
		}
	}
	return defaultAction(path, class)
}

// groupKeys are the policy keys of a group verb: the group word and each of
// its sub-verb paths.
func groupKeys(group string) []string {
	keys := []string{group}
	for _, sub := range kubectlGroups[group] {
		keys = append(keys, group+" "+sub)
	}
	return keys
}

// strictest is the strictest action (Block > Confirm > Warn > Allow) layer
// gives any of keys, and whether it names one at all. A value that does not
// parse counts as Confirm.
func strictest(layer map[string]string, keys []string) (Action, bool) {
	best, found := Allow, false
	for _, k := range keys {
		if v, ok := layer[k]; ok {
			act, _ := parseAction(v)
			best, found = max(best, act), true
		}
	}
	return best, found
}

// tightens reports whether reg's global policy or any cluster's policy names
// the read-only verb path itself: only then does a read-only call leave the
// fast path and resolve its target.
func (reg Registry) tightens(path []string) bool {
	keys := userKeys(path, ReadOnly)
	if len(keys) == 0 {
		return false
	}
	if _, ok := reg.Policy[keys[0]]; ok {
		return true
	}
	for _, c := range reg.Clusters {
		if _, ok := c.Policy[keys[0]]; ok {
			return true
		}
	}
	return false
}
