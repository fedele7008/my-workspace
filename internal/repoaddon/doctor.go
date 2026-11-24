package repoaddon

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"my-workspace/internal/matcher"
	"my-workspace/pkg/addonsdk"
	"my-workspace/pkg/protocol"
)

// Doctor is the add-on's `__doctor` handler: the health checks `my-workspace
// doctor` shows under the repo heading (DOC-02, D-21). It reads repo.yaml and
// recent.json and looks at each profile's directory; it never changes, clones or
// deletes anything: a problem only names the command that fixes it (D-22). The
// fix texts use the name the user gave the repo command (ctx.CommandName), so a
// hint can be copied and run as printed (D-04).
//
// A repo.yaml that cannot be read or does not parse is one error and nothing
// more is checked. Otherwise: each load warning, then per profile a missing
// directory (with the fix for a renamed folder, see missingFix) and a remote that
// carries a password (shown redacted); then one check per folder that two or more
// missing profiles live in, which is gone itself (the fix is relocate); then an
// unreadable recent.json. When no profile has a problem the answer says so.
func Doctor(ctx addonsdk.Context) ([]protocol.DoctorCheck, error) {
	if ctx.AddonConfig == "" {
		return nil, errors.New("MW_ADDON_CONFIG is unset: run the add-on through my-workspace")
	}
	home := os.Getenv("HOME")
	store := &Store{Path: ctx.AddonConfig, Home: home}
	cmd := ctx.CommandName("repo") // the word every fix hint tells the user to type (D-04)
	var out []protocol.DoctorCheck
	add := func(status, msg, fix string) {
		out = append(out, protocol.DoctorCheck{Status: status, Message: matcher.Sanitize(msg), Fix: matcher.Sanitize(fix)})
	}

	if home == "" || !filepath.IsAbs(home) {
		add("error", "HOME is not set to an absolute path, so ~ in repo.yaml cannot be resolved", "set HOME to your home directory")
		return out, nil
	}

	profiles, warns, err := store.Load()
	if err != nil {
		msg := err.Error()
		if !strings.HasPrefix(msg, "repo.yaml") {
			msg = "repo.yaml: " + msg
		}
		add("error", msg, "edit "+store.Path)
		return out, nil
	}
	for _, w := range warns {
		add("warn", w, "edit "+store.Path)
	}

	// Local drift needs a checkout: only profiles whose directory is present and
	// holds a .git (a worktree's .git is a file) are looked at (FB-15). The
	// facts are addressable by profile position, so a later check that visits
	// every profile (doctor --online) can use the same loop.
	facts, unfinished := gatherAll(profiles, home)

	// doctor --online asks the remote of every eligible profile, whether or not its
	// folder exists (D-15 per repo). Plain doctor schedules no online work.
	online := make([]*onlineFacts, len(profiles))
	var onlineUnfinished []Profile
	if ctx.DoctorOnline {
		online, onlineUnfinished = onlineAll(profiles)
	}

	registered := make(map[string]bool, len(profiles))
	for _, p := range profiles {
		registered[filepath.Clean(p.Path(home))] = true
	}

	// One guess per missing profile. A folder that two or more missing profiles
	// would be pointed at is nobody's guess: it cannot be the rename of both.
	guesses := make([]guess, len(profiles))
	taken := map[string]int{}
	for i, p := range profiles {
		if Missing(p, home) {
			if guesses[i] = renamedGuess(p, home, registered); guesses[i].path != "" {
				taken[guesses[i].path]++
			}
		}
	}
	for i := range guesses {
		if guesses[i].path != "" && taken[guesses[i].path] > 1 {
			guesses[i] = guess{}
		}
	}

	problems := 0
	var lostRoots []string // topmost missing folder of each profile whose parent is gone
	for i, p := range profiles {
		name := p.Name()
		if Missing(p, home) {
			problems++
			add("warn", fmt.Sprintf("%s: %s is missing", name, CollapseHome(p.Path(home), home)),
				missingFix(p, cmd, guesses[i]))
			if root := missingRoot(p, home); root != "" {
				lostRoots = append(lostRoots, root)
			}
		}
		if HasPassword(p.Remote) {
			problems++
			add("warn", fmt.Sprintf("%s: the remote contains a password (%s)", name, RedactURL(p.Remote)),
				fmt.Sprintf("%s edit %s --remote <an ssh URL>, or use a git credential helper", cmd, ShellArg(name)))
		}
		var checks []protocol.DoctorCheck
		if facts[i] != nil {
			f := *facts[i]
			f.Online = online[i]
			checks = driftChecks(p, home, f, cmd)
		} else {
			// No checkout to look at (or no answer in time): the remote's own
			// answer still stands.
			checks = onlineChecks(p, online[i], cmd)
		}
		for _, c := range checks {
			if c.Status != "ok" {
				problems++
			}
			add(c.Status, c.Message, c.Fix)
		}
	}
	// Several profiles under one folder that is gone are most likely one rename of
	// that folder: one check names the bulk fix (relocate).
	counts := map[string]int{}
	var roots []string
	for _, r := range lostRoots {
		if counts[r] == 0 {
			roots = append(roots, r)
		}
		counts[r]++
	}
	for _, r := range roots {
		if counts[r] < 2 {
			continue
		}
		problems++
		shown := CollapseHome(r, home)
		add("warn", fmt.Sprintf("%d profiles live in %s, which is missing", counts[r], shown),
			fmt.Sprintf("if you renamed or moved it: %s relocate %s <new-folder>", cmd, ShellArg(shown)))
	}
	if len(unfinished) > 0 {
		problems++
		msg, fix := unfinishedCheck(unfinished)
		add("warn", msg, fix)
	}
	if len(onlineUnfinished) > 0 {
		problems++
		add("warn", fmt.Sprintf("online checks did not finish in time for %d profiles: %s", len(onlineUnfinished), nameList(onlineUnfinished)),
			"run my-workspace doctor --online again")
	}
	switch {
	case len(profiles) == 0:
		add("ok", "no repo profiles", "")
	case problems == 0:
		add("ok", fmt.Sprintf("%d profiles, all directories present", len(profiles)), "")
	}

	if _, err := LoadRecent(ctx.StateDir); err != nil {
		add("warn", "recent.json: "+err.Error(), fmt.Sprintf("remove %s; it only holds the jump order", recentPath(ctx.StateDir)))
	}
	return out, nil
}

// missingRoot returns the topmost folder above a missing profile that does not
// exist either, or "" when the profile's parent exists. The walk goes up while
// the next folder is also missing and never reaches home or "/": a missing
// ~/work is the root, ~ itself never is. It only stats.
func missingRoot(p Profile, home string) string {
	cur := filepath.Clean(ExpandHome(p.Parent, home))
	if !filepath.IsAbs(cur) {
		return ""
	}
	if _, err := os.Stat(cur); err == nil {
		return ""
	}
	for {
		up := filepath.Dir(cur)
		if up == cur || up == "/" || up == filepath.Clean(home) {
			return cur
		}
		if _, err := os.Stat(up); err == nil {
			return cur
		}
		cur = up
	}
}

// gatherAll gathers the git facts of every profile that has a checkout with a
// .git, in a pool of doctorWorkers goroutines under one deadline of
// doctorDeadline (T-03.1-16). The result is addressed by profile position (nil
// for a profile that has no checkout or no answer); unfinished names the profiles
// whose answer did not arrive in time, in profile order. The collector never
// waits on a goroutine that ignores the context: it stops at the deadline, and an
// answer that arrives after it is dropped.
func gatherAll(profiles []Profile, home string) (facts []*gitFacts, unfinished []Profile) {
	facts = make([]*gitFacts, len(profiles))
	var todo []int
	for i, p := range profiles {
		if Missing(p, home) {
			continue
		}
		if _, err := os.Lstat(filepath.Join(p.Path(home), ".git")); err != nil {
			continue
		}
		todo = append(todo, i)
	}
	if len(todo) == 0 {
		return facts, nil
	}

	ctx, cancel := context.WithTimeout(context.Background(), doctorDeadline)
	defer cancel()
	type result struct {
		i int
		f gitFacts
	}
	gather := factsFn // read once: a worker that outlives the deadline must not read the variable later
	jobs := make(chan int, len(todo))
	for _, i := range todo {
		jobs <- i
	}
	close(jobs)
	results := make(chan result, len(todo)) // never blocks a worker, even after the collector left
	for w := 0; w < min(doctorWorkers, len(todo)); w++ {
		go func() {
			for i := range jobs {
				if ctx.Err() != nil {
					return
				}
				f := gather(ctx, profiles[i].Path(home), profiles[i])
				if ctx.Err() != nil {
					return // too late to trust
				}
				results <- result{i, f}
			}
		}()
	}

	got := 0
collect:
	for got < len(todo) {
		select {
		case r := <-results:
			facts[r.i] = &r.f
			got++
		case <-ctx.Done():
			break collect
		}
	}
	// Answers that were already in when the deadline hit still count.
	for {
		select {
		case r := <-results:
			facts[r.i] = &r.f
			continue
		default:
		}
		break
	}
	for _, i := range todo {
		if facts[i] == nil {
			unfinished = append(unfinished, profiles[i])
		}
	}
	return facts, unfinished
}

// unfinishedCheck is the one warning for the profiles whose checkout was not
// looked at in time.
func unfinishedCheck(unfinished []Profile) (msg, fix string) {
	return fmt.Sprintf("git checks did not finish in time for %d profiles: %s", len(unfinished), nameList(unfinished)),
		"run my-workspace doctor again; if it keeps happening, check those folders with: git -C <path> status"
}

// nameList is the first five profile names, then an ellipsis.
func nameList(ps []Profile) string {
	names := make([]string, 0, 6)
	for i, p := range ps {
		if i == 5 {
			names = append(names, "…")
			break
		}
		names = append(names, p.Name())
	}
	return strings.Join(names, ", ")
}

// onlineAll asks the remote of every profile onlineEligible accepts (whatever its
// folder state: the question needs no checkout), in a pool of doctorWorkers
// goroutines under one deadline of onlineDeadline (T-03.1-22). The result is
// addressed by profile position (nil for a profile not asked or not answered);
// unfinished names the eligible profiles whose answer did not arrive in time. Like
// gatherAll it stops at the deadline and drops late answers.
func onlineAll(profiles []Profile) (answers []*onlineFacts, unfinished []Profile) {
	answers = make([]*onlineFacts, len(profiles))
	var todo []int
	for i, p := range profiles {
		if onlineEligible(p) {
			todo = append(todo, i)
		}
	}
	if len(todo) == 0 {
		return answers, nil
	}

	ctx, cancel := context.WithTimeout(context.Background(), onlineDeadline)
	defer cancel()
	type result struct {
		i int
		o onlineFacts
	}
	ask := onlineFn // read once: a worker that outlives the deadline must not read the variable later
	jobs := make(chan int, len(todo))
	for _, i := range todo {
		jobs <- i
	}
	close(jobs)
	results := make(chan result, len(todo))
	for w := 0; w < min(doctorWorkers, len(todo)); w++ {
		go func() {
			for i := range jobs {
				if ctx.Err() != nil {
					return
				}
				typ, err := ask(ctx, profiles[i].Remote, profiles[i].Ref)
				if ctx.Err() != nil {
					return // too late to trust
				}
				results <- result{i, onlineFacts{Type: typ, Err: err}}
			}
		}()
	}

	got := 0
collect:
	for got < len(todo) {
		select {
		case r := <-results:
			answers[r.i] = &r.o
			got++
		case <-ctx.Done():
			break collect
		}
	}
	for {
		select {
		case r := <-results:
			answers[r.i] = &r.o
			continue
		default:
		}
		break
	}
	for _, i := range todo {
		if answers[i] == nil {
			unfinished = append(unfinished, profiles[i])
		}
	}
	return answers, unfinished
}

// missingFix is the command that brings a missing checkout back, the way to
// repoint the profile when the folder was only renamed or moved, and the way to
// forget the profile instead. g is what renamedGuess found (its path empty when
// nothing): when there is one it is the fix, since the clone is already on disk;
// the text says "looks renamed" only when the clone's checked-out ref agrees with
// the profile's, and "might be renamed" when that could not be checked (WR-03).
// Otherwise a profile with a clonable ref names the clone command; one
// with no ref, or one that stands for a commit (no branch or tag to clone), can
// only be repointed or forgotten; with no remote the only way back is the old copy
// of the folder (D-03). <new-folder> is a literal placeholder for the user to fill.
func missingFix(p Profile, cmd string, g guess) string {
	// Every path and name goes through ShellArg: they come from disk and from
	// repo.yaml, and the line is meant to be pasted into a shell (WR-04).
	name, gpath := ShellArg(p.Name()), ShellArg(g.path)
	switch {
	case g.path != "" && g.confirmed:
		return fmt.Sprintf("%s edit %s --path %s (it looks renamed: %s is a clone of the same remote; or forget it: %s rm %s)",
			cmd, name, gpath, g.path, cmd, name)
	case g.path != "":
		return fmt.Sprintf("%s edit %s --path %s (it might be renamed: %s is a clone of the same remote, but its checked-out ref could not be checked against the profile's; or forget it: %s rm %s)",
			cmd, name, gpath, g.path, cmd, name)
	case p.Remote == "":
		return fmt.Sprintf("copy the folder back from your old machine, or if you renamed or moved it: %s edit %s --path <new-folder> (or forget it: %s rm %s)",
			cmd, name, cmd, name)
	case p.Ref == "" || p.RefType == "commit":
		return fmt.Sprintf("%s edit %s --path <new-folder> if you renamed or moved it (or forget it: %s rm %s)", cmd, name, cmd, name)
	}
	return fmt.Sprintf("%s clone %s %s --parent %s --dir %s (or, if you renamed or moved it: %s edit %s --path <new-folder>; or forget it: %s rm %s)",
		cmd, ShellArg(RedactURL(p.Remote)), ShellArg(p.Ref), ShellArg(p.Parent), ShellArg(p.Dir), cmd, name, cmd, name)
}

// Limits of renamedGuess (T-Q414-06): doctor runs inside the core's 2 s add-on
// timeout, so the guess reads a few small files and never runs git.
const (
	// guessMaxCandidates is how many unregistered clones in the parent are looked at.
	guessMaxCandidates = 64
	// guessMaxConfig is the largest .git/config that is read.
	guessMaxConfig = 64 << 10
)

// guess is a folder renamedGuess found, in ~ form. confirmed says the clone's
// checked-out ref agrees with the profile's; without it the clone only has the
// same remote, as every checkout of another version of the project has.
type guess struct {
	path      string
	confirmed bool
}

// renamedGuess is the folder a profile whose checkout is missing was most likely
// renamed to: the single unregistered clone in the profile's own parent folder
// whose remote is the profile's (compared with NormalizeRemote) and whose
// checked-out ref does not contradict the profile's (headAgrees): one remote has
// several checkouts, one per version, so the remote alone does not say which. A
// clone on another branch is not a candidate. When exactly one candidate has a
// ref that agrees it is the guess, confirmed; otherwise a single candidate whose
// ref could not be compared (a detached HEAD, no ref in the profile) is an
// unconfirmed guess. registered holds the cleaned path of every profile, so a
// clone that already belongs to another profile is never offered. It returns no
// guess when the profile has no remote, the parent cannot be read, no clone or
// several match, there are more than guessMaxCandidates clones to look at, or a
// candidate's .git is a file. It reads one directory and each candidate's
// .git/config and HEAD (at most guessMaxConfig bytes each); it runs no git, so a
// repository's own configuration cannot start anything.
func renamedGuess(p Profile, home string, registered map[string]bool) guess {
	if p.Remote == "" {
		return guess{}
	}
	parent := ExpandHome(p.Parent, home)
	entries, err := os.ReadDir(parent)
	if err != nil {
		return guess{}
	}
	want := NormalizeRemote(p.Remote)
	var agree, unknown []string
	candidates := 0
	for _, e := range entries {
		if !e.IsDir() || strings.HasPrefix(e.Name(), ".") { // IsDir is false for a symlink
			continue
		}
		dir := filepath.Join(parent, e.Name())
		if registered[filepath.Clean(dir)] {
			continue
		}
		if fi, err := os.Lstat(filepath.Join(dir, ".git")); err != nil || !fi.IsDir() {
			continue
		}
		if candidates++; candidates > guessMaxCandidates {
			return guess{}
		}
		for _, u := range gitConfigRemoteURLs(filepath.Join(dir, ".git", "config")) {
			if NormalizeRemote(u) != want {
				continue
			}
			switch headAgrees(filepath.Join(dir, ".git"), p) {
			case headAgree:
				agree = append(agree, dir)
			case headUnknown:
				unknown = append(unknown, dir)
			}
			break
		}
	}
	switch {
	case len(agree) == 1:
		return guess{path: CollapseHome(agree[0], home), confirmed: true}
	case len(agree) == 0 && len(unknown) == 1:
		return guess{path: CollapseHome(unknown[0], home)}
	}
	return guess{}
}

// How a clone's checked-out ref compares with a profile's.
const (
	headUnknown = iota // it cannot be told without git
	headAgree          // the clone is on the profile's branch, tag or commit
	headDiffers        // the clone is on something else
)

// headAgrees compares the checkout whose git directory is gitDir with the
// profile's ref, by reading .git/HEAD (and, for a tag, the loose tag file or
// packed-refs); it runs no git. A branch profile agrees with a clone on that
// branch and differs from a clone on another branch; a detached HEAD or a profile
// without a ref cannot be told. A tag profile agrees with a HEAD at that tag's
// commit, a commit profile with a HEAD at that commit, and both differ from a
// clone on a branch.
func headAgrees(gitDir string, p Profile) int {
	if p.Ref == "" || !filepath.IsLocal(p.Ref) {
		return headUnknown
	}
	head := strings.TrimSpace(readSmall(filepath.Join(gitDir, "HEAD")))
	if head == "" {
		return headUnknown
	}
	if branch, ok := strings.CutPrefix(head, "ref: refs/heads/"); ok {
		if (p.RefType == "" || p.RefType == "branch") && branch == p.Ref {
			return headAgree
		}
		return headDiffers
	}
	if !isHexSHA(head) {
		return headUnknown
	}
	switch p.RefType {
	case "commit":
		if len(p.Ref) >= 7 && strings.HasPrefix(head, strings.ToLower(p.Ref)) {
			return headAgree
		}
		return headDiffers
	case "tag":
		if tagCommit(gitDir, p.Ref) == head {
			return headAgree
		}
	}
	return headUnknown
}

// tagCommit is the commit id of tag, from its loose file or packed-refs ("" when
// it is neither: an annotated tag's own object id is not a commit id, so it never
// agrees by accident).
func tagCommit(gitDir, tag string) string {
	if id := strings.TrimSpace(readSmall(filepath.Join(gitDir, "refs", "tags", tag))); isHexSHA(id) {
		return id
	}
	for _, line := range strings.Split(readSmall(filepath.Join(gitDir, "packed-refs")), "\n") {
		id, ref, ok := strings.Cut(strings.TrimSpace(line), " ")
		if ok && ref == "refs/tags/"+tag && isHexSHA(id) {
			return id
		}
	}
	return ""
}

func isHexSHA(s string) bool {
	if len(s) != 40 && len(s) != 64 {
		return false
	}
	for _, c := range s {
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

// readSmall is the content of a regular file of at most guessMaxConfig bytes, ""
// for anything else (missing, a symlink, a FIFO, too large): doctor never opens
// something that could block or be large.
func readSmall(path string) string {
	fi, err := os.Lstat(path)
	if err != nil || !fi.Mode().IsRegular() || fi.Size() > guessMaxConfig {
		return ""
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	return string(b)
}

// gitConfigRemoteURLs are the url values of the [remote "..."] sections of a git
// config file, in file order: a minimal reader (section headers, key = value,
// # and ; comments, an optionally double-quoted value) that needs no git. A file
// that is missing, unreadable or larger than guessMaxConfig gives none.
func gitConfigRemoteURLs(path string) []string {
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()
	if fi, err := f.Stat(); err != nil || !fi.Mode().IsRegular() || fi.Size() > guessMaxConfig {
		return nil
	}
	data, err := io.ReadAll(io.LimitReader(f, guessMaxConfig+1))
	if err != nil || len(data) > guessMaxConfig {
		return nil
	}
	var urls []string
	inRemote := false
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		switch {
		case line == "" || line[0] == '#' || line[0] == ';':
		case line[0] == '[':
			head := strings.ToLower(strings.TrimSpace(strings.TrimPrefix(line, "[")))
			inRemote = strings.HasPrefix(head, "remote ") || strings.HasPrefix(head, "remote\t") || strings.HasPrefix(head, "remote\"")
		case inRemote:
			key, val, ok := strings.Cut(line, "=")
			if !ok || !strings.EqualFold(strings.TrimSpace(key), "url") {
				continue
			}
			val = strings.TrimSpace(val)
			if len(val) >= 2 && val[0] == '"' && val[len(val)-1] == '"' {
				val = val[1 : len(val)-1]
			}
			if val != "" {
				urls = append(urls, val)
			}
		}
	}
	return urls
}
