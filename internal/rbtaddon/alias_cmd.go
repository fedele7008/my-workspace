package rbtaddon

import (
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/pflag"

	"my-workspace/internal/matcher"
	"my-workspace/pkg/addonsdk"
)

func init() {
	register(subcommand{
		names:   []string{"alias"},
		summary: "name review requests so `update` can post to them: add, ls, edit, rm",
		run:     runAlias,
	})
}

// recordStore is rbt.reviews.yaml in the config directory (not under the add-on's
// own file name: MW_ADDON_CONFIG names rbt.yaml). A call without MW_CONFIG_DIR
// uses the directory rbt.yaml is in, which is the same directory under the core.
func (a *App) recordStore() *RecordStore {
	dir := a.Ctx.ConfigDir
	if dir == "" && a.Ctx.AddonConfig != "" {
		dir = filepath.Dir(a.Ctx.AddonConfig)
	}
	if dir == "" {
		return &RecordStore{}
	}
	return &RecordStore{Path: filepath.Join(dir, recordsFile)}
}

// recFailure reports a failed record call under the user's command name and returns
// the exit code: 2 for what the user asked (a refused value, an alias that exists
// or does not), 1 for a file that cannot be read or written.
func (a *App) recFailure(verb string, err error) int {
	fmt.Fprintf(a.Stderr, "%s %s: %s\n", a.name(a.cmdID()), verb, matcher.Sanitize(err.Error()))
	var r *refusal
	if errors.As(err, &r) {
		return 2
	}
	return 1
}

// loadRecords reads the records and prints the file's warnings; ok is false (and
// the exit code set) when the file cannot be used.
func (a *App) loadRecords(verb string) (recs Records, code int, ok bool) {
	recs, warns, err := a.recordStore().Load()
	for _, w := range warns {
		fmt.Fprintf(a.Stderr, "%s %s: %s\n", a.name(a.cmdID()), verb, matcher.Sanitize(w))
	}
	if err != nil {
		return Records{}, a.recFailure(verb, err), false
	}
	return recs, 0, true
}

// noteCreatedBugs tells the user which bugs a call created because they were new.
func (a *App) noteCreatedBugs(created []string) {
	for _, id := range created {
		fmt.Fprintf(a.Stderr, "created bug %s (see %s bug edit)\n", matcher.Sanitize(id), a.name(a.cmdID()))
	}
}

// plural is "1 request" or "3 requests".
func plural(n int, one string) string {
	if n == 1 {
		return fmt.Sprintf("%d %s", n, one)
	}
	return fmt.Sprintf("%d %ss", n, one)
}

// writeRequests prints one line per request, in the order given: alias, #id,
// server, and its bugs or `unfiled`. Every recorded text is sanitised, because the
// file may have been edited by hand.
func writeRequests(w io.Writer, reqs []Request) {
	width := 0
	for _, q := range reqs {
		width = max(width, len(matcher.Sanitize(q.Alias)))
	}
	for _, q := range reqs {
		bugs := "unfiled"
		if len(q.Bugs) > 0 {
			clean := make([]string, len(q.Bugs))
			for i, b := range q.Bugs {
				clean[i] = matcher.Sanitize(b)
			}
			bugs = strings.Join(clean, ", ")
		}
		fmt.Fprintf(w, "%-*s  #%d  %s  %s\n", width, matcher.Sanitize(q.Alias), q.ID, matcher.Sanitize(q.Server), bugs)
	}
}

// runAlias is `review alias <add|ls|edit|rm> ...` (and `rbt alias ...`).
func runAlias(a *App, args []string) int {
	name := a.name(a.cmdID())
	if len(args) == 0 {
		printAliasOverview(a.Stderr, name)
		return 2
	}
	switch args[0] {
	case "-h", "--help", "help":
		printAliasOverview(a.Stdout, name)
		return 0
	case "add":
		return runAliasAdd(a, args[1:])
	case "ls":
		return runAliasLs(a, args[1:])
	case "edit":
		return runAliasEdit(a, args[1:])
	case "rm":
		return runAliasRm(a, args[1:])
	}
	fmt.Fprintf(a.Stderr, "%s alias %s: unknown sub-verb; run '%s alias -h' for the list\n", name, matcher.Sanitize(args[0]), name)
	return 2
}

func printAliasOverview(w io.Writer, name string) {
	fmt.Fprintf(w, "usage: %s alias <add|ls|edit|rm> [args]\n\n", name)
	fmt.Fprintln(w, "sub-verbs:")
	fmt.Fprintf(w, "  %s alias add <id> <alias> [--bug B] [--server URL]   name review request <id> so %s update <alias> can post to it\n", name, name)
	fmt.Fprintf(w, "  %s alias ls                                          list the aliases\n", name)
	fmt.Fprintf(w, "  %s alias edit <alias> [--alias NEW] [--bug B] ...    rename it or change the bugs it is filed under\n", name)
	fmt.Fprintf(w, "  %s alias rm <alias>                                  forget an alias (the review itself is untouched)\n", name)
}

// aliasAddOptions holds the values of `alias add`'s flags.
type aliasAddOptions struct {
	bugs         []string
	server, note string
}

func aliasAddSpec(o *aliasAddOptions) addonsdk.CommandSpec {
	fs := pflag.NewFlagSet("alias add", pflag.ContinueOnError)
	fs.SetInterspersed(true)
	fs.StringArrayVar(&o.bugs, "bug", nil, "file the request under this bug; repeat for more (a new bug is created)")
	fs.StringVar(&o.server, "server", "", "Review Board server URL (default: the server of the active rbt profile)")
	fs.StringVar(&o.note, "note", "", "a note kept with the alias")
	return addonsdk.CommandSpec{
		Sub:     "alias add",
		Summary: "name a review request so `update <alias>` can post to it, optionally filed under bugs",
		Usage:   "alias add <id> <alias> [--bug B]... [--server URL] [--note N]",
		Examples: []string{
			"alias add 4567 p72-fix --bug JIRA-1234",
			"alias add 4570 hotfix --server https://rb.example.com",
		},
		Flags:   fs,
		MinArgs: 2,
		MaxArgs: 2,
	}
}

// runAliasAdd is `alias add <id> <alias> [flags]`: it records review request <id>
// on a server under the alias. The server is --server, else the active rbt
// profile's; with neither it refuses, because an id means nothing without it.
func runAliasAdd(a *App, args []string) int {
	var o aliasAddOptions
	spec := aliasAddSpec(&o)
	rest, code, done := spec.Parse(a.Ctx, a.cmdID(), args, a.Stdout, a.Stderr)
	if done {
		return code
	}
	id, err := strconv.Atoi(rest[0])
	if err != nil || id <= 0 {
		return spec.UsageError(a.Stderr, a.Ctx, a.cmdID(), fmt.Errorf("%q is not a review request id: give a positive number", matcher.Sanitize(rest[0])))
	}
	q := Request{Alias: rest[1], ID: id, Bugs: o.bugs, Note: o.note, Created: time.Now().UTC()}
	switch {
	case o.server != "":
		q.Server, q.ServerSource = o.server, sourceFlag
	default:
		sel, err := a.selectProfile(ownFlags{})
		if err != nil {
			return a.recFailure("alias add", err)
		}
		if sel.Profile != nil && sel.Profile.Server != "" {
			q.Server, q.ServerSource = sel.Profile.Server, sourceProfile
		}
	}
	if q.Server == "" {
		return a.recFailure("alias add", refuse("no server known for review request %d: pass --server URL or set server in the rbt profile", id))
	}
	repo, note := a.currentRepo()
	if repo != nil {
		q.Repo = repoKey(repo)
	} else if note != "" && note != noteRepoOff {
		fmt.Fprintf(a.Stderr, "note: %s; the alias is recorded without a repo\n", note)
	}
	created, err := a.recordStore().addRequest(q)
	if err != nil {
		return a.recFailure("alias add", err)
	}
	a.noteCreatedBugs(created)
	fmt.Fprintf(a.Stderr, "recorded review request %d on %s as %s\n", q.ID, matcher.Sanitize(q.Server), q.Alias)
	return 0
}

// runAliasLs is `alias ls`: one line per request in file order.
func runAliasLs(a *App, args []string) int {
	spec := addonsdk.CommandSpec{
		Sub:     "alias ls",
		Summary: "list the review request aliases, in the order of rbt.reviews.yaml",
		Usage:   "alias ls",
		Flags:   pflag.NewFlagSet("alias ls", pflag.ContinueOnError),
		MaxArgs: 0,
	}
	if _, code, done := spec.Parse(a.Ctx, a.cmdID(), args, a.Stdout, a.Stderr); done {
		return code
	}
	recs, code, ok := a.loadRecords("alias ls")
	if !ok {
		return code
	}
	if len(recs.Requests) == 0 {
		fmt.Fprintln(a.Stdout, "no review request aliases")
		return 0
	}
	writeRequests(a.Stdout, recs.Requests)
	return 0
}

// aliasEditOptions holds the values of `alias edit`'s flags.
type aliasEditOptions struct {
	alias, note string
	bugs, drop  []string
	noBug       bool
}

func aliasEditSpec(o *aliasEditOptions) addonsdk.CommandSpec {
	fs := pflag.NewFlagSet("alias edit", pflag.ContinueOnError)
	fs.SetInterspersed(true)
	fs.StringVar(&o.alias, "alias", "", "rename the alias")
	fs.StringArrayVar(&o.bugs, "bug", nil, "also file the request under this bug; repeat for more (a new bug is created)")
	fs.StringArrayVar(&o.drop, "drop-bug", nil, "take the request out of this bug; repeat for more")
	fs.BoolVar(&o.noBug, "no-bug", false, "take the request out of every bug (with --bug: file it under exactly those)")
	fs.StringVar(&o.note, "note", "", "replace the note (an empty value removes it)")
	return addonsdk.CommandSpec{
		Sub:     "alias edit",
		Summary: "rename an alias or change the bugs it is filed under; only the flags given change",
		Usage:   "alias edit <alias> [--alias NEW] [--bug B]... [--drop-bug B]... [--no-bug] [--note N]",
		Examples: []string{
			"alias edit p72-fix --bug JIRA-9",
			"alias edit p72-fix --drop-bug JIRA-1234",
			"alias edit p72-fix --alias p72-second --no-bug",
		},
		Flags:   fs,
		MinArgs: 1,
		MaxArgs: 1,
	}
}

// runAliasEdit is `alias edit <alias> [flags]`: only the flags given change. The
// argument may be a whole search result line (the text from the first tab is
// ignored).
func runAliasEdit(a *App, args []string) int {
	var o aliasEditOptions
	spec := aliasEditSpec(&o)
	rest, code, done := spec.Parse(a.Ctx, a.cmdID(), args, a.Stdout, a.Stderr)
	if done {
		return code
	}
	fs := spec.Flags
	switch {
	case fs.NFlag() == 0:
		return spec.UsageError(a.Stderr, a.Ctx, a.cmdID(), errors.New("edit needs at least one of --alias, --bug, --drop-bug, --no-bug, --note"))
	case o.noBug && len(o.drop) > 0:
		return spec.UsageError(a.Stderr, a.Ctx, a.cmdID(), errors.New("--no-bug and --drop-bug cannot be combined"))
	}
	changed := false
	q, created, err := a.recordStore().updateRequest(aliasArg(rest[0]), func(q *Request) error {
		before := *q
		before.Bugs = slices.Clone(q.Bugs)
		if o.noBug {
			q.Bugs = nil
		}
		for _, b := range o.bugs {
			if !slices.Contains(q.Bugs, b) {
				q.Bugs = append(q.Bugs, b)
			}
		}
		q.Bugs = slices.DeleteFunc(q.Bugs, func(b string) bool { return slices.Contains(o.drop, b) })
		if fs.Changed("alias") {
			q.Alias = o.alias
		}
		if fs.Changed("note") {
			q.Note = o.note
		}
		changed = q.Alias != before.Alias || q.Note != before.Note || !slices.Equal(q.Bugs, before.Bugs)
		return nil
	})
	if err != nil {
		return a.recFailure("alias edit", err)
	}
	a.noteCreatedBugs(created)
	if !changed {
		fmt.Fprintf(a.Stderr, "review request alias %s is already as given\n", q.Alias)
		return 0
	}
	fmt.Fprintf(a.Stderr, "updated review request alias %s\n", q.Alias)
	return 0
}

// runAliasRm is `alias rm <alias>`: it forgets the alias. The review request on
// the server and the bugs it was filed under are untouched.
func runAliasRm(a *App, args []string) int {
	spec := addonsdk.CommandSpec{
		Sub:      "alias rm",
		Summary:  "forget an alias; the review itself and its bugs are untouched",
		Usage:    "alias rm <alias>",
		Examples: []string{"alias rm p72-fix"},
		Flags:    pflag.NewFlagSet("alias rm", pflag.ContinueOnError),
		MinArgs:  1,
		MaxArgs:  1,
	}
	rest, code, done := spec.Parse(a.Ctx, a.cmdID(), args, a.Stdout, a.Stderr)
	if done {
		return code
	}
	alias := aliasArg(rest[0])
	if err := a.recordStore().RemoveRequest(alias); err != nil {
		return a.recFailure("alias rm", err)
	}
	fmt.Fprintf(a.Stderr, "removed review request alias %s\n", matcher.Sanitize(alias))
	return 0
}
