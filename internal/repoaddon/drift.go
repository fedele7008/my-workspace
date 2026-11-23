package repoaddon

import (
	"context"
	"fmt"
	"strings"
	"time"

	"my-workspace/pkg/protocol"
)

// Git drift (FB-15, D-15..D-19, D-04): `my-workspace doctor` notices when a
// checkout no longer matches its profile. The decision is a pure function over
// gathered facts (driftChecks), so every case is table-tested without git; the
// facts come from three read-only plumbing calls (gatherFacts).

// Limits that keep the checks inside the core's 2 s add-on timeout (T-03.1-16).
// They are variables so tests can shorten them.
var (
	// doctorGitTimeout bounds each git call.
	doctorGitTimeout = time.Second
	// doctorDeadline is how long the add-on waits for all checkouts together.
	doctorDeadline = 1500 * time.Millisecond
)

// doctorWorkers is how many checkouts are looked at at the same time.
const doctorWorkers = 8

// gitFacts is what the three plumbing calls reported about one checkout.
type gitFacts struct {
	// Remotes maps remote name to URL; RemoteOrder is the order git printed them.
	Remotes     map[string]string
	RemoteOrder []string
	// Head is the branch HEAD is on ("" when detached); Detached is true when
	// HEAD names no branch.
	Head     string
	Detached bool
	// Refs holds the full names of the wanted refs that exist, for example
	// refs/remotes/origin/release/7.2 or refs/tags/v7.2.1.
	Refs map[string]bool
	// Err is set when a call failed, timed out or answered unexpectedly.
	Err error
}

// factsFn gathers the facts of one checkout; tests replace it so no host test
// runs git.
var factsFn = gatherFacts

// matchingRemote is the name of the checkout's first remote whose normalised URL
// equals the profile's (D-16).
func matchingRemote(p Profile, f gitFacts) (string, bool) {
	want := NormalizeRemote(p.Remote)
	for _, name := range f.RemoteOrder {
		if NormalizeRemote(f.Remotes[name]) == want {
			return name, true
		}
	}
	return "", false
}

// profileRemoteName is the remote that stands for the profile's: the matching
// one, else "origin" (profiles do not store a remote name).
func profileRemoteName(p Profile, f gitFacts) string {
	if p.Remote != "" {
		if name, ok := matchingRemote(p, f); ok {
			return name
		}
	}
	return "origin"
}

// checkoutRemoteURL is the URL shown for "the checkout's remote": origin's, else
// the first remote's. f must have at least one remote.
func checkoutRemoteURL(f gitFacts) string {
	if u, ok := f.Remotes["origin"]; ok {
		return u
	}
	return f.Remotes[f.RemoteOrder[0]]
}

// checksRef reports whether the profile names a branch or a tag whose presence
// can be checked. A commit profile, or one with no ref, has nothing to look up.
func checksRef(p Profile) bool {
	return p.Ref != "" && (p.RefType == "branch" || p.RefType == "tag")
}

// gatherFacts runs the read-only plumbing in the checkout at dir. Only
// `config --get-regexp`, `symbolic-ref -q` and `for-each-ref` run: none reads the
// index or the working tree, so a repository-controlled core.fsmonitor, filter or
// hook cannot start (the T-02-31 argument, T-03.1-14). Each call gets
// doctorGitTimeout, and never more than what is left of ctx.
func gatherFacts(ctx context.Context, dir string, p Profile) gitFacts {
	f := gitFacts{Remotes: map[string]string{}, Refs: map[string]bool{}}
	run := func(args ...string) (gitResult, error) {
		cctx, cancel := context.WithTimeout(ctx, doctorGitTimeout)
		defer cancel()
		return runGitCtx(cctx, dir, args...)
	}

	// Exit 1: no remote at all.
	res, err := run("config", "--get-regexp", `^remote\..*\.url$`)
	if err != nil {
		f.Err = err
		return f
	}
	switch res.code {
	case 0:
		f.Remotes, f.RemoteOrder = parseRemoteURLs(res.out)
	case 1:
	default:
		f.Err = res.failure("config")
		return f
	}

	// -q: a detached HEAD is exit 1 without a message.
	res, err = run("symbolic-ref", "-q", "HEAD")
	if err != nil {
		f.Err = err
		return f
	}
	switch res.code {
	case 0:
		f.Head = strings.TrimPrefix(res.out, "refs/heads/")
	case 1:
		f.Detached = true
	default:
		f.Err = res.failure("symbolic-ref")
		return f
	}

	if p.Remote == "" {
		return f
	}
	r := profileRemoteName(p, f)
	var patterns []string
	if checksRef(p) {
		patterns = append(patterns, "refs/remotes/"+r+"/"+p.Ref, "refs/tags/"+p.Ref, "refs/heads/"+p.Ref)
	}
	if f.Head != "" {
		patterns = append(patterns, "refs/remotes/"+r+"/"+f.Head)
	}
	if len(patterns) == 0 {
		// for-each-ref without a pattern lists every ref.
		return f
	}
	// Every pattern starts with refs/, so none can be taken for an option and no
	// `--` is needed.
	res, err = run(append([]string{"for-each-ref", "--format=%(refname)"}, patterns...)...)
	if err != nil {
		f.Err = err
		return f
	}
	if res.code != 0 {
		f.Err = res.failure("for-each-ref")
		return f
	}
	// A pattern also matches refs below it (refs/tags/v1 matches refs/tags/v1/x);
	// only the exact full names count.
	for _, name := range strings.Split(res.out, "\n") {
		if name != "" {
			f.Refs[name] = true
		}
	}
	return f
}

// parseRemoteURLs reads the output of `git config --get-regexp ^remote\..*\.url$`:
// lines `remote.<name>.url <url>`. The name is what lies between the prefix and the
// suffix, so a dotted remote name works; the first url of a remote wins.
func parseRemoteURLs(out string) (map[string]string, []string) {
	remotes := map[string]string{}
	var order []string
	for _, line := range strings.Split(out, "\n") {
		key, url, _ := strings.Cut(line, " ")
		name, ok := strings.CutPrefix(key, "remote.")
		if !ok {
			continue
		}
		name, ok = strings.CutSuffix(name, ".url")
		if !ok || name == "" {
			continue
		}
		if _, dup := remotes[name]; dup {
			continue
		}
		remotes[name] = url
		order = append(order, name)
	}
	return remotes, order
}

// driftChecks is the decision: what doctor says about one checkout that exists,
// given its profile and facts. It never changes anything and never answers
// anything worse than a warning (D-18): drift alone exits 1, never 3. Every URL
// goes through RedactURL (T-03.1-15). Order: a failed gather (and nothing else),
// then the remote, then the ref and its type, then where HEAD is.
func driftChecks(p Profile, home string, f gitFacts) []protocol.DoctorCheck {
	name := p.Name()
	path := CollapseHome(p.Path(home), home)
	var out []protocol.DoctorCheck
	warn := func(msg, fix string) {
		out = append(out, protocol.DoctorCheck{Status: "warn", Message: name + ": " + msg, Fix: fix})
	}
	info := func(msg string) {
		out = append(out, protocol.DoctorCheck{Status: "ok", Message: name + ": " + msg})
	}

	if f.Err != nil {
		warn("git checks failed: "+f.Err.Error(), "check the checkout with: git -C "+path+" status")
		return out
	}

	switch {
	case p.Remote == "":
		// D-04: a profile that never had a remote, in a checkout that gained one.
		if len(f.RemoteOrder) > 0 {
			x := RedactURL(checkoutRemoteURL(f))
			warn(fmt.Sprintf("checkout has remote %s, profile has none", x), "repo edit "+name+" --remote "+x)
		}
	case len(f.RemoteOrder) == 0:
		a := RedactURL(p.Remote)
		warn(fmt.Sprintf("checkout has no remote, profile has %s", a), "git -C "+path+" remote add origin "+a)
	default:
		r, matches := matchingRemote(p, f)
		if !matches {
			r = "origin"
			b := RedactURL(checkoutRemoteURL(f))
			warn(fmt.Sprintf("remote URL changed: profile %s, checkout %s", RedactURL(p.Remote), b), "repo edit "+name+" --remote "+b)
		}
		out = append(out, refChecks(p, name, f, r)...)
	}

	// D-19: a local work branch (or a detached HEAD) is never drift; it is said
	// once, neutrally.
	if p.Ref != "" && f.Head != p.Ref {
		switch {
		case f.Head != "":
			r := profileRemoteName(p, f)
			where := "local branch"
			if f.Refs["refs/remotes/"+r+"/"+f.Head] {
				where = "remote-tracking: " + r + "/" + f.Head
			}
			info(fmt.Sprintf("on %s (%s; profile ref %s)", f.Head, where, p.Ref))
		case f.Detached && p.RefType == "branch":
			info(fmt.Sprintf("detached HEAD (profile ref %s)", p.Ref))
		}
	}
	return out
}

// refChecks is D-15 and D-17 for a profile with a remote: the ref must still be
// there, with the type the profile says.
func refChecks(p Profile, name string, f gitFacts, r string) []protocol.DoctorCheck {
	if !checksRef(p) {
		return nil
	}
	branch := f.Refs["refs/remotes/"+r+"/"+p.Ref]
	tag := f.Refs["refs/tags/"+p.Ref]
	warn := func(msg, fix string) []protocol.DoctorCheck {
		return []protocol.DoctorCheck{{Status: "warn", Message: name + ": " + msg, Fix: fix}}
	}
	const ask = " (ask the remote with: my-workspace doctor --online)"
	switch p.RefType {
	case "branch":
		switch {
		case branch:
			return nil
		case tag:
			return warn(p.Ref+" is now a tag, profile says branch", "repo edit "+name+" --ref-type tag")
		}
		return warn(fmt.Sprintf("%s is not on %s (no refs/remotes/%s/%s; deleted upstream, or a local branch only?)", p.Ref, r, r, p.Ref),
			"repo edit "+name+" --ref <branch or tag>"+ask)
	default: // tag
		switch {
		case tag:
			return nil
		case branch:
			return warn(p.Ref+" is now a branch, profile says tag", "repo edit "+name+" --ref-type branch")
		}
		return warn("tag "+p.Ref+" is not in the checkout", "repo edit "+name+" --ref <branch or tag>"+ask)
	}
}
