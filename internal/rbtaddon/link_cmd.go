package rbtaddon

import (
	"errors"
	"fmt"
	"strings"

	"github.com/spf13/pflag"

	"my-workspace/internal/matcher"
	"my-workspace/internal/table"
	"my-workspace/pkg/addonsdk"
	"my-workspace/pkg/protocol"
)

func init() {
	register(subcommand{
		names:   []string{"link"},
		summary: "link a repo or a pattern like 'p7*' to a rbt profile; link ls lists links",
		run:     runLink,
	})
	register(subcommand{
		names:   []string{"unlink"},
		summary: "remove the link of this repo, or of the key given; else pick it",
		run:     runUnlink,
	})
}

// linkFailure reports a failed link store call under the user's command name and
// returns the exit code: 2 for what the user asked (a profile that does not exist,
// a bad key), 1 for a key with no link or a file that cannot be used.
func (a *App) linkFailure(verb string, err error) int {
	fmt.Fprintf(a.Stderr, "%s %s: %s\n", a.name(a.cmdID()), verb, matcher.Sanitize(err.Error()))
	var r *refusal
	if errors.Is(err, errNoSuchProfile) || errors.As(err, &r) {
		return 2
	}
	return 1
}

// repoNote is the reason a repo list or lookup is not there, in the words of a
// note line.
func repoNote(err error) string {
	if errors.Is(err, addonsdk.ErrQueryUnavailable) {
		return noteRepoOff
	}
	return matcher.Sanitize(err.Error())
}

// hereKey is the effective name of the repo the working directory is in. ok is
// false when there is none; the exit code is 2 and the message is printed.
func (a *App) hereKey(verb, usage string) (key string, ok bool) {
	repo, note := a.currentRepo()
	if repo != nil {
		return repoKey(repo), true
	}
	why := "not inside a registered repo"
	if note != "" && note != noteRepoOff {
		why += " (" + note + ")"
	}
	fmt.Fprintf(a.Stderr, "%s %s: %s; name one: %s %s %s\n", a.name(a.cmdID()), verb, why, a.name(a.cmdID()), verb, usage)
	return "", false
}

// linkSpec is the one definition of `link`.
func linkSpec() addonsdk.CommandSpec {
	return addonsdk.CommandSpec{
		Sub: "link",
		Summary: "link this repo, a named repo or a pattern to a rbt profile;\n" +
			"alone it picks the repo and the profile, and a name that is not a\n" +
			"profile is picked; link ls lists the links (a profile named ls:\n" +
			"link <repo> ls)",
		Usage: "link [<profile> | <repo-or-pattern> <profile>] | link ls",
		Examples: []string{
			"link",
			"link work",
			"link p72 work",
			"link 'p7*' other",
			"link ls",
		},
		Flags:   pflag.NewFlagSet("link", pflag.ContinueOnError),
		MinArgs: 0,
		MaxArgs: 2,
	}
}

// runLink is `link`: `link ls` lists the links; with no arguments it picks the
// repo and then the profile on a terminal (D-10), and without one it exits 75
// naming the forms; one argument links the repo the working directory is in to
// that profile (outside a registered repo the repo is picked); two link the named
// repo or pattern. A profile that is not an exact name is picked, pre-filtered
// with it (D-04). The first word ls is always the listing, so a profile named ls
// is linked with `link <repo> ls`.
func runLink(a *App, args []string) int {
	spec := linkSpec()
	rest, code, done := spec.Parse(a.Ctx, a.cmdID(), args, a.Stdout, a.Stderr)
	if done {
		return code
	}
	if len(rest) > 0 && rest[0] == "ls" {
		if len(rest) > 1 {
			return spec.UsageError(a.Stderr, a.Ctx, a.cmdID(), errors.New("ls takes no more arguments"))
		}
		return a.listLinks()
	}
	var key, typed string
	switch len(rest) {
	case 0:
		tty, err := openTTY()
		if err != nil {
			name := a.name(a.cmdID())
			fmt.Fprintf(a.Stderr, "%s link: name the repo and profile, or list the links with %s link ls\n", name, name)
			return protocol.PickExitNoTTY
		}
		tty.Close()
		k, code, ok := a.pickRepo()
		if !ok {
			return code
		}
		key = k
	case 1:
		typed = rest[0]
		k, inRepo := a.hereKey("link", "<repo> <profile>")
		if !inRepo {
			// hereKey said why; the repo is picked (the core lists the repos and
			// exits 75 without a terminal).
			var code int
			var ok bool
			if k, code, ok = a.pickRepo(); !ok {
				return code
			}
		}
		key = k
	default:
		key, typed = rest[0], rest[1]
		// A key that can never be a link is refused before any picker opens.
		if err := validLinkKey(key); err != nil {
			return a.linkFailure("link", err)
		}
	}
	file, warns, err := a.profileStore().Load()
	for _, w := range warns {
		fmt.Fprintf(a.Stderr, "%s link: %s\n", a.name(a.cmdID()), matcher.Sanitize(w))
	}
	if err != nil {
		return a.linkFailure("link", err)
	}
	c, _, code, ok := a.resolveName(a.profilePick("link", file), typed, profileExact(file))
	if !ok {
		return code
	}
	return a.addLink(key, c.Key)
}

// repoCand is the picker candidate of one listed repo: its effective name, project
// and version.
func repoCand(e protocol.RepoListEntry) candidate {
	k := entryKey(e)
	id := "repo:" + k
	return candidate{ID: id, Key: k, Row: protocol.PickItem{
		ID:     id,
		Cells:  cleanAll(k, e.Project, e.Version),
		Search: cleanAll(k, e.Project, e.Version, e.Dir),
	}}
}

// pickRepo picks the repo `link` links, from the repo add-on's list (D-10). A list
// that cannot be had is said with the way out, exit 2 (nothing can be picked); an
// empty one is the hint, exit 1; otherwise the core picker over the repos, its
// answer mapped back through them (T-04.4-22).
func (a *App) pickRepo() (key string, code int, ok bool) {
	name := a.name(a.cmdID())
	repos, truncated, err := a.listRepos()
	if err != nil {
		fmt.Fprintf(a.Stderr, "%s link: no repos to pick from: %s\n", name, repoNote(err))
		fmt.Fprintf(a.Stderr, "name one: %s link <repo> <profile>\n", name)
		return "", 2, false
	}
	var cands []candidate
	seen := map[string]bool{}
	for _, e := range repos {
		if k := entryKey(e); k != "" && !seen[k] {
			seen[k] = true
			cands = append(cands, repoCand(e))
		}
	}
	if truncated && len(cands) > 0 {
		fmt.Fprintf(a.Stderr, "only the first %d repos are offered: the list was cut short\n", len(cands))
	}
	sp := pickSpec{
		Verb:   "link",
		Title:  fmt.Sprintf("%s link: which repo?", name),
		Header: []string{"repo", "project", "version"},
		Cands:  cands,
		Empty:  fmt.Sprintf("no repos are registered; name one: %s link <repo> <profile>", name),
	}
	c, _, code, ok := a.resolveName(sp, "", func(string) (candidate, bool) { return candidate{}, false })
	if !ok {
		return "", code, false
	}
	return c.Key, 0, true
}

// addLink links key to profile and says what it did and what looks wrong about it:
// an exact key with no registered repo yet, or a pattern that now overlaps another
// one for some repo (D-13, D-17).
func (a *App) addLink(key, profile string) int {
	store := a.profileStore()
	previous, err := store.AddLink(key, profile)
	if err != nil {
		return a.linkFailure("link", a.missingHint(err))
	}
	line := fmt.Sprintf("linked %s -> %s", matcher.Sanitize(key), matcher.Sanitize(profile))
	switch {
	case previous == profile:
		line += " (already linked)"
	case previous != "":
		line += fmt.Sprintf(" (was %s)", matcher.Sanitize(previous))
	}
	fmt.Fprintln(a.Stderr, line)
	repos, truncated, err := a.listRepos()
	if err != nil {
		fmt.Fprintf(a.Stderr, "note: %s not checked against the registered repos: %s\n", matcher.Sanitize(key), repoNote(err))
		return 0
	}
	if !isGlob(key) {
		if !registered(repos, key) {
			if truncated {
				fmt.Fprintf(a.Stderr, "note: the repo list was cut short, so it is not known whether %s is registered\n", matcher.Sanitize(key))
			} else {
				fmt.Fprintf(a.Stderr, "no repo %s is registered (yet); the link waits for it\n", matcher.Sanitize(key))
			}
		}
		return 0
	}
	file, _, err := store.Load()
	if err != nil {
		return 0
	}
	for _, e := range repos {
		name := entryKey(e)
		exact, globs := matchLinks(file.Links, name)
		if exact != nil || len(globs) < 2 {
			continue
		}
		ours := false
		parts := make([]string, len(globs))
		for i, g := range globs {
			parts[i] = g.Repo
			ours = ours || g.Repo == key
		}
		if ours {
			fmt.Fprintf(a.Stderr, "%s now matches two links: %s; add an exact link (%s link %s <profile>)\n",
				matcher.Sanitize(name), matcher.Sanitize(strings.Join(parts, " and ")), a.name("review"), matcher.Sanitize(name))
		}
	}
	return 0
}

// registered reports whether a repo of this effective name is in the list.
func registered(repos []protocol.RepoListEntry, key string) bool {
	for _, e := range repos {
		if entryKey(e) == key {
			return true
		}
	}
	return false
}

// listLinks is `link ls`: every link in file order, under a header (D-01). A
// pattern is noted as a glob, and an exact key whose repo is not registered as
// dangling (it stays: a removed repo keeps its links, D-17); the note column is
// there only when some row has a note.
func (a *App) listLinks() int {
	file, warns, err := a.profileStore().Load()
	for _, w := range warns {
		fmt.Fprintf(a.Stderr, "%s link: %s\n", a.name(a.cmdID()), matcher.Sanitize(w))
	}
	if err != nil {
		return a.linkFailure("link", err)
	}
	if len(file.Links) == 0 {
		fmt.Fprintln(a.Stdout, "no rbt profile links")
		return 0
	}
	repos, truncated, listErr := a.listRepos()
	header := []string{"repo", "profile"}
	rows := make([][]string, 0, len(file.Links))
	for _, l := range file.Links {
		row := []string{l.Repo, l.Profile}
		switch {
		case isGlob(l.Repo):
			row = append(row, "glob")
		case listErr == nil && !truncated && !registered(repos, l.Repo):
			row = append(row, "dangling: no repo "+l.Repo)
		}
		if len(row) > 2 {
			header = []string{"repo", "profile", "note"}
		}
		rows = append(rows, row)
	}
	table.WriteBare(a.Stdout, header, rows)
	switch {
	case listErr != nil:
		fmt.Fprintf(a.Stderr, "note: links not checked against the registered repos: %s\n", repoNote(listErr))
	case truncated:
		fmt.Fprintln(a.Stderr, "note: the repo list was cut short, so dangling links are not marked")
	}
	return 0
}

// unlinkSpec is the one definition of `unlink`.
func unlinkSpec() addonsdk.CommandSpec {
	return addonsdk.CommandSpec{
		Sub: "unlink",
		Summary: "remove the link of this repo, or of the repo or pattern given;\n" +
			"without such a link, pick it from the links",
		Usage:    "unlink [<repo-or-pattern>]",
		Examples: []string{"unlink", "unlink p72", "unlink 'p7*'"},
		Flags:    pflag.NewFlagSet("unlink", pflag.ContinueOnError),
		MinArgs:  0,
		MaxArgs:  1,
	}
}

// runUnlink is `unlink`: it removes the exact link of the repo the working
// directory is in, or of the key given (a pattern is a key too). With no key and
// no exact link here, or a key that is not linked, it picks from the links,
// pre-filtered with the key (D-04, D-10); without a terminal that is exit 75.
func runUnlink(a *App, args []string) int {
	spec := unlinkSpec()
	rest, code, done := spec.Parse(a.Ctx, a.cmdID(), args, a.Stdout, a.Stderr)
	if done {
		return code
	}
	name := a.name(a.cmdID())
	file, warns, err := a.profileStore().Load()
	for _, w := range warns {
		fmt.Fprintf(a.Stderr, "%s unlink: %s\n", name, matcher.Sanitize(w))
	}
	if err != nil {
		return a.linkFailure("unlink", err)
	}
	exact := linkExact(file.Links)
	var typed string
	if len(rest) == 1 {
		typed = rest[0]
	} else if repo, _ := a.currentRepo(); repo != nil {
		if _, linked := exact(repoKey(repo)); linked {
			typed = repoKey(repo)
		}
	}
	cands := make([]candidate, 0, len(file.Links))
	for _, l := range file.Links {
		cands = append(cands, linkCand(l))
	}
	sp := pickSpec{
		Verb:   "unlink",
		Title:  fmt.Sprintf("%s unlink: which link?", name),
		Noun:   "rbt profile link for",
		Header: []string{"repo", "profile"},
		Cands:  cands,
		Empty:  fmt.Sprintf("no rbt profile links; see %s link", name),
	}
	c, _, code, ok := a.resolveName(sp, typed, exact)
	if !ok {
		return code
	}
	if err := a.profileStore().RemoveLink(c.Key); err != nil {
		if errors.Is(err, errNoSuchLink) {
			fmt.Fprintf(a.Stderr, "%s unlink: %s; see %s link ls\n", name, matcher.Sanitize(err.Error()), name)
			return 1
		}
		return a.linkFailure("unlink", err)
	}
	fmt.Fprintf(a.Stderr, "unlinked %s\n", matcher.Sanitize(c.Key))
	return 0
}

// linkCand is the picker candidate of one link: its key and its profile.
func linkCand(l Link) candidate {
	id := "l:" + l.Repo
	return candidate{ID: id, Key: l.Repo, Row: protocol.PickItem{
		ID:     id,
		Cells:  cleanAll(l.Repo, l.Profile),
		Search: cleanAll(l.Repo, l.Profile),
	}}
}

// linkExact finds the link whose key is exactly this one.
func linkExact(links []Link) func(string) (candidate, bool) {
	return func(s string) (candidate, bool) {
		for _, l := range links {
			if l.Repo == s {
				return linkCand(l), true
			}
		}
		return candidate{}, false
	}
}
