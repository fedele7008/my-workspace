package kubeaddon

import (
	"errors"
	"os"
	"path/filepath"
)

// Target is the effective target kubectl would use for one call, worked out
// the way kubectl v1.37.3 does (KUBE-04, RESEARCH Pattern 2) from the scanned
// flags, $KUBECONFIG and the kubeconfig files, without running kubectl. It
// says what it can show (the file, context and server) and every reason the
// registry cannot vouch for it.
type Target struct {
	// Files is the kubeconfig file list: the --kubeconfig path, the non-empty
	// $KUBECONFIG entries, or $HOME/.kube/config.
	Files []string
	// File is the one file when the list has exactly one entry ("" otherwise).
	File string
	// Context is the context kubectl would use ("" when none can be named,
	// also when a kuberc may pick another one);
	// Server is that context's server from the merged files ("" when unknown or
	// when a flag replaces it).
	Context, Server string
	// Multi: the list has more than one entry, so the merge picks values from
	// several files and the registry cannot vouch for the result.
	Multi bool
	// Retarget: --server/-s/--cluster, or a kuberc that may set one of the
	// target options (kubercRetargets), may send kubectl elsewhere than the
	// context says.
	Retarget bool
	// Unresolvable: kubectl would not reach the context's server: no file
	// exists, no context is set or the context is not defined, HOME is unset,
	// or the scan cannot say which value kubectl takes.
	Unresolvable bool
	// Problem: a file that exists cannot be read or does not parse (kubectl
	// refuses to run then), or a kuberc that cannot be read.
	Problem string
	// why is the one reason shown to the user, the most serious one first.
	why string
}

// Why is the reason the target is not a registered one, for a message line
// ("" when nothing is wrong with it; then only the registry can say whether
// it is known).
func (t Target) Why() string { return t.why }

// Resolve works out the target kubectl would use (KUBE-04):
//
//  1. the file list: a non-empty --kubeconfig is exactly one path, never split
//     and never merged; else a non-empty $KUBECONFIG split by the list
//     separator with empty and repeated entries dropped; else
//     $HOME/.kube/config;
//  2. each file in order: a missing one is skipped as kubectl does, one that
//     cannot be read or parsed sets Problem; names merge first-wins and the
//     first file that sets current-context gives it;
//  3. the context: a non-empty --context, else the merged current-context;
//     the server is that context's cluster's server;
//  4. --server/-s/--cluster, or a kuberc that may set a target option or
//     cannot be read (kubercRetargets), retargets.
//
// It reads files only and never runs kubectl (no recursion, no exec-credential
// plugins). The registry match is Registry.Match's job.
func Resolve(s ScanResult, getenv func(string) string, home string) Target {
	var t Target
	unresolved := ""
	fail := func(why string) {
		if !t.Unresolvable {
			t.Unresolvable, unresolved = true, why
		}
	}
	explicit := s.Kubeconfig != ""
	switch {
	case explicit:
		t.Files = []string{s.Kubeconfig}
	case getenv("KUBECONFIG") != "":
		// kubectl drops repeated entries (exact strings, first kept), so
		// KUBECONFIG=a:a is one file (A-IN-06).
		seen := map[string]bool{}
		for _, p := range filepath.SplitList(getenv("KUBECONFIG")) {
			if p != "" && !seen[p] {
				seen[p] = true
				t.Files = append(t.Files, p)
			}
		}
		if len(t.Files) == 0 {
			// kubectl takes the list as given: nothing to load, so it talks to
			// localhost:8080, never to ~/.kube/config.
			fail("KUBECONFIG names no file")
		}
	case home == "":
		fail("HOME is not set, so there is no kubeconfig")
	default:
		t.Files = []string{filepath.Join(home, ".kube", "config")}
	}
	switch len(t.Files) {
	case 0:
	case 1:
		t.File = t.Files[0]
	default:
		t.Multi = true
	}

	merged := Kubeconfig{Contexts: map[string]string{}, Servers: map[string]string{}}
	loaded := 0
	for _, f := range t.Files {
		data, err := readKubeconfig(f)
		if errors.Is(err, os.ErrNotExist) {
			// --kubeconfig=missing stops kubectl before any request;
			// KUBECONFIG=missing runs against localhost:8080 (Pitfall 7).
			// Both have no target to show.
			continue
		}
		if err == nil {
			var k Kubeconfig
			if k, err = ParseKubeconfig(data); err == nil {
				loaded++
				mergeKubeconfig(&merged, k)
				continue
			}
		}
		if t.Problem == "" {
			t.Problem = "a kubeconfig cannot be read or does not parse"
		}
	}
	if loaded == 0 && t.Problem == "" && len(t.Files) > 0 {
		fail("no kubeconfig file exists")
	}

	if s.Ambiguous {
		// A target flag may be another flag's value: whichever reading kubectl
		// takes, no context name can be vouched for, so none is shown.
		t.Unresolvable, unresolved = true, "a target flag may be the value of another flag"
	} else {
		t.Context = s.Context
		if t.Context == "" {
			t.Context = merged.CurrentContext
		}
		switch server, ok := merged.ServerOf(t.Context); {
		case t.Context == "":
			fail("no current context is set")
		case !ok || server == "":
			fail("the context is not defined in the kubeconfig")
		default:
			t.Server = server
		}
	}
	// A kuberc default may pick another context, cluster, user or server for
	// the command (D-29); one that cannot be read may hide such a default.
	kubercWhy, kubercProblem := kubercTarget(s, getenv, home)
	kubercMoves := kubercWhy != "" || kubercProblem != ""
	if s.Retarget || kubercMoves {
		// The server kubectl contacts is no longer the context's.
		t.Retarget = true
		t.Server = ""
	}
	if kubercProblem != "" && t.Problem == "" {
		t.Problem = kubercProblem
	}

	switch {
	case t.Unresolvable && t.Problem != "" && t.Context == "":
		t.why = t.Problem
	case t.Unresolvable:
		t.why = unresolved
	case s.Retarget:
		t.why = "--server or --cluster is given"
	case kubercProblem != "":
		t.why = kubercProblem
	case kubercWhy != "":
		t.why = kubercWhy
	case t.Problem != "":
		t.why = t.Problem
	case t.Multi:
		t.why = "KUBECONFIG lists several files"
	}
	if kubercMoves {
		// A-WR-07: kubectl may use the context (or server, or file) the
		// kuberc picks, which is never read, so no context name can be
		// vouched for: there is nothing to confirm, and the guard blocks.
		t.Context = ""
	}
	return t
}

// mergeKubeconfig merges k into m the way kubectl merges a file list: the
// first file that sets current-context gives it, and the first definition of a
// context or cluster name wins.
func mergeKubeconfig(m *Kubeconfig, k Kubeconfig) {
	if m.CurrentContext == "" {
		m.CurrentContext = k.CurrentContext
	}
	for name, cl := range k.Contexts {
		if _, dup := m.Contexts[name]; !dup {
			m.Contexts[name] = cl
		}
	}
	for name, srv := range k.Servers {
		if _, dup := m.Servers[name]; !dup {
			m.Servers[name] = srv
		}
	}
}

// driftWhy is the reason a non-production entry no longer vouches for its
// pair: the context reaches another server than kube add recorded (or none
// was recorded).
const driftWhy = "the context's server is not the one kube add recorded"

// Match is MatchReason without the reason.
func (r Registry) Match(t Target) (Cluster, bool) {
	c, ok, _ := r.MatchReason(t)
	return c, ok
}

// MatchReason is the registered cluster the target is, if any (KUBE-04,
// D-17, D-22, A-CR-05, A-WR-02): an entry whose kubeconfig the single
// resolved file os.SameFile's (so a symlink to it counts) and whose context
// equals the resolved one. A multi-file, retargeted, unresolvable or problem
// target never matches: it is unknown, which is production.
//
// When several entries name that pair, a production one wins, in any list
// order: one quiet label never relaxes the guard for another. A production
// entry matches whatever server the context now reaches (it is guarded
// either way and keeps its own policy). An entry that is not production
// relaxes the guard, so it vouches only while the context still reaches the
// server kube add recorded: a changed server (one unguarded `kubectl config
// set-cluster` away) or no recorded server makes the target unknown, and why
// says so (when no pair matches at all, why is "").
func (r Registry) MatchReason(t Target) (c Cluster, ok bool, why string) {
	if t.Multi || t.Retarget || t.Unresolvable || t.Problem != "" || t.File == "" || t.Context == "" {
		return Cluster{}, false, ""
	}
	fi, err := os.Stat(t.File)
	if err != nil {
		return Cluster{}, false, ""
	}
	var pair []Cluster
	for _, c := range r.Clusters {
		if c.Context != t.Context {
			continue
		}
		if st, err := os.Stat(c.Kubeconfig); err == nil && os.SameFile(fi, st) {
			pair = append(pair, c)
		}
	}
	for _, c := range pair {
		if c.IsProduction() {
			return c, true, ""
		}
	}
	for _, c := range pair {
		if c.Server == "" || c.Server != t.Server {
			return Cluster{}, false, driftWhy
		}
	}
	if len(pair) == 0 {
		return Cluster{}, false, ""
	}
	return pair[0], true, ""
}
