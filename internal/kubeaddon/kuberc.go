package kubeaddon

import (
	"errors"
	"os"
	"path/filepath"
	"strings"

	"my-workspace/internal/fsutil"
	"my-workspace/internal/yamlio"
)

// KubercMax caps the bytes read from a kuberc file.
const KubercMax = 1 << 20

// kubercTargetOptions are the kuberc default option names that can send
// kubectl to another cluster than the one the guard resolved (RESEARCH
// Pitfall 2, reproduced on v1.37.3 for context).
var kubercTargetOptions = map[string]bool{
	"context": true, "cluster": true, "user": true, "server": true, "s": true, "kubeconfig": true,
}

// rawKuberc is the part of a kuberc (kubectl preferences, beta since 1.34) the
// guard reads: the option names of each defaults entry. Aliases add verbs the
// scan does not know, which the guard already confirms (D-11), so they are not
// decoded; nor is any default value.
type rawKuberc struct {
	Defaults []struct {
		Options []struct {
			Name string `yaml:"name"`
		} `yaml:"options"`
	} `yaml:"defaults"`
}

// kubercPath is the kuberc kubectl would read: a non-empty --kuberc, else a
// non-empty $KUBERC unless it is "off", else $HOME/.kube/kuberc. "" means none
// (KUBERC=off, or no HOME to look in).
func kubercPath(s ScanResult, getenv func(string) string, home string) string {
	if s.Kuberc != "" {
		return s.Kuberc
	}
	switch env := getenv("KUBERC"); {
	case env == "off":
		return ""
	case env != "":
		return env
	case home == "":
		return ""
	}
	return filepath.Join(home, ".kube", "kuberc")
}

// kubercRetargets reports whether the kuberc in play may change the target
// kubectl uses (D-29, T-05-27): a defaults entry with an option named context,
// cluster, user, server, s or kubeconfig. A missing file is no kuberc. A file
// that cannot be read (not a regular file of the user's, too large) or does not
// parse may hide such a default, so it retargets too, with problem saying why.
// It only reads: the guard never sets or changes KUBERC for the kubectl it
// runs (non-invasive), so the user's own preferences keep applying.
func kubercRetargets(s ScanResult, getenv func(string) string, home string) (retarget bool, problem string) {
	path := kubercPath(s, getenv, home)
	if path == "" {
		return false, ""
	}
	data, err := fsutil.ReadResolved(path, KubercMax)
	if errors.Is(err, os.ErrNotExist) {
		return false, ""
	}
	if err != nil {
		return true, "the kuberc cannot be read"
	}
	var k rawKuberc
	if err := yamlio.Unmarshal(data, &k); err != nil {
		return true, "the kuberc does not parse"
	}
	for _, d := range k.Defaults {
		for _, o := range d.Options {
			if kubercTargetOptions[strings.TrimLeft(o.Name, "-")] {
				return true, ""
			}
		}
	}
	return false, ""
}
