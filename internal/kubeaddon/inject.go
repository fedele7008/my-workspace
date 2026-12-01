package kubeaddon

import (
	"os"
	"path/filepath"
	"strings"
)

// localOnlyVerbs are the top-level verbs that never talk to a cluster: they
// edit or show local kubeconfig and kuberc files, list plugins or print text.
// A pinned context means nothing to them, so it is never added (D-23).
var localOnlyVerbs = setOf("config", "kuberc", "plugin", "completion", "help", "options", "kustomize")

// contextToInject is the context the kubectl wrapper adds for the terminal's
// pinned cluster (D-23, amends D-17), and whether to add one at all. The
// cluster is the registry entry named by MW_KUBE_CLUSTER when $KUBECONFIG is
// exactly one file and that entry's kubeconfig is the same file (os.SameFile),
// or, with $KUBECONFIG empty, the entry state.json records as global when
// ~/.kube/config is its file (isGlobal). Only a pinned entry counts.
//
// Nothing is added when the user picked the target (--context, --kubeconfig,
// --server/--cluster, or a target flag the scan cannot read for sure), for a
// verb the scan cannot vouch for (a plugin, a kuberc alias, an unknown flag or
// -- before the verb), for help, Tab completion and --dry-run=client|server
// (alwaysReadOnly: they run before any file is read), and for local
// kubeconfig edits and other verbs that never talk to a cluster.
//
// The env var and state only choose the context: the guard rescans and
// resolves the argv with the flag added and decides production from that
// target, so a stale or forged MW_KUBE_CLUSTER can never relax the guard.
func contextToInject(reg Registry, s ScanResult, class Class, getenv func(string) string, home string, st State) (string, bool) {
	switch {
	case s.Context != "", s.Kubeconfig != "", s.Retarget, s.Ambiguous:
		return "", false
	case s.Verb == nil, s.UnknownPre, s.NoVerb, s.Help, s.Complete, alwaysReadOnly(s):
		return "", false
	case class != ReadOnly && class != Allowed && class != Write:
		// LocalEdit and Unknown (a group word the scan cannot vouch for).
		return "", false
	case localOnlyVerbs[s.Verb[0]]:
		return "", false
	}
	return activePinned(reg, getenv, home, st)
}

// activePinned is the context of the active cluster when it is pinned: the
// entry named by MW_KUBE_CLUSTER over the one-file $KUBECONFIG, or, with
// $KUBECONFIG empty, the entry state.json records as global while
// ~/.kube/config is its file (contextToInject's rule).
func activePinned(reg Registry, getenv func(string) string, home string, st State) (string, bool) {
	var c Cluster
	var ok bool
	if env := getenv("KUBECONFIG"); env != "" {
		var files []string
		for _, p := range filepath.SplitList(env) {
			if p != "" {
				files = append(files, p)
			}
		}
		if len(files) != 1 {
			return "", false
		}
		c, ok = findCluster(reg, getenv(envCluster))
		if !ok || !sameFile(files[0], c.Kubeconfig) {
			return "", false
		}
	} else {
		if home == "" {
			return "", false
		}
		c, ok = findCluster(reg, st.Global)
		if !ok || !isGlobal(home, c) {
			return "", false
		}
	}
	if !c.Pinned || c.Context == "" {
		return "", false
	}
	return c.Context, true
}

// sameFile reports whether a and b are the same existing file (by inode,
// through symlinks).
func sameFile(a, b string) bool {
	fa, err := os.Stat(a)
	if err != nil {
		return false
	}
	fb, err := os.Stat(b)
	return err == nil && os.SameFile(fa, fb)
}

// injectContext returns args with --context=<ctx> added in front, unless a
// --context flag is already there before the first --, when args come back
// unchanged (never twice). The front is the one place kubectl always reads as
// a global flag: nothing before it can take it as a value (`-n -- delete`
// keeps -n's value), and it stays before the first -- (`exec pod -- cmd`).
// The input slice is never modified.
func injectContext(args []string, ctx string) []string {
	for _, a := range args {
		if a == "--" {
			break
		}
		if a == "--context" || strings.HasPrefix(a, "--context=") {
			return args
		}
	}
	return append([]string{"--context=" + ctx}, args...)
}
