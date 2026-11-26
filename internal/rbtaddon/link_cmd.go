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
		summary: "remove the link of this repo, or of the key given",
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
			"link ls lists the links (a profile named ls: link <repo> ls)",
		Usage: "link [<profile> | <repo-or-pattern> <profile>] | link ls",
		Examples: []string{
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

// runLink is `link`: `link ls` lists the links (so does `link` with no arguments,
// for now), one argument links the repo the working directory is in to that
// profile, two link the named repo or pattern. The first word ls is always the
// listing, so a profile named ls is linked with `link <repo> ls` (D-10).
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
	switch len(rest) {
	case 0:
		return a.listLinks()
	case 1:
		key, ok := a.hereKey("link", "<repo> <profile>")
		if !ok {
			return 2
		}
		return a.addLink(key, rest[0])
	}
	return a.addLink(rest[0], rest[1])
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
		Sub:      "unlink",
		Summary:  "remove the link of this repo, or of the repo or pattern given",
		Usage:    "unlink [<repo-or-pattern>]",
		Examples: []string{"unlink", "unlink p72", "unlink 'p7*'"},
		Flags:    pflag.NewFlagSet("unlink", pflag.ContinueOnError),
		MinArgs:  0,
		MaxArgs:  1,
	}
}

// runUnlink is `unlink`: it removes the exact link of the repo the working
// directory is in, or of the key given (a pattern is a key too). A key with no
// link exits 1.
func runUnlink(a *App, args []string) int {
	spec := unlinkSpec()
	rest, code, done := spec.Parse(a.Ctx, a.cmdID(), args, a.Stdout, a.Stderr)
	if done {
		return code
	}
	var key string
	if len(rest) == 1 {
		key = rest[0]
	} else {
		var ok bool
		if key, ok = a.hereKey("unlink", "<repo>"); !ok {
			return 2
		}
	}
	if err := a.profileStore().RemoveLink(key); err != nil {
		if errors.Is(err, errNoSuchLink) {
			fmt.Fprintf(a.Stderr, "%s unlink: %s; see %s link ls\n", a.name(a.cmdID()), matcher.Sanitize(err.Error()), a.name(a.cmdID()))
			return 1
		}
		return a.linkFailure("unlink", err)
	}
	fmt.Fprintf(a.Stderr, "unlinked %s\n", matcher.Sanitize(key))
	return 0
}
