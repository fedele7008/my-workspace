package kubeaddon

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/spf13/pflag"

	"my-workspace/internal/fsutil"
	"my-workspace/internal/matcher"
	"my-workspace/internal/yamlio"
	"my-workspace/pkg/addonsdk"
)

func init() {
	registerVerb(verb{name: "rm", run: (*App).rmCluster, spec: func() addonsdk.CommandSpec { var b bool; return rmSpec("kube", &b) }})
}

// rmSpec is the one definition of `kube rm`. yes receives --yes.
func rmSpec(name string, yes *bool) addonsdk.CommandSpec {
	fs := pflag.NewFlagSet(name, pflag.ContinueOnError)
	fs.BoolVar(yes, "yes", false, "delete a copied cluster's copy without asking")
	return addonsdk.CommandSpec{
		Sub:      "rm",
		Summary:  "unregister a cluster; a file you pointed at is never touched",
		Usage:    "rm <name> [--yes]",
		Examples: []string{"rm dev-us", "rm ops --yes"},
		Flags:    fs,
		MinArgs:  1,
		MaxArgs:  1,
	}
}

// rmCluster is `kube rm NAME [--yes]`.
func (a *App) rmCluster(args []string) int {
	var yes bool
	spec := rmSpec(a.name("kube"), &yes)
	args, code, done := spec.Parse(a.Ctx, "kube", args, a.Stdout, a.Stderr)
	if done {
		return code
	}
	return a.removeCluster(args[0], yes)
}

// errRmRefused is the sentinel of a removal the checks under the lock refused;
// the message is already printed.
var errRmRefused = errors.New("refused")

// removeCluster removes the cluster name from the registry (D-07, D-08).
//
//   - An unknown name exits 1 with an ls hint.
//   - The cluster ~/.kube/config points to is refused, with the way out, so
//     the link never dangles (D-08). Another entry over the same file is
//     removable when state.json names a different global entry that stays.
//   - A pointed-to entry is removed with no question; its file is never
//     touched.
//   - A copied entry asks `Remove NAME and delete its copy PATH? [y/N]` on the
//     terminal unless yes; no terminal and no yes refuses, and only y or yes
//     removes. After the entry is gone the copy is deleted, but only when its
//     cleaned path lies directly inside <config>/kube/ (T-05-30).
//   - A copy another entry still uses (the same file, D-17's second context)
//     is never deleted: only the entry goes, with no question, and the
//     message names the entry that keeps the file (B-WR-01). The global link
//     then keeps its file too (D-08).
//
// The check and the edit run under the global-switch lock, so a concurrent
// kc --global cannot point ~/.kube/config at the entry in between.
func (a *App) removeCluster(name string, yes bool) int {
	r, err := LoadRegistry(a.Ctx.AddonConfig)
	if err != nil {
		a.errf("%s\n", matcher.Sanitize(err.Error()))
		return 1
	}
	shown := matcher.Sanitize(name)
	c, ok := findCluster(r, name)
	if !ok {
		a.errf("rm: no cluster %q; see: %s ls\n", shown, a.name("kube"))
		return 1
	}
	if a.globalRefused(r, c) {
		return 1
	}
	copyShown := matcher.Sanitize(collapseHome(c.Kubeconfig, a.Home))
	keptFor := sharedWith(r, c)
	asked := false
	if c.Copied && keptFor == "" && !yes {
		asked = true
		ok, haveTTY := confirmFn(fmt.Sprintf("Remove %s and delete its copy %s? [y/N] ", shown, copyShown))
		if !haveTTY {
			a.errf("rm: no terminal to ask on; nothing removed\n")
			a.errf("rm: to remove it anyway: %s rm %s --yes\n", a.name("kube"), shown)
			return 1
		}
		if !ok {
			a.errf("rm: nothing removed\n")
			return 1
		}
	}
	err = a.withGlobalLock(func() error {
		// The registry and the link may have changed while the question was
		// open: look again under the lock.
		r, err := LoadRegistry(a.Ctx.AddonConfig)
		if err != nil {
			return err
		}
		now, ok := findCluster(r, name)
		if !ok {
			return fmt.Errorf("no cluster %q any more", shown)
		}
		if now.Copied != c.Copied || now.Kubeconfig != c.Kubeconfig {
			return fmt.Errorf("%s changed meanwhile; nothing removed", shown)
		}
		if a.globalRefused(r, now) {
			return errRmRefused
		}
		keptFor = sharedWith(r, now)
		if err := a.editRegistry(func(_ *Registry, root *yamlio.Node) error {
			if !dropClusterNode(root, name) {
				return fmt.Errorf("no cluster %q", shown)
			}
			return nil
		}); err != nil {
			return err
		}
		if a.StateDir != "" {
			if err := updateState(a.StateDir, func(s *State) bool {
				if s.Global != name {
					return false
				}
				s.Global = ""
				return true
			}); err != nil {
				a.errf("warning: cannot update state.json: %s\n", matcher.Sanitize(err.Error()))
			}
		}
		return nil
	})
	switch {
	case errors.Is(err, errRmRefused):
		return 1
	case err != nil:
		a.errf("rm: %s\n", matcher.Sanitize(err.Error()))
		return 1
	}
	switch {
	case !c.Copied:
		fmt.Fprintf(a.Stderr, "removed %s; its kubeconfig was not touched\n", shown)
		return 0
	case keptFor != "":
		fmt.Fprintf(a.Stderr, "removed %s\n", shown)
		a.errf("rm: its copy is kept: %s still uses it\n", matcher.Sanitize(keptFor))
		return 0
	case !asked && !yes:
		// Another entry used the copy when no question was asked, and has
		// gone since: a copy is never deleted without a yes.
		fmt.Fprintf(a.Stderr, "removed %s\n", shown)
		a.errf("rm: its copy %s is kept; delete it by hand\n", copyShown)
		return 0
	}
	return a.deleteCopy(c, shown, copyShown)
}

// sharedWith is the name of another entry of r whose kubeconfig is the same
// file as c's (by inode, or by cleaned path when c's file cannot be read), or
// "" when none is.
func sharedWith(r Registry, c Cluster) string {
	fi, err := os.Stat(c.Kubeconfig)
	for _, o := range r.Clusters {
		if o.Name == c.Name {
			continue
		}
		if filepath.Clean(o.Kubeconfig) == filepath.Clean(c.Kubeconfig) {
			return o.Name
		}
		if err != nil {
			continue
		}
		if ofi, oerr := os.Stat(o.Kubeconfig); oerr == nil && os.SameFile(fi, ofi) {
			return o.Name
		}
	}
	return ""
}

// deleteCopy deletes the copy of the removed entry c, but only a file directly
// inside <config>/kube/ (T-05-30); a copy path anywhere else stays.
func (a *App) deleteCopy(c Cluster, shown, copyShown string) int {
	dir := copiesDir(a.configDir())
	fi, derr := os.Lstat(dir)
	if !insideCopies(a.configDir(), c.Kubeconfig) || derr != nil || !fi.IsDir() {
		fmt.Fprintf(a.Stderr, "removed %s\n", shown)
		a.errf("rm: its copy %s is not inside %s,\n", copyShown, matcher.Sanitize(collapseHome(dir, a.Home)))
		a.errf("rm: so it was not deleted\n")
		return 0
	}
	switch err := os.Remove(c.Kubeconfig); {
	case err == nil:
		fmt.Fprintf(a.Stderr, "removed %s and deleted its copy %s\n", shown, copyShown)
	case errors.Is(err, fs.ErrNotExist):
		fmt.Fprintf(a.Stderr, "removed %s (its copy was already gone)\n", shown)
	default:
		fmt.Fprintf(a.Stderr, "removed %s\n", shown)
		a.errf("rm: cannot delete its copy: %s\n", matcher.Sanitize(err.Error()))
		return 1
	}
	return 0
}

// globalRefused prints the D-08 refusal and reports true when c is the
// cluster the ~/.kube/config symlink points to. When the link's file is shared
// by several entries, c is still removable if state.json names another entry
// over the same file as the global one: the link keeps a registered owner,
// and removeCluster keeps that file (sharedWith).
func (a *App) globalRefused(r Registry, c Cluster) bool {
	// Only a link can dangle: a real ~/.kube/config that is c's own file stays.
	if _, isLink, err := globalFile(a.Home); err != nil || !isLink || !isGlobal(a.Home, c) {
		return false
	}
	if st, err := LoadState(a.StateDir); err == nil && st.Global != "" && st.Global != c.Name {
		if g, ok := findCluster(r, st.Global); ok && isGlobal(a.Home, g) {
			return false
		}
	}
	shown := matcher.Sanitize(c.Name)
	if line := fmt.Sprintf("rm: %s is the global cluster (~/.kube/config points to it)", shown); fits(a.invoked() + ": " + line) {
		a.errf("%s\n", line)
	} else {
		a.errf("rm: %s is the global cluster\n", shown)
		a.errf("rm: (~/.kube/config points to it)\n")
	}
	a.errf("rm: run %s OTHER --global first, so the link never dangles\n", a.name("switch"))
	return true
}

// withGlobalLock runs fn under the global-switch lock; without a state dir
// (an add-on started by hand) there is no lock to share and fn runs as is.
func (a *App) withGlobalLock(fn func() error) error {
	if a.StateDir == "" {
		return fn()
	}
	return fsutil.WithLock(globalLockPath(a.StateDir), fn)
}

// findCluster is the entry called name.
func findCluster(r Registry, name string) (Cluster, bool) {
	for _, c := range r.Clusters {
		if c.Name == name {
			return c, true
		}
	}
	return Cluster{}, false
}

// dropClusterNode removes the entry called name from root's clusters and
// reports whether it was there.
func dropClusterNode(root *yamlio.Node, name string) bool {
	_, seq, idx := yamlio.MapLookup(root, "clusters")
	if idx < 0 || seq.Kind != yamlio.SequenceNode {
		return false
	}
	for i, item := range seq.Content {
		if _, n, j := yamlio.MapLookup(item, "name"); j >= 0 && n.Value == name {
			yamlio.SeqRemove(seq, i)
			return true
		}
	}
	return false
}
