package kubeaddon

import (
	"fmt"
	"io"
	"os"
	"syscall"

	"my-workspace/internal/yamlio"
)

// KubeconfigMax caps the bytes read from one kubeconfig file.
const KubeconfigMax = 4 << 20

// Kubeconfig is the subset of a kubeconfig file the guard needs to resolve a
// target: the current context, each context's cluster and each cluster's
// server. It is read with the add-on's own minimal structs, not client-go (D-31,
// CLAUDE.md section 6); users and credentials are never decoded.
type Kubeconfig struct {
	CurrentContext string
	// Contexts maps a context name to its cluster name.
	Contexts map[string]string
	// Servers maps a cluster name to its server URL.
	Servers map[string]string
}

// rawKubeconfig is the YAML shape of the fields Kubeconfig keeps.
type rawKubeconfig struct {
	CurrentContext string `yaml:"current-context"`
	Contexts       []struct {
		Name    string `yaml:"name"`
		Context struct {
			Cluster string `yaml:"cluster"`
		} `yaml:"context"`
	} `yaml:"contexts"`
	Clusters []struct {
		Name    string `yaml:"name"`
		Cluster struct {
			Server string `yaml:"server"`
		} `yaml:"cluster"`
	} `yaml:"clusters"`
}

// ParseKubeconfig decodes the subset of a kubeconfig. When a name is defined
// twice the first definition wins, as kubectl merges. An empty file is an empty
// config.
func ParseKubeconfig(data []byte) (Kubeconfig, error) {
	var raw rawKubeconfig
	if err := yamlio.Unmarshal(data, &raw); err != nil {
		return Kubeconfig{}, err
	}
	k := Kubeconfig{CurrentContext: raw.CurrentContext, Contexts: map[string]string{}, Servers: map[string]string{}}
	for _, c := range raw.Contexts {
		if _, dup := k.Contexts[c.Name]; !dup {
			k.Contexts[c.Name] = c.Context.Cluster
		}
	}
	for _, c := range raw.Clusters {
		if _, dup := k.Servers[c.Name]; !dup {
			k.Servers[c.Name] = c.Cluster.Server
		}
	}
	return k, nil
}

// Server is the server URL of context ctx ("" when the context or its cluster
// is not defined).
func (k Kubeconfig) Server(ctx string) string {
	cl, ok := k.Contexts[ctx]
	if !ok {
		return ""
	}
	return k.Servers[cl]
}

// readKubeconfig reads one kubeconfig file, following symlinks as kubectl
// does, but only a regular file of at most KubeconfigMax bytes. O_NONBLOCK keeps
// the open of a FIFO from waiting for a writer; the regular-file check then
// refuses it.
func readKubeconfig(path string) ([]byte, error) {
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !fi.Mode().IsRegular() {
		return nil, fmt.Errorf("%s is not a regular file", path)
	}
	data, err := io.ReadAll(io.LimitReader(f, KubeconfigMax+1))
	if err != nil {
		return nil, err
	}
	if len(data) > KubeconfigMax {
		return nil, fmt.Errorf("%s is larger than %d bytes", path, KubeconfigMax)
	}
	return data, nil
}

// ServerOf follows context ctx to its cluster and returns the cluster's server.
// ok is false when the context is not defined or names a cluster the file does
// not define.
func (k Kubeconfig) ServerOf(ctx string) (server string, ok bool) {
	cl, ok := k.Contexts[ctx]
	if !ok {
		return "", false
	}
	server, ok = k.Servers[cl]
	return server, ok
}
