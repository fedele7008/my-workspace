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

// defaultPolicy is the built-in table, keyed by verb path (a verb, or a group
// word and its sub-verb separated by one space). Plan 06 replaces the tracer's
// scanner with a table generated from the pinned kubectl; the keys carry over.
// A verb path that is not listed is Confirm (D-11).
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

// readOnlyVerbs pass at once on any cluster, before any file is read (D-10,
// Pitfall 1): kubectl's own Tab completion calls __complete through the
// wrapper, so it must never prompt.
var readOnlyVerbs = map[string]bool{
	"get": true, "describe": true, "logs": true, "top": true, "explain": true,
	"api-resources": true, "api-versions": true, "version": true, "diff": true,
	"cluster-info": true, "events": true, "wait": true,
	"auth can-i": true, "auth whoami": true, "config view": true,
	"rollout status": true, "rollout history": true, "apply view-last-applied": true,
	"help": true, "completion": true, "options": true,
	"__complete": true, "__completeNoDesc": true,
}

// groupWords are the verbs whose next word (when it is not a flag) is part of
// the verb path.
var groupWords = map[string]bool{"rollout": true, "certificate": true, "auth": true, "apply": true, "config": true}

// lookupAction is the action for verb path on a production target: the
// cluster's own policy, then kube.yaml's global policy, then the built-in table,
// first for the whole path and then for its group word; anything not found is
// Confirm (D-11, D-12). An empty verb (the scan could not tell) is Confirm.
// The policy maps were validated when kube.yaml was read; a value that still
// does not parse counts as Confirm.
func lookupAction(verb string, global, cluster map[string]string) Action {
	if verb == "" {
		return Confirm
	}
	keys := []string{verb}
	if group, _, ok := strings.Cut(verb, " "); ok {
		keys = append(keys, group)
	}
	for _, k := range keys {
		for _, layer := range []map[string]string{cluster, global} {
			if s, ok := layer[k]; ok {
				act, _ := parseAction(s)
				return act
			}
		}
		if act, ok := defaultPolicy[k]; ok {
			return act
		}
	}
	return Confirm
}
