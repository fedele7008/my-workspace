package repoaddon

import (
	"os"
	"path/filepath"
	"sort"
	"strings"
	"unicode"

	"my-workspace/pkg/addonsdk"
	"my-workspace/pkg/protocol"
)

// Complete answers the core's `__complete <cmd-id> -- words...` (FB-03, D-05,
// D-06). For the jump and repo commands, when the word under the cursor has no
// "/" yet, it offers one candidate per profile: the alias, else the directory
// name when there is no alias, described by project, version and the collapsed
// path. With a "/" it completes one folder level inside the profile named before
// it (subFolders). It only reads repo.yaml and folder listings: any problem
// reads as no candidates, never a message, because whatever is printed here lands
// in the user's prompt. The core filters by prefix too, so the answer may be a
// superset.
func Complete(ctx addonsdk.Context, cmdID string, words []string) (protocol.CompleteAnswer, error) {
	none := protocol.CompleteAnswer{Candidates: []protocol.CompleteCandidate{}}
	if cmdID != "jump" && cmdID != "repo" {
		return none, nil
	}
	cur := ""
	if len(words) > 0 {
		cur = words[len(words)-1]
	}
	if ctx.AddonConfig == "" {
		return none, nil
	}
	home := os.Getenv("HOME")
	if home == "" || !filepath.IsAbs(home) {
		return none, nil
	}
	profiles, _, err := (&Store{Path: ctx.AddonConfig, Home: home}).Load()
	if cmdID == "repo" {
		// Sub-commands and flags need no profile file: a broken repo.yaml still
		// completes them, with no targets.
		if err != nil {
			profiles = nil
		}
		return repoComplete(profiles, home, words), nil
	}
	if err != nil {
		return none, nil
	}
	return jumpTargets(profiles, home, cur), nil
}

// repoComplete completes the repo command's words. The first word is a
// sub-command name (canonical or alias) or a jump target; after a sub-command the
// sub-command's own registered spec drives flags, flag values and positionals
// through addonsdk.CompleteArgs (D-05: only locally known values, nothing asks the
// network). A first word that is no sub-command is a jump target and completes as
// one, as `rj` would.
func repoComplete(profiles []Profile, home string, words []string) protocol.CompleteAnswer {
	none := protocol.CompleteAnswer{Candidates: []protocol.CompleteCandidate{}}
	if len(words) == 0 {
		return none
	}
	cur := words[len(words)-1]
	if len(words) == 1 {
		ans := jumpTargets(profiles, home, cur)
		subs := subcommandCandidates(cur)
		if len(subs) == 0 {
			return ans
		}
		ans.Candidates = append(subs, ans.Candidates...)
		ans.NoSpace = false
		return ans
	}
	sc, ok := findSubcommand(words[0])
	if !ok {
		return jumpTargets(profiles, home, cur)
	}
	if sc.spec == nil {
		return none
	}
	return addonsdk.CompleteArgs(addonsdk.ArgSpec{
		Spec:       sc.spec(),
		FlagValues: repoFlagValues(home),
		Positional: repoPositional(sc.names[0], profiles, home),
	}, words[1:])
}

// subcommandCandidates lists the sub-command names (canonical names and aliases)
// that start with prefix, each described by the sub-command's summary, sorted by
// name; for a prefix that starts with "-" the overview flags -h and --help.
func subcommandCandidates(prefix string) []protocol.CompleteCandidate {
	var out []protocol.CompleteCandidate
	if strings.HasPrefix(prefix, "-") {
		for _, f := range []string{"-h", "--help"} {
			if strings.HasPrefix(f, prefix) {
				out = append(out, protocol.CompleteCandidate{Value: f, Description: "show the overview of the sub-commands"})
			}
		}
		return out
	}
	for _, sc := range subcommands {
		for _, name := range sc.names {
			if strings.HasPrefix(name, prefix) {
				out = append(out, protocol.CompleteCandidate{Value: name, Description: sc.summaryText()})
			}
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Value < out[j].Value })
	return out
}

// repoFlagValues is how each value-taking flag of the repo sub-commands
// completes: --ref-type from the fixed set, the folder flags from the local file
// system. A flag with no entry (a URL, a name, a ref that lives on a remote)
// completes nothing.
func repoFlagValues(home string) map[string]addonsdk.ValueFunc {
	dirs := func(prefix string) []protocol.CompleteCandidate { return dirValues(home, prefix) }
	return map[string]addonsdk.ValueFunc{
		"ref-type": refTypeValues,
		"path":     dirs,
		"parent":   dirs,
	}
}

// refTypeValues lists the ref types starting with prefix, in RefTypes order.
func refTypeValues(prefix string) []protocol.CompleteCandidate {
	var out []protocol.CompleteCandidate
	for _, t := range RefTypes {
		if strings.HasPrefix(t, prefix) {
			out = append(out, protocol.CompleteCandidate{Value: t})
		}
	}
	return out
}

// repoPositional completes the positional arguments of one sub-command: edit and
// rm take one profile target, scan one folder, mv a profile target and then a new
// name or path (a folder is offered only once the word looks like a path, with a
// "/" or a leading "~": a bare new name completes nothing), relocate the
// registered parent folders and then any folder; every other
// sub-command takes nothing completable (clone's URL and ref live on a remote,
// which Tab never asks).
func repoPositional(sub string, profiles []Profile, home string) func(int, string) []protocol.CompleteCandidate {
	return func(index int, prefix string) []protocol.CompleteCandidate {
		switch {
		case index == 0 && (sub == "edit" || sub == "rm" || sub == "mv"):
			return profileTargets(profiles, home, prefix)
		case index == 0 && sub == "scan":
			return dirValues(home, prefix)
		case index == 1 && sub == "mv" && (strings.Contains(prefix, "/") || strings.HasPrefix(prefix, "~")):
			return dirValues(home, prefix)
		case index == 0 && sub == "relocate":
			return parentValues(profiles, home, prefix)
		case index == 1 && sub == "relocate":
			return dirValues(home, prefix)
		}
		return nil
	}
}

// parentValues lists the folders profiles live in, for relocate's old-dir: every
// stored parent and its ancestors (down to, but not including, "~", "/" and "."),
// in ~ form, de-duplicated, starting with prefix, sorted, each described by how
// many profiles live in or under it.
func parentValues(ps []Profile, home, prefix string) []protocol.CompleteCandidate {
	var parents []string
	for _, p := range ps {
		if p.Parent != "" {
			parents = append(parents, CollapseHome(filepath.Clean(ExpandHome(p.Parent, home)), home))
		}
	}
	count := map[string]int{}
	var order []string
	for _, par := range parents {
		for cur := par; cur != "~" && cur != "/" && cur != "."; cur = filepath.Dir(cur) {
			if _, seen := count[cur]; !seen {
				order = append(order, cur)
				count[cur] = 0
			}
		}
	}
	var out []protocol.CompleteCandidate
	for _, cand := range order {
		if !strings.HasPrefix(cand, prefix) {
			continue
		}
		n := 0
		for _, par := range parents {
			if par == cand || strings.HasPrefix(par, cand+"/") {
				n++
			}
		}
		out = append(out, protocol.CompleteCandidate{Value: cand, Description: plural(n, "profile")})
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Value < out[j].Value })
	return out
}

// dirValues completes a folder value (a --path or --parent flag, scan's DIR) one
// level at a time: the folders inside the part of typed before its last "/", the
// text typed kept as the candidate prefix (a leading "~" stays "~"; it is expanded
// only to read the folder). A relative path is read from the current folder. A
// "~user" form completes nothing. A user may point these anywhere, so there is no
// containment here; the listing is what the user's own shell could list.
func dirValues(home, typed string) []protocol.CompleteCandidate {
	if typed == "~" {
		return []protocol.CompleteCandidate{{Value: "~/"}}
	}
	dirPrefix, partial := "", typed
	if i := strings.LastIndex(typed, "/"); i >= 0 {
		dirPrefix, partial = typed[:i+1], typed[i+1:]
	} else if strings.HasPrefix(typed, "~") {
		return nil
	}
	dir := ExpandHome(dirPrefix, home)
	if dir == "" {
		dir = "."
	}
	out, _ := listFolders(dir, dirPrefix, partial)
	return out
}

// jumpTargets completes a jump target: aliases while the word has no "/", else
// the folders of the profile named before the first "/".
func jumpTargets(profiles []Profile, home, cur string) protocol.CompleteAnswer {
	if head, rest, ok := strings.Cut(cur, "/"); ok {
		return subFolderAnswer(profiles, home, head, rest)
	}
	return protocol.CompleteAnswer{Candidates: profileTargets(profiles, home, cur)}
}

// profileTargets lists the profiles whose name (alias, else directory name)
// starts with prefix, sorted, each described by project, version and the
// ~-abbreviated path.
func profileTargets(ps []Profile, home, prefix string) []protocol.CompleteCandidate {
	out := []protocol.CompleteCandidate{}
	for _, p := range ps {
		name := p.Name()
		if name == "" || !strings.HasPrefix(name, prefix) {
			continue
		}
		var parts []string
		for _, s := range []string{p.Project, p.Version, CollapseHome(p.Path(home), home)} {
			if s != "" {
				parts = append(parts, s)
			}
		}
		out = append(out, protocol.CompleteCandidate{Value: name, Description: strings.Join(parts, "  ")})
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Value < out[j].Value })
	return out
}

// subFolderAnswer completes "head/rest": head must name exactly one profile by
// the non-fuzzy tiers of Resolve (exact alias, exact directory, project-version,
// a project with one version), so Tab never guesses. The candidates are
// head/<folders>/ and the shell is asked not to add a space after a sole one.
func subFolderAnswer(profiles []Profile, home, head, rest string) protocol.CompleteAnswer {
	none := protocol.CompleteAnswer{Candidates: []protocol.CompleteCandidate{}}
	res, err := Resolve(profiles, []string{head})
	if err != nil || res.Kind != KindOne || res.Fuzzy {
		return none
	}
	subs, ok := subFolders(res.Profile.Path(home), rest)
	if !ok || len(subs) == 0 {
		return none
	}
	for i := range subs {
		subs[i].Value = head + "/" + subs[i].Value
	}
	return protocol.CompleteAnswer{Candidates: subs, NoSpace: true}
}

// subFolders lists the folders one level below root that complete typed, a path
// relative to root as the user typed it ("", "sr", "src/", "src/m"). Each
// candidate is typed's folder part followed by the folder's name and a "/", so
// the text the user typed stays a prefix of every candidate. ok is false, and
// nothing is listed, when the folders typed leave root or root cannot be read.
//
// Containment is lexical, as jump's is (filepath.Clean then Rel): "../.." is
// refused before any listing. A symlink to a folder is offered as a name, but its
// contents are listed only when it resolves to a place inside root, so Tab never
// shows what lies outside the repository. Names starting with "." are offered
// only when the partial name starts with ".", like cd. At most one folder is read
// per call.
func subFolders(root, typed string) ([]protocol.CompleteCandidate, bool) {
	dirPart, partial := "", typed
	if i := strings.LastIndex(typed, "/"); i >= 0 {
		dirPart, partial = typed[:i+1], typed[i+1:]
	}
	dir := filepath.Join(root, dirPart)
	if rel, err := filepath.Rel(root, dir); err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return nil, false
	}
	realRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		return nil, false
	}
	realDir, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return nil, false
	}
	if rel, err := filepath.Rel(realRoot, realDir); err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return nil, false
	}
	return listFolders(dir, dirPart, partial)
}

// listFolders reads dir once (ok is false when it cannot) and returns its sub-folders whose name starts with
// partial as candidates dirPrefix+name+"/", sorted by name. Symlinks to folders
// count; hidden names need a partial that starts with "."; a name with a control
// character is skipped (it could not be typed back safely).
func listFolders(dir, dirPrefix, partial string) ([]protocol.CompleteCandidate, bool) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, false
	}
	var out []protocol.CompleteCandidate
	for _, e := range entries {
		name := e.Name()
		if !strings.HasPrefix(name, partial) || (strings.HasPrefix(name, ".") && !strings.HasPrefix(partial, ".")) {
			continue
		}
		if strings.IndexFunc(name, unicode.IsControl) >= 0 {
			continue
		}
		isDir := e.IsDir()
		if !isDir && e.Type()&os.ModeSymlink != 0 {
			if fi, err := os.Stat(filepath.Join(dir, name)); err == nil && fi.IsDir() {
				isDir = true
			}
		}
		if isDir {
			out = append(out, protocol.CompleteCandidate{Value: dirPrefix + name + "/"})
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Value < out[j].Value })
	return out, true
}
