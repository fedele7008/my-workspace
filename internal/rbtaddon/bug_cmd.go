package rbtaddon

import (
	"errors"
	"fmt"
	"io"
	"strconv"

	"github.com/spf13/pflag"

	"my-workspace/internal/matcher"
	"my-workspace/internal/table"
	"my-workspace/pkg/addonsdk"
)

func init() {
	register(subcommand{
		names:   []string{"bug"},
		summary: "bugs that hold review requests: add, ls, show, edit, rm",
		run:     runBug,
	})
}

// runBug is `review bug <add|ls|show|edit|rm> ...` (and `rbt bug ...`).
func runBug(a *App, args []string) int {
	name := a.name(a.cmdID())
	if len(args) == 0 {
		printBugOverview(a.Stderr, name)
		return 2
	}
	switch args[0] {
	case "-h", "--help", "help":
		printBugOverview(a.Stdout, name)
		return 0
	case "add":
		return runBugAdd(a, args[1:])
	case "ls":
		return runBugLs(a, args[1:])
	case "show":
		return runBugShow(a, args[1:])
	case "edit":
		return runBugEdit(a, args[1:])
	case "rm":
		return runBugRm(a, args[1:])
	}
	return a.groupUsage("bug", args[0])
}

func printBugOverview(w io.Writer, name string) {
	fmt.Fprintf(w, "usage: %s bug <add|ls|show|edit|rm> [args]\n\n", name)
	fmt.Fprintln(w, "sub-verbs:")
	fmt.Fprintf(w, "  %s bug add <id> [--title T]   record a bug that review requests are filed under\n", name)
	fmt.Fprintf(w, "  %s bug ls                     list the bugs and how many review requests each holds\n", name)
	fmt.Fprintf(w, "  %s bug show <id>              list the review requests filed under a bug\n", name)
	fmt.Fprintf(w, "  %s bug edit <id> [--title T]  change a bug's title or note\n", name)
	fmt.Fprintf(w, "  %s bug rm <id>                remove a bug; its review requests are kept\n", name)
}

// bugFields holds the values of the flags `bug add` and `bug edit` share.
type bugFields struct{ title, note string }

func bindBugFlags(fs *pflag.FlagSet, o *bugFields) {
	fs.StringVar(&o.title, "title", "", "what the bug is about")
	fs.StringVar(&o.note, "note", "", "a note kept with the bug")
}

// bugAddSpec is the one definition of `bug add`, its flags bound to o.
func bugAddSpec(o *bugFields) addonsdk.CommandSpec {
	fs := pflag.NewFlagSet("bug add", pflag.ContinueOnError)
	fs.SetInterspersed(true)
	bindBugFlags(fs, o)
	return addonsdk.CommandSpec{
		Sub:      "bug add",
		Summary:  "record a bug that review requests can be filed under",
		Usage:    "bug add <id> [--title T] [--note N]",
		Examples: []string{"bug add JIRA-1234 --title 'fix the thing'"},
		Flags:    fs,
		MinArgs:  1,
		MaxArgs:  1,
	}
}

func runBugAdd(a *App, args []string) int {
	var o bugFields
	spec := bugAddSpec(&o)
	rest, code, done := spec.Parse(a.Ctx, a.cmdID(), args, a.Stdout, a.Stderr)
	if done {
		return code
	}
	if err := a.recordStore().AddBug(Bug{ID: rest[0], Title: o.title, Note: o.note}); err != nil {
		return a.recFailure("bug add", err)
	}
	fmt.Fprintf(a.Stderr, "added bug %s\n", matcher.Sanitize(rest[0]))
	return 0
}

// runBugLs is `bug ls`: id, how many requests it holds, its title; file order.
func runBugLs(a *App, args []string) int {
	spec := addonsdk.CommandSpec{
		Sub:     "bug ls",
		Summary: "list the bugs with the number of review requests filed under each, in file order",
		Usage:   "bug ls",
		Flags:   pflag.NewFlagSet("bug ls", pflag.ContinueOnError),
		MaxArgs: 0,
	}
	if _, code, done := spec.Parse(a.Ctx, a.cmdID(), args, a.Stdout, a.Stderr); done {
		return code
	}
	recs, code, ok := a.loadRecords("bug ls")
	if !ok {
		return code
	}
	if len(recs.Bugs) == 0 {
		fmt.Fprintln(a.Stdout, "no bugs")
		return 0
	}
	link := a.bugLinker() // nil without a bug_url template: no link work at all
	rows := make([][]string, len(recs.Bugs))
	links := make([]string, len(recs.Bugs))
	anyLink := false
	for i, b := range recs.Bugs {
		rows[i] = []string{b.ID, strconv.Itoa(len(recs.under(b.ID))), b.Title}
		if link != nil {
			links[i] = link(b)
			anyLink = anyLink || links[i] != ""
		}
	}
	header := []string{"bug", "requests", "title"}
	if anyLink {
		header = append(header, "link")
		for i := range rows {
			rows[i] = append(rows[i], links[i])
		}
	}
	table.WriteBare(a.Stdout, header, rows)
	return 0
}

// runBugShow is `bug show <id>`: the requests filed under the bug, in the line
// format of `alias ls`.
func runBugShow(a *App, args []string) int {
	spec := addonsdk.CommandSpec{
		Sub:      "bug show",
		Summary:  "list the review requests filed under a bug",
		Usage:    "bug show <id>",
		Examples: []string{"bug show JIRA-1234"},
		Flags:    pflag.NewFlagSet("bug show", pflag.ContinueOnError),
		MinArgs:  1,
		MaxArgs:  1,
	}
	rest, code, done := spec.Parse(a.Ctx, a.cmdID(), args, a.Stdout, a.Stderr)
	if done {
		return code
	}
	recs, code, ok := a.loadRecords("bug show")
	if !ok {
		return code
	}
	id := matcher.Sanitize(rest[0])
	bug, found := recs.bug(rest[0])
	if !found {
		return a.recFailure("bug show", refuse("no bug %s; see %s bug ls", id, a.name(a.cmdID())))
	}
	reqs := recs.under(rest[0])
	if len(reqs) == 0 {
		fmt.Fprintf(a.Stdout, "no review requests under bug %s\n", id)
	} else {
		writeRequests(a.Stdout, reqs)
	}
	if link := a.bugLinker(); link != nil {
		if u := link(bug); u != "" {
			fmt.Fprintf(a.Stdout, "link: %s\n", matcher.Sanitize(u))
		}
	}
	return 0
}

// bugEditSpec is the one definition of `bug edit`, its flags bound to o.
func bugEditSpec(o *bugFields) addonsdk.CommandSpec {
	fs := pflag.NewFlagSet("bug edit", pflag.ContinueOnError)
	fs.SetInterspersed(true)
	bindBugFlags(fs, o)
	return addonsdk.CommandSpec{
		Sub:      "bug edit",
		Summary:  "change a bug's title or note; only the flags given change (an empty value removes one)",
		Usage:    "bug edit <id> [--title T] [--note N]",
		Examples: []string{"bug edit JIRA-1234 --title 'fix the other thing'"},
		Flags:    fs,
		MinArgs:  1,
		MaxArgs:  1,
	}
}

// runBugEdit is `bug edit <id> [flags]`: only the flags given change.
func runBugEdit(a *App, args []string) int {
	var o bugFields
	spec := bugEditSpec(&o)
	fs := spec.Flags
	rest, code, done := spec.Parse(a.Ctx, a.cmdID(), args, a.Stdout, a.Stderr)
	if done {
		return code
	}
	if fs.NFlag() == 0 {
		return spec.UsageError(a.Stderr, a.Ctx, a.cmdID(), errors.New("edit needs at least one of --title, --note"))
	}
	changed := false
	err := a.recordStore().UpdateBug(rest[0], func(b *Bug) error {
		before := *b
		if fs.Changed("title") {
			b.Title = o.title
		}
		if fs.Changed("note") {
			b.Note = o.note
		}
		changed = *b != before
		return nil
	})
	if err != nil {
		return a.recFailure("bug edit", err)
	}
	if !changed {
		fmt.Fprintf(a.Stderr, "bug %s is already as given\n", matcher.Sanitize(rest[0]))
		return 0
	}
	fmt.Fprintf(a.Stderr, "updated bug %s\n", matcher.Sanitize(rest[0]))
	return 0
}

// runBugRm is `bug rm <id>`: the bug goes, its review requests stay, and the
// message says how many have no bug left.
func runBugRm(a *App, args []string) int {
	spec := addonsdk.CommandSpec{
		Sub:      "bug rm",
		Summary:  "remove a bug; its review requests are kept (unfiled when no bug is left)",
		Usage:    "bug rm <id>",
		Examples: []string{"bug rm JIRA-1234"},
		Flags:    pflag.NewFlagSet("bug rm", pflag.ContinueOnError),
		MinArgs:  1,
		MaxArgs:  1,
	}
	rest, code, done := spec.Parse(a.Ctx, a.cmdID(), args, a.Stdout, a.Stderr)
	if done {
		return code
	}
	unfiled, err := a.recordStore().removeBug(rest[0])
	if err != nil {
		return a.recFailure("bug rm", err)
	}
	msg := "removed bug " + matcher.Sanitize(rest[0])
	switch {
	case unfiled == 1:
		msg += "; 1 review request is now unfiled"
	case unfiled > 1:
		msg += fmt.Sprintf("; %d review requests are now unfiled", unfiled)
	}
	fmt.Fprintln(a.Stderr, msg)
	return 0
}
