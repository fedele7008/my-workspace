package kubeaddon

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// copiesDirName is the folder under the config dir that holds the kubeconfig
// copies the add-on owns (D-02 copy mode): <config>/kube/<name>.yaml. Plan 16
// carries exactly these files in the encrypted bundle.
const copiesDirName = "kube"

// copiesDir is <config>/kube for the config dir configDir.
func copiesDir(configDir string) string { return filepath.Join(configDir, copiesDirName) }

// configDir is the add-on's config dir: MW_CONFIG_DIR, else the folder that
// holds kube.yaml (the core always places it there).
func (a *App) configDir() string {
	if a.Ctx.ConfigDir != "" {
		return a.Ctx.ConfigDir
	}
	return filepath.Dir(a.Ctx.AddonConfig)
}

// copyPath is where the copy of cluster name lives.
func copyPath(configDir, name string) string {
	return filepath.Join(copiesDir(configDir), name+".yaml")
}

// errCopyExists is the sentinel of a destination that is already there and
// that the caller does not own.
var errCopyExists = errors.New("exists; not overwriting it")

// copyKubeconfig copies the kubeconfig src into <configDir>/kube/<name>.yaml
// and returns that path (D-02 copy mode). The source is read (a regular file,
// a symlink to one counts, at most KubeconfigMax bytes) and parsed before
// anything is written, so a file that is not a kubeconfig leaves no trace. The
// copy is written through a temp file in the same 0700 directory and gets mode
// 0600 before it gets its name. An existing destination is replaced only when
// replaceOwned is true (re-adding an owned copy of the same name); otherwise
// it is refused with "<path> exists; not overwriting it" (T-05-29).
func copyKubeconfig(src, configDir, name string, replaceOwned bool) (string, error) {
	data, err := readKubeconfig(src)
	if err != nil {
		return "", err
	}
	if _, err := ParseKubeconfig(data); err != nil {
		return "", fmt.Errorf("%s is not a kubeconfig: %w", src, err)
	}
	return writeCopy(data, configDir, name, replaceOwned)
}

// writeCopy writes data, already parsed as a kubeconfig by the caller, as the
// copy of name; see copyKubeconfig.
func writeCopy(data []byte, configDir, name string, replaceOwned bool) (string, error) {
	if !clusterNamePattern.MatchString(name) {
		return "", fmt.Errorf("invalid cluster name %q", name)
	}
	if configDir == "" || !filepath.IsAbs(configDir) {
		return "", errors.New("the config dir is not an absolute path")
	}
	dir := copiesDir(configDir)
	if err := privateDir(dir); err != nil {
		return "", err
	}
	dst := filepath.Join(dir, name+".yaml")
	fi, err := os.Lstat(dst)
	switch {
	case err == nil && !replaceOwned:
		return "", fmt.Errorf("%s %w", dst, errCopyExists)
	case err == nil && !fi.Mode().IsRegular():
		return "", fmt.Errorf("%s is not a regular file; not overwriting it", dst)
	case err != nil && !errors.Is(err, fs.ErrNotExist):
		return "", err
	}
	tmp, err := os.CreateTemp(dir, "."+name+".yaml.tmp-*")
	if err != nil {
		return "", err
	}
	tmpName := tmp.Name()
	done := false
	defer func() {
		if !done {
			_ = tmp.Close()
			_ = os.Remove(tmpName)
		}
	}()
	if err := tmp.Chmod(0o600); err != nil {
		return "", err
	}
	if _, err := tmp.Write(data); err != nil {
		return "", err
	}
	if err := tmp.Sync(); err != nil {
		return "", err
	}
	if err := tmp.Close(); err != nil {
		return "", err
	}
	if replaceOwned {
		if err := os.Rename(tmpName, dst); err != nil {
			return "", err
		}
	} else {
		// A hard link to the finished temp file creates the name only if
		// nothing took it since the check above: a file that appears in the
		// meantime is never replaced.
		// A filesystem without hard links falls back to a rename after one
		// more look.
		switch err := linkFn(tmpName, dst); {
		case errors.Is(err, fs.ErrExist):
			return "", fmt.Errorf("%s %w", dst, errCopyExists)
		case err == nil:
			_ = os.Remove(tmpName)
		default:
			if _, lerr := os.Lstat(dst); !errors.Is(lerr, fs.ErrNotExist) {
				return "", fmt.Errorf("%s %w", dst, errCopyExists)
			}
			if err := os.Rename(tmpName, dst); err != nil {
				return "", err
			}
		}
	}
	done = true
	syncDir(dir)
	return dst, nil
}

// privateDir makes dir (and its parents) when missing and makes sure it is a
// real directory, not a symlink, with mode 0700: the copies hold credentials.
func privateDir(dir string) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	fi, err := os.Lstat(dir)
	if err != nil {
		return err
	}
	if !fi.IsDir() {
		return fmt.Errorf("%s is not a directory", dir)
	}
	if fi.Mode().Perm() != 0o700 {
		return os.Chmod(dir, 0o700)
	}
	return nil
}

// insideCopies reports whether path is a file directly inside configDir's
// copies folder, by its cleaned text: the only place kube rm deletes from.
func insideCopies(configDir, path string) bool {
	if configDir == "" || !filepath.IsAbs(path) {
		return false
	}
	clean := filepath.Clean(path)
	return filepath.Dir(clean) == filepath.Clean(copiesDir(configDir)) &&
		!strings.HasPrefix(filepath.Base(clean), ".")
}

// kubeconfigExts are the extensions dropped from a file name to name the
// cluster an import registers for it.
var kubeconfigExts = []string{".yaml", ".yml", ".conf", ".config", ".kubeconfig"}

// deriveName is the cluster name kube import gives the file base: lowercased,
// minus one of kubeconfigExts. ok is false when the result is not a valid
// cluster name (T-05-31).
func deriveName(base string) (name string, ok bool) {
	name = strings.ToLower(base)
	for _, ext := range kubeconfigExts {
		if s, cut := strings.CutSuffix(name, ext); cut && s != "" {
			name = s
			break
		}
	}
	return name, clusterNamePattern.MatchString(name)
}
