package kubeaddon

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"my-workspace/internal/fsutil"
	"my-workspace/internal/matcher"
	"my-workspace/internal/yamlio"
	"my-workspace/pkg/addonsdk"
	"my-workspace/pkg/protocol"
)

func init() {
	registerHook(func(_ *protocol.Manifest, h *addonsdk.Handlers) {
		h.Validate = Validate
	})
}

// policyKeyPattern is a verb path in a policy map: a verb, or a group word and
// its sub-verb separated by one space, in kubectl's lowercase spelling.
var policyKeyPattern = regexp.MustCompile(`^[a-z][a-z0-9-]{0,62}( [a-z][a-z0-9-]{0,62})?$`)

// registryProblem is one rule kube.yaml breaks; line is 1-based, 0 when the
// problem has no line.
type registryProblem struct {
	line int
	msg  string
}

// Validate is the add-on's `__validate` handler for kube.yaml (`my-workspace
// config edit kube`, 03.2 D-16). It reads the file the core resolved and checks
// it with checkRegistry, the rules LoadRegistry and editRegistry apply, so the
// three can never disagree; every problem is listed with its line. A file that
// is not there is fine (nothing registered yet). It never changes the file.
func Validate(_ addonsdk.Context, req protocol.ValidateRequest) (protocol.ValidateAnswer, error) {
	if req.File != registryFileID {
		return protocol.ValidateAnswer{}, fmt.Errorf("unknown file id %q", matcher.Sanitize(req.File))
	}
	if !filepath.IsAbs(req.Path) {
		return protocol.ValidateAnswer{}, errors.New("the path must be absolute")
	}
	data, err := fsutil.ReadResolved(req.Path, RegistryMax)
	if errors.Is(err, os.ErrNotExist) {
		return protocol.ValidateAnswer{OK: true}, nil
	}
	if err != nil {
		return protocol.ValidateAnswer{Problems: []protocol.ValidateProblem{{Message: matcher.Sanitize(err.Error())}}}, nil
	}
	problems := checkRegistry(data)
	if len(problems) == 0 {
		return protocol.ValidateAnswer{OK: true}, nil
	}
	ans := protocol.ValidateAnswer{}
	for _, p := range problems {
		ans.Problems = append(ans.Problems, protocol.ValidateProblem{Line: p.line, Message: matcher.Sanitize(p.msg)})
	}
	return ans, nil
}

// yamlLineRE splits a YAML library error into its line and message.
var yamlLineRE = regexp.MustCompile(`^(?:yaml: )?(?:unmarshal errors:\n\s*)?line (\d+): (.*)`)

// yamlProblem turns a YAML library error into a problem with its line.
func yamlProblem(err error) registryProblem {
	msg := err.Error()
	if m := yamlLineRE.FindStringSubmatch(msg); m != nil {
		line, _ := strconv.Atoi(m[1])
		return registryProblem{line: line, msg: strings.SplitN(m[2], "\n", 2)[0]}
	}
	return registryProblem{msg: strings.SplitN(strings.TrimPrefix(msg, "yaml: "), "\n", 2)[0]}
}

// checkRegistry is every rule kube.yaml must keep, in file order: it parses,
// its top level is a mapping, no mapping repeats a key, no key is unknown
// (registryKeys, clusterKeys), schema is 1, the
// policy maps have verb-path keys and allow/warn/confirm/block values, and each
// cluster has a valid unique name, an absolute kubeconfig path and a context
// (neither with a control character), true or false flags and a known color.
// Whatever still does not decode into Registry is a problem too. An empty file
// has no schema, so it is a problem (the guard then knows no cluster).
func checkRegistry(data []byte) []registryProblem {
	_, ps := decodeRegistry(data)
	return ps
}

// decodeRegistry is checkRegistry that also hands back the decoded registry
// when there is no problem.
func decodeRegistry(data []byte) (Registry, []registryProblem) {
	doc, err := yamlio.UnmarshalNode(data)
	if err != nil {
		return Registry{}, []registryProblem{yamlProblem(err)}
	}
	if doc.Kind == 0 || len(doc.Content) == 0 {
		return Registry{}, []registryProblem{{msg: fmt.Sprintf("schema is missing (want %d)", registrySchema)}}
	}
	root := doc.Content[0]
	if root.Kind != yamlio.MappingNode {
		return Registry{}, []registryProblem{{line: root.Line, msg: "the top level must be a mapping"}}
	}
	var ps []registryProblem
	add := func(n *yamlio.Node, format string, args ...any) {
		ps = append(ps, registryProblem{line: n.Line, msg: fmt.Sprintf(format, args...)})
	}
	duplicateKeys(root, add)
	unknownKeys(root, registryKeys, add)

	if _, v, i := yamlio.MapLookup(root, "schema"); i < 0 {
		add(root, "schema is missing (want %d)", registrySchema)
	} else if v.Kind != yamlio.ScalarNode || v.Tag != "!!int" {
		add(v, "schema must be the number %d", registrySchema)
	} else if n, err := strconv.Atoi(v.Value); err != nil || n != registrySchema {
		add(v, "schema %s is not supported (want %d)", v.Value, registrySchema)
	}
	if _, v, i := yamlio.MapLookup(root, "policy"); i >= 0 {
		checkPolicyNode(v, add)
	}
	if _, v, i := yamlio.MapLookup(root, "clusters"); i >= 0 && !isNull(v) {
		if v.Kind != yamlio.SequenceNode {
			add(v, "clusters must be a list")
		} else {
			seen := map[string]bool{}
			for _, item := range v.Content {
				checkClusterNode(item, seen, add)
			}
		}
	}
	if len(ps) > 0 {
		return Registry{}, ps
	}
	var r Registry
	if err := yamlio.Unmarshal(data, &r); err != nil {
		return Registry{}, []registryProblem{yamlProblem(err)}
	}
	return r, nil
}

// checkClusterNode checks one entry of the clusters list. Messages carry no
// cluster label: the line says where, and `my-workspace: kube.yaml line N: `
// leaves about 45 columns of an 80-column line.
func checkClusterNode(item *yamlio.Node, seen map[string]bool, add func(*yamlio.Node, string, ...any)) {
	if item.Kind != yamlio.MappingNode {
		add(item, "each cluster must be a mapping")
		return
	}
	unknownKeys(item, clusterKeys, add)
	get := func(key string) (*yamlio.Node, string, bool) {
		_, v, i := yamlio.MapLookup(item, key)
		if i < 0 || isNull(v) {
			return item, "", false
		}
		if v.Kind != yamlio.ScalarNode {
			return v, "", true
		}
		return v, v.Value, true
	}
	n, name, _ := get("name")
	switch {
	case !clusterNamePattern.MatchString(name):
		add(n, "name %q: use a-z 0-9 . _ - (at most 64)", name)
	case seen[name]:
		add(n, "name %q is listed twice", name)
	}
	seen[name] = true
	if n, kc, _ := get("kubeconfig"); !filepath.IsAbs(kc) {
		add(n, "kubeconfig must be an absolute path")
	} else if hasControl(kc) {
		// Path and context reach directives, the prompt index and messages: a
		// control character (tab and newline included) has no place in either.
		add(n, "kubeconfig contains a control character")
	}
	if n, ctx, _ := get("context"); ctx == "" || hasControl(ctx) {
		add(n, "context must be set, without control characters")
	}
	for _, key := range []string{"production", "pinned", "copied"} {
		if n, _, ok := get(key); ok && (n.Kind != yamlio.ScalarNode || n.Tag != "!!bool") {
			add(n, "%s must be true or false", key)
		}
	}
	if n, color, ok := get("color"); ok && !slices.Contains(clusterColors, color) {
		add(n, "unknown color %q", color)
	}
	if _, v, i := yamlio.MapLookup(item, "policy"); i >= 0 {
		checkPolicyNode(v, add)
	}
}

// checkPolicyNode checks a policy map (global or a cluster's): verb-path keys
// and allow/warn/confirm/block values. A null map is an empty one.
func checkPolicyNode(m *yamlio.Node, add func(*yamlio.Node, string, ...any)) {
	if isNull(m) {
		return
	}
	if m.Kind != yamlio.MappingNode {
		add(m, "policy must map verb paths to actions")
		return
	}
	for i := 0; i+1 < len(m.Content); i += 2 {
		k, v := m.Content[i], m.Content[i+1]
		if k.Kind != yamlio.ScalarNode || !policyKeyPattern.MatchString(k.Value) {
			add(k, "%q is not a verb path", k.Value)
		}
		if _, ok := parseAction(v.Value); v.Kind != yamlio.ScalarNode || !ok {
			add(v, "%q must be allow, warn, confirm or block", v.Value)
		}
	}
}

// duplicateKeys reports every mapping key in the tree that repeats an earlier
// key of the same mapping: the YAML library would refuse the file, and a
// second `delete:` in a policy must never silently win.
func duplicateKeys(n *yamlio.Node, add func(*yamlio.Node, string, ...any)) {
	if n.Kind == yamlio.MappingNode {
		first := map[string]int{}
		for i := 0; i+1 < len(n.Content); i += 2 {
			k := n.Content[i]
			if k.Kind != yamlio.ScalarNode {
				continue
			}
			if line, ok := first[k.Value]; ok {
				add(k, "key %q is already defined at line %d", k.Value, line)
			} else {
				first[k.Value] = k.Line
			}
		}
	}
	for _, c := range n.Content {
		duplicateKeys(c, add)
	}
}

// registryKeys and clusterKeys are the keys kube.yaml's top level and a
// cluster entry may have (the yaml tags of Registry and Cluster).
var (
	registryKeys = setOf("schema", "policy", "clusters")
	clusterKeys  = setOf("name", "kubeconfig", "context", "server", "pinned", "copied", "production", "color", "policy")
)

// unknownKeys reports every key of mapping m that is not in known (A-IN-03):
// a misspelled `polcy:` or `Policy:` would otherwise be dropped by the YAML
// decoder and the user's rule would silently never apply.
func unknownKeys(m *yamlio.Node, known map[string]bool, add func(*yamlio.Node, string, ...any)) {
	for i := 0; i+1 < len(m.Content); i += 2 {
		if k := m.Content[i]; k.Kind != yamlio.ScalarNode || !known[k.Value] {
			add(k, "unknown key %q", k.Value)
		}
	}
}

// isNull reports whether n is an empty or null value.
func isNull(n *yamlio.Node) bool { return n.Kind == yamlio.ScalarNode && n.Tag == "!!null" }

// registryError is the first problem of checkRegistry as the error LoadRegistry
// and editRegistry return: `kube.yaml line N: message`.
func registryError(p registryProblem) error {
	if p.line > 0 {
		return fmt.Errorf("kube.yaml line %d: %s", p.line, p.msg)
	}
	return fmt.Errorf("kube.yaml: %s", p.msg)
}
