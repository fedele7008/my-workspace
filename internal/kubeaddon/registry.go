package kubeaddon

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"

	"my-workspace/internal/fsutil"
	"my-workspace/internal/yamlio"
)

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
