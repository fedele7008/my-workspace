package kubeaddon

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"my-workspace/internal/fsutil"
	"my-workspace/internal/matcher"
	"my-workspace/internal/yamlio"
	"my-workspace/pkg/addonsdk"
	"my-workspace/pkg/protocol"
)

// registryFileID is the manifest id of kube.yaml, the file `my-workspace config
// edit kube` opens.
const registryFileID = "kube"

func init() {
	registerHook(func(m *protocol.Manifest, _ *addonsdk.Handlers) {
		m.Files = append(m.Files, protocol.ConfigFile{ID: registryFileID, Path: "kube.yaml", Summary: "kube clusters and policy"})
	})
}

// clusterColors are the per-cluster colors a user may set (D-16). Production
// is always shown red, whatever is set.
var clusterColors = []string{"red", "green", "yellow", "blue", "magenta", "cyan"}

// RegistryMax caps the bytes read from kube.yaml.
const RegistryMax = 1 << 20

// registrySchema is the kube.yaml schema this add-on reads and writes.
const registrySchema = 1

// clusterNamePattern is the charset of a cluster name: the name the user types
// to confirm a production command, so it must be typeable and unambiguous.
var clusterNamePattern = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,63}$`)

// Cluster is one registered cluster: a kubeconfig file and the context in it
// (D-17), labelled with a name. The name is a label over exactly that pair; the
// guard decides on the pair it resolves, never on the name.
type Cluster struct {
	Name       string `yaml:"name"`
	Kubeconfig string `yaml:"kubeconfig"`
	Context    string `yaml:"context"`
	Server     string `yaml:"server,omitempty"`
	Pinned     bool   `yaml:"pinned,omitempty"`
	Copied     bool   `yaml:"copied,omitempty"`
	// Production is the explicit flag. Absent (nil) means production (KUBE-01):
	// only an explicit production: false relaxes the guard.
	Production *bool             `yaml:"production,omitempty"`
	Color      string            `yaml:"color,omitempty"`
	Policy     map[string]string `yaml:"policy,omitempty"`
}

// IsProduction reports whether the guard treats the cluster as production: true
// unless the registry says production: false (KUBE-01).
func (c Cluster) IsProduction() bool { return c.Production == nil || *c.Production }

// Registry is kube.yaml: the schema, an optional global policy map (verb path to
// allow, warn, confirm or block, layered over the built-in defaults) and the
// clusters.
type Registry struct {
	Schema   int               `yaml:"schema"`
	Policy   map[string]string `yaml:"policy,omitempty"`
	Clusters []Cluster         `yaml:"clusters"`
}

// LoadRegistry reads kube.yaml at path. A missing file is an empty registry
// with no error: nothing is registered yet. A file that cannot be read, does not
// parse or breaks a rule (schema 1, valid unique names, absolute kubeconfig
// paths, known policy actions) is an error; the guard then treats every target
// as unknown, which is production.
func LoadRegistry(path string) (Registry, error) {
	data, err := fsutil.ReadResolved(path, RegistryMax)
	if errors.Is(err, os.ErrNotExist) {
		return Registry{Schema: registrySchema}, nil
	}
	if err != nil {
		return Registry{}, fmt.Errorf("kube.yaml: %w", err)
	}
	return parseRegistry(data)
}

func parseRegistry(data []byte) (Registry, error) {
	var r Registry
	if err := yamlio.Unmarshal(data, &r); err != nil {
		return Registry{}, fmt.Errorf("kube.yaml: %w", err)
	}
	if r.Schema != registrySchema {
		return Registry{}, fmt.Errorf("kube.yaml: schema %d is not supported (want %d)", r.Schema, registrySchema)
	}
	if err := checkPolicy(r.Policy); err != nil {
		return Registry{}, fmt.Errorf("kube.yaml: policy: %w", err)
	}
	seen := map[string]bool{}
	for i, c := range r.Clusters {
		if !clusterNamePattern.MatchString(c.Name) {
			return Registry{}, fmt.Errorf("kube.yaml: clusters[%d]: name %q must match %s", i, c.Name, clusterNamePattern)
		}
		if seen[c.Name] {
			return Registry{}, fmt.Errorf("kube.yaml: clusters[%d]: name %q is listed twice", i, c.Name)
		}
		seen[c.Name] = true
		if !filepath.IsAbs(c.Kubeconfig) {
			return Registry{}, fmt.Errorf("kube.yaml: cluster %s: kubeconfig must be an absolute path", c.Name)
		}
		// Path and context reach directives, the prompt index and messages: a
		// control character (tab and newline included) has no place in either.
		if hasControl(c.Kubeconfig) {
			return Registry{}, fmt.Errorf("kube.yaml: cluster %s: kubeconfig contains a control character", c.Name)
		}
		if c.Context == "" || hasControl(c.Context) {
			return Registry{}, fmt.Errorf("kube.yaml: cluster %s: context must be set, without control characters", c.Name)
		}
		if c.Color != "" && !slices.Contains(clusterColors, c.Color) {
			return Registry{}, fmt.Errorf("kube.yaml: cluster %s: color %q must be one of %s", c.Name, c.Color, strings.Join(clusterColors, ", "))
		}
		if err := checkPolicy(c.Policy); err != nil {
			return Registry{}, fmt.Errorf("kube.yaml: cluster %s: policy: %w", c.Name, err)
		}
	}
	return r, nil
}

// checkPolicy refuses a policy map with an action that is not allow, warn,
// confirm or block.
func checkPolicy(p map[string]string) error {
	for verb, act := range p {
		if _, ok := parseAction(act); !ok {
			return fmt.Errorf("%q: action %q must be allow, warn, confirm or block", verb, act)
		}
	}
	return nil
}

// hasControl reports whether s holds a character matcher.Sanitize would strip
// (C0 and C1 controls, DEL, bidirectional controls) or invalid UTF-8.
func hasControl(s string) bool { return matcher.Sanitize(s) != s }

// editRegistryFile is the file half of App.editRegistry, the only writer of
// kube.yaml; call it only through that method, which keeps the prompt index
// in step. Inside the file lock it reads
// the current file (a missing, empty or comment-only file starts as `schema:
// 1`), decodes and checks it, and hands fn the decoded registry (for lookups)
// and the root mapping node (to edit). The edited tree is encoded with its
// comments, checked again by the same rules LoadRegistry applies, and written
// with mode 0600. A file that already breaks a rule is never rewritten (fn is
// not called), and an edit whose result breaks one (a second entry with the
// same name, a bad path, context or color) leaves the file as it was.
func editRegistryFile(path string, fn func(r *Registry, root *yamlio.Node) error) error {
	return fsutil.UpdatePrivateFile(path, RegistryMax, func(old []byte) ([]byte, error) {
		doc, fresh, err := registryDoc(old)
		if err != nil {
			return nil, err
		}
		root := doc.Content[0]
		if root.Kind != yamlio.MappingNode {
			return nil, errors.New("kube.yaml: the top level must be a mapping with schema and clusters")
		}
		r := Registry{Schema: registrySchema}
		if !fresh {
			if r, err = parseRegistry(old); err != nil {
				return nil, err
			}
		}
		if err := fn(&r, root); err != nil {
			return nil, err
		}
		out, err := yamlio.Encode(doc)
		if err != nil {
			return nil, err
		}
		if _, err := parseRegistry(out); err != nil {
			return nil, err
		}
		return out, nil
	})
}

// editRegistry is the only way the add-on changes kube.yaml (editRegistryFile
// has the rules) and keeps the prompt index in step with it (D-27): under the
// prompt lock it edits the file, reads the result back and rewrites
// <state>/kube/prompt.tsv from it, so no other writer of either file can come
// in between and the next prompt already shows the change. An index that
// cannot be written is dropped (the prompt shows unknown, the safe direction)
// and costs one warning, never the edit: `kube prod on` must work even with a
// broken state dir. When the prompt lock cannot be taken the edit still runs,
// with the old index dropped first. fn runs at most once.
func (a *App) editRegistry(fn func(r *Registry, root *yamlio.Node) error) error {
	path := a.Ctx.AddonConfig
	if a.StateDir == "" {
		return editRegistryFile(path, fn)
	}
	ran := false
	var editErr error
	idxErr := fsutil.WithLock(promptLockPath(a.StateDir), func() error {
		ran = true
		if editErr = editRegistryFile(path, fn); editErr != nil {
			return nil
		}
		reg, err := LoadRegistry(path)
		if err != nil {
			reg = Registry{}
		}
		st, _ := LoadState(a.StateDir)
		return writePromptIndex(a.StateDir, reg, st, a.Home)
	})
	if !ran {
		dropPromptIndex(a.StateDir)
		editErr = editRegistryFile(path, fn)
	}
	if editErr == nil && idxErr != nil {
		a.promptIndexWarning()
	}
	return editErr
}

// registryDoc parses kube.yaml into its document node. An empty, null or
// comment-only file becomes `schema: 1`, carrying the comments as its head
// comment, and fresh is true.
func registryDoc(data []byte) (doc *yamlio.Node, fresh bool, err error) {
	n, err := yamlio.UnmarshalNode(data)
	if err != nil {
		return nil, false, fmt.Errorf("kube.yaml: %w", err)
	}
	if n.Kind != 0 && len(n.Content) > 0 && (n.Content[0].Kind != yamlio.ScalarNode || n.Content[0].Tag != "!!null") {
		return n, false, nil
	}
	var comments []string
	for _, line := range strings.Split(string(data), "\n") {
		if line = strings.TrimSpace(line); strings.HasPrefix(line, "#") {
			comments = append(comments, line)
		}
	}
	root := yamlio.NewMapping()
	root.Content = append(root.Content, yamlio.NewScalar("schema"), &yamlio.Node{Kind: yamlio.ScalarNode, Tag: "!!int", Value: "1"})
	doc = yamlio.NewDocument(root)
	doc.HeadComment = strings.Join(comments, "\n")
	return doc, true, nil
}

// clusterSeq returns the clusters sequence of root, creating it (block style)
// when it is missing or null.
func clusterSeq(root *yamlio.Node) *yamlio.Node {
	_, v, idx := yamlio.MapLookup(root, "clusters")
	if idx >= 0 && v.Kind == yamlio.SequenceNode {
		v.Style &^= yamlio.FlowStyle
		return v
	}
	seq := &yamlio.Node{Kind: yamlio.SequenceNode, Tag: "!!seq"}
	if idx >= 0 {
		root.Content[idx+1] = seq
	} else {
		root.Content = append(root.Content, yamlio.NewScalar("clusters"), seq)
	}
	return seq
}

// clusterNode is the mapping node of the cluster called name, or nil.
func clusterNode(root *yamlio.Node, name string) *yamlio.Node {
	_, v, idx := yamlio.MapLookup(root, "clusters")
	if idx < 0 || v.Kind != yamlio.SequenceNode {
		return nil
	}
	for _, item := range v.Content {
		if _, n, i := yamlio.MapLookup(item, "name"); i >= 0 && n.Value == name {
			return item
		}
	}
	return nil
}

// appendCluster appends c as a new entry: name, kubeconfig, context, pinned
// (only when true) and server (only when known). It never writes a production
// key, so the new entry is production (KUBE-01).
func appendCluster(root *yamlio.Node, c Cluster) {
	item := yamlio.NewMapping("name", c.Name)
	setTarget(item, c)
	yamlio.SeqAppend(clusterSeq(root), item)
}

// setTarget writes the target of c (kubeconfig, context, pinned, server,
// copied) into the entry node m, keeping its other keys and their comments.
func setTarget(m *yamlio.Node, c Cluster) {
	yamlio.MapSetScalar(m, "kubeconfig", c.Kubeconfig)
	yamlio.MapSetScalar(m, "context", c.Context)
	if c.Pinned {
		yamlio.MapSetTagged(m, "pinned", "true", "!!bool")
	} else {
		yamlio.MapDelete(m, "pinned")
	}
	if c.Copied {
		yamlio.MapSetTagged(m, "copied", "true", "!!bool")
	} else {
		yamlio.MapDelete(m, "copied")
	}
	if c.Server != "" {
		yamlio.MapSetScalar(m, "server", c.Server)
	} else {
		yamlio.MapDelete(m, "server")
	}
}

// setProduction writes production: true or false into the entry node m.
func setProduction(m *yamlio.Node, on bool) {
	v := "false"
	if on {
		v = "true"
	}
	yamlio.MapSetTagged(m, "production", v, "!!bool")
}
