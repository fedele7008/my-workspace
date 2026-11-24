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
	if err != nil {
		return none, nil
	}
	return jumpTargets(profiles, home, cur), nil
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
