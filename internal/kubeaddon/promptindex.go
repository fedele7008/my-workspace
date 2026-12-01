package kubeaddon

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"my-workspace/internal/fsutil"
)

// The prompt index is the one file mw_kube_prompt reads on every prompt
// (D-27): `<state>/kube/prompt.tsv`, one line per registered cluster,
//
//	name<TAB>prod<TAB>color|-<TAB>global<TAB>path
//
// It is a picture of kube.yaml, state.json and ~/.kube/config, so whatever
// changes one of them rewrites it: every registry edit (App.editRegistry), a
// switch in either mode and `kube status`. Every writer takes the prompt lock
// and reads the files it pictures inside it, so the last writer always writes
// the current picture: a production flag can never be shown stale-low.
//
// When the index cannot be written it is removed, or emptied when even that
// fails, so the prompt shows the red [k8s:?] for any active cluster: the safe
// direction. The writer never leaves an old index behind after a failure.

// promptIndexPath is <stateDir>/kube/prompt.tsv.
func promptIndexPath(stateDir string) string { return filepath.Join(stateDir, promptIndex) }

// promptLockPath is the lock every index writer holds:
// <stateDir>/kube/prompt.lock. Lock order: global.lock, then prompt.lock,
// then the kube.yaml lock, then the state.json lock; nothing is locked while
// the index itself is written except prompt.lock.
func promptLockPath(stateDir string) string { return filepath.Join(stateDir, "kube", "prompt.lock") }

// promptIndexBytes is the index for reg, st and the ~/.kube/config under
// home: one newline-terminated line per cluster in registry order. prod is 1
// unless the cluster is explicitly not production, color is - when unset,
// global is 1 only for the cluster state.json names when ~/.kube/config is
// that cluster's file. An entry whose path or name holds a tab, CR or LF is
// skipped (the registry already refuses them), so a line can never split.
func promptIndexBytes(reg Registry, st State, home string) []byte {
	var b strings.Builder
	for _, c := range reg.Clusters {
		if strings.ContainsAny(c.Name, "\t\r\n") || strings.ContainsAny(c.Kubeconfig, "\t\r\n") || c.Name == "" || c.Kubeconfig == "" {
			continue
		}
		prod := "0"
		if c.IsProduction() {
			prod = "1"
		}
		color := c.Color
		if color == "" || strings.ContainsAny(color, "\t\r\n") {
			color = "-"
		}
		global := "0"
		if st.Global != "" && c.Name == st.Global && isGlobal(home, c) {
			global = "1"
		}
		b.WriteString(c.Name + "\t" + prod + "\t" + color + "\t" + global + "\t" + c.Kubeconfig + "\n")
	}
	return []byte(b.String())
}

// writePromptIndex writes the index for reg and st (promptIndexBytes) to
// <stateDir>/kube/prompt.tsv, mode 0600 and atomically, creating
// <stateDir>/kube 0700. On a write error the old index is dropped
// (dropPromptIndex) and the error returned. The caller holds the prompt lock.
func writePromptIndex(stateDir string, reg Registry, st State, home string) error {
	if stateDir == "" {
		return errors.New("MW_STATE_DIR is unset")
	}
	if err := fsutil.WriteFileAtomic(promptIndexPath(stateDir), promptIndexBytes(reg, st, home), 0o600); err != nil {
		dropPromptIndex(stateDir)
		return err
	}
	return nil
}

// dropPromptIndex removes the index so the prompt shows unknown; when the
// folder refuses the removal (it is read-only) the file is emptied in place
// instead, which reads as unknown too. Best effort: there is nothing more to
// try.
func dropPromptIndex(stateDir string) {
	p := promptIndexPath(stateDir)
	err := os.Remove(p)
	if err == nil || errors.Is(err, fs.ErrNotExist) {
		return
	}
	if fi, lerr := os.Lstat(p); lerr == nil && fi.Mode().IsRegular() {
		_ = os.Truncate(p, 0)
	}
}

// syncPromptIndex rewrites the index under the prompt lock from load (the
// registry; a broken one counts as empty, so every target reads unknown) and
// the state.json read inside the lock. When the lock cannot be taken the old
// index is dropped and the error returned.
func syncPromptIndex(stateDir, home string, load func() Registry) error {
	if stateDir == "" {
		return nil
	}
	err := fsutil.WithLock(promptLockPath(stateDir), func() error {
		st, _ := LoadState(stateDir)
		return writePromptIndex(stateDir, load(), st, home)
	})
	if err != nil {
		dropPromptIndex(stateDir)
	}
	return err
}

// refreshPromptIndex rewrites the index from kube.yaml, state.json and
// ~/.kube/config as they are now, so a deleted or stale index heals; kc (both
// modes) and `kube status` call it. Best effort: a failure is one warning
// naming `<kube> status`, never a failed command. Without MW_STATE_DIR there is
// no index to keep.
func (a *App) refreshPromptIndex() {
	err := syncPromptIndex(a.StateDir, a.Home, func() Registry {
		r, err := LoadRegistry(a.Ctx.AddonConfig)
		if err != nil {
			return Registry{}
		}
		return r
	})
	if err != nil {
		a.promptIndexWarning()
	}
}

// promptIndexWarning is the one warning of an index that could not be
// written.
func (a *App) promptIndexWarning() {
	a.errf("warning: prompt index not updated; run '%s status' to retry\n", a.name("kube"))
}
