package rbtaddon

import (
	"errors"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"

	"github.com/spf13/pflag"

	"my-workspace/internal/formrun"
	"my-workspace/internal/matcher"
	"my-workspace/internal/table"
	"my-workspace/pkg/addonsdk"
	"my-workspace/pkg/protocol"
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
	fmt.Fprintf(w, "  %s bug add [<id>] [--title T]   record a bug that review requests are filed under\n", name)
	fmt.Fprintf(w, "  %s bug ls                       list the bugs and how many review requests each holds\n", name)
	fmt.Fprintf(w, "  %s bug show [<id>]              list the review requests filed under a bug\n", name)
	fmt.Fprintf(w, "  %s bug edit [<id>] [--title T]  change a bug's title or note\n", name)
	fmt.Fprintf(w, "  %s bug rm [<id>]                remove a bug; its review requests are kept\n", name)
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
		Summary:  "record a bug that review requests can be filed under; with no ID on a terminal a form asks for it and the review requests to file it under",
		Usage:    "bug add [<id>] [--title T] [--note N]",
		Examples: []string{"bug add JIRA-1234 --title 'fix the thing'", "bug add"},
		Flags:    fs,
		MinArgs:  0,
		MaxArgs:  1,
	}
}

// runBugAdd is `bug add [<id>] [flags]`. With an ID it records the bug as given.
// With none, on a terminal the bug add form asks for it (bugAddByForm); without a
// terminal a missing ID is the usage error it always was.
func runBugAdd(a *App, args []string) int {
	var o bugFields
	spec := bugAddSpec(&o)
	rest, code, done := spec.Parse(a.Ctx, a.cmdID(), args, a.Stdout, a.Stderr)
	if done {
		return code
	}
	if len(rest) == 0 {
		return a.bugAddByForm(spec, o)
	}
	id, _, err := a.kindArg("bug add", rest[0], kindBug)
	if err != nil {
		return spec.UsageError(a.Stderr, a.Ctx, a.cmdID(), err)
	}
	if err := a.recordStore().AddBug(Bug{ID: id, Title: o.title, Note: o.note}); err != nil {
		return a.recFailure("bug add", err)
	}
	fmt.Fprintf(a.Stderr, "added bug %s\n", matcher.Sanitize(id))
	return 0
}

// bugAddByForm is `bug add` with no ID (D-06): on a terminal the form asks for
// the ID and the title and note not given as flags, then offers the saved review
// requests (file order) to file the new bug under; the bug and its filings are
// saved in one edit (addBugUnder). Esc saves nothing (exit 130). Without a
// terminal it is the missing-argument usage error (exit 2).
func (a *App) bugAddByForm(spec addonsdk.CommandSpec, o bugFields) int {
	tty, err := openTTY()
	if err != nil {
		return spec.UsageError(a.Stderr, a.Ctx, a.cmdID(), errors.New("missing <id>"))
	}
	defer tty.Close()
	recs, code, ok := a.loadRecords("bug add")
	if !ok {
		return code
	}
	fs := spec.Flags
	ans := bugAddAnswer{Title: o.title, Note: o.note, AskID: true, AskTitle: !fs.Changed("title"), AskNote: !fs.Changed("note")}
	if err := runBugAddForm(tty, "add a bug", recs.Requests, &ans); err != nil {
		var interrupted *formrun.InterruptedError
		if errors.Is(err, formrun.ErrFormCancelled) || errors.As(err, &interrupted) {
			fmt.Fprintln(a.Stderr, "nothing saved")
			return protocol.PickExitCancelled
		}
		fmt.Fprintf(a.Stderr, "%s bug add: %s\n", a.name(a.cmdID()), matcher.Sanitize(err.Error()))
		return 1
	}
	id, err := bugAddID(ans.ID)
	if err != nil {
		return a.recFailure("bug add", err)
	}
	b := Bug{ID: id, Title: ans.Title, Note: ans.Note}
	if ans.AskTitle {
		b.Title = strings.TrimSpace(b.Title)
	}
	if ans.AskNote {
		b.Note = strings.TrimSpace(b.Note)
	}
	if err := a.recordStore().addBugUnder(b, ans.Under); err != nil {
		return a.recFailure("bug add", err)
	}
	msg := "added bug " + matcher.Sanitize(id)
	if len(ans.Under) > 0 {
		var filed []string
		for _, alias := range ans.Under {
			if !slices.Contains(filed, alias) {
				filed = append(filed, alias)
			}
		}
		msg += " (filed: " + matcher.Sanitize(strings.Join(filed, ", ")) + ")"
	}
	fmt.Fprintln(a.Stderr, msg)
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

// runBugShow is `bug show [<id>]`: the requests filed under the bug, in the line
// format of `alias ls`. A missing or unknown bug is picked (D-04).
func runBugShow(a *App, args []string) int {
	spec := addonsdk.CommandSpec{
		Sub:      "bug show",
		Summary:  "list the review requests filed under a bug",
		Usage:    "bug show [<id>]",
		Examples: []string{"bug show JIRA-1234", "bug show"},
		Flags:    pflag.NewFlagSet("bug show", pflag.ContinueOnError),
		MinArgs:  0,
		MaxArgs:  1,
	}
	rest, code, done := spec.Parse(a.Ctx, a.cmdID(), args, a.Stdout, a.Stderr)
	if done {
		return code
	}
	typed, err := a.bugTyped("bug show", rest)
	if err != nil {
		return spec.UsageError(a.Stderr, a.Ctx, a.cmdID(), err)
	}
	recs, code, ok := a.loadRecords("bug show")
	if !ok {
		return code
	}
	c, _, code, ok := a.resolveName(a.bugPick("bug show", recs), typed, bugExact(recs, false))
	if !ok {
		return code
	}
	id := matcher.Sanitize(c.Key)
	bug, _ := recs.bug(c.Key)
	reqs := recs.under(c.Key)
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
		Usage:    "bug edit [<id>] [--title T] [--note N]",
		Examples: []string{"bug edit JIRA-1234 --title 'fix the other thing'", "bug edit --note 'blocked'"},
		Flags:    fs,
		MinArgs:  0,
		MaxArgs:  1,
	}
}

// runBugEdit is `bug edit [<id>] [flags]`: only the flags given change. A missing
// or unknown bug is picked (D-04).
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
	typed, err := a.bugTyped("bug edit", rest)
	if err != nil {
		return spec.UsageError(a.Stderr, a.Ctx, a.cmdID(), err)
	}
	recs, code, ok := a.loadRecords("bug edit")
	if !ok {
		return code
	}
	c, _, code, ok := a.resolveName(a.bugPick("bug edit", recs), typed, bugExact(recs, false))
	if !ok {
		return code
	}
	changed := false
	err = a.recordStore().UpdateBug(c.Key, func(b *Bug) error {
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
		fmt.Fprintf(a.Stderr, "bug %s is already as given\n", matcher.Sanitize(c.Key))
		return 0
	}
	fmt.Fprintf(a.Stderr, "updated bug %s\n", matcher.Sanitize(c.Key))
	return 0
}

// runBugRm is `bug rm [<id>]`: the bug goes, its review requests stay, and the
// message says how many have no bug left. A missing or unknown bug is picked
// (D-04); on a terminal it asks y/N first, whether the bug was typed or picked,
// and without one an exact ID is removed as before (D-08).
func runBugRm(a *App, args []string) int {
	spec := addonsdk.CommandSpec{
		Sub:      "bug rm",
		Summary:  "remove a bug (asks first on a terminal); its review requests are kept (unfiled when no bug is left)",
		Usage:    "bug rm [<id>]",
		Examples: []string{"bug rm JIRA-1234", "bug rm"},
		Flags:    pflag.NewFlagSet("bug rm", pflag.ContinueOnError),
		MinArgs:  0,
		MaxArgs:  1,
	}
	rest, code, done := spec.Parse(a.Ctx, a.cmdID(), args, a.Stdout, a.Stderr)
	if done {
		return code
	}
	typed, err := a.bugTyped("bug rm", rest)
	if err != nil {
		return spec.UsageError(a.Stderr, a.Ctx, a.cmdID(), err)
	}
	recs, code, ok := a.loadRecords("bug rm")
	if !ok {
		return code
	}
	c, picked, code, ok := a.resolveName(a.bugPick("bug rm", recs), typed, bugExact(recs, true))
	if !ok {
		return code
	}
	if proceed, code := a.confirmRemove(bugRmPrompt(c.Key, len(recs.under(c.Key))), picked); !proceed {
		return code
	}
	unfiled, err := a.recordStore().removeBug(c.Key)
	if err != nil {
		return a.recFailure("bug rm", err)
	}
	msg := "removed bug " + matcher.Sanitize(c.Key)
	switch {
	case unfiled == 1:
		msg += "; 1 review request is now unfiled"
	case unfiled > 1:
		msg += fmt.Sprintf("; %d review requests are now unfiled", unfiled)
	}
	fmt.Fprintln(a.Stderr, msg)
	return 0
}

// bugTyped is the bug ID typed to verb (a whole pick line and a bug: prefix are
// read as nameArg does), "" when none was given.
func (a *App) bugTyped(verb string, rest []string) (string, error) {
	if len(rest) == 0 {
		return "", nil
	}
	id, _, err := a.nameArg(verb, rest[0], kindBug)
	return id, err
}

// bugCand is the picker candidate of bug id: its ID, how many requests are filed
// under it, its title (the columns of bug ls).
func bugCand(recs Records, b Bug) candidate {
	row := protocol.PickItem{
		ID:     "b:" + b.ID,
		Cells:  cleanAll(b.ID, strconv.Itoa(len(recs.under(b.ID))), b.Title),
		Search: cleanAll(b.ID, b.Title, b.Note),
	}
	return candidate{ID: row.ID, Key: b.ID, Kind: kindBug, Row: row}
}

// bugPick is the bug picker of verb over every recorded bug.
func (a *App) bugPick(verb string, recs Records) pickSpec {
	name := a.name(a.cmdID())
	cands := make([]candidate, 0, len(recs.Bugs))
	for _, b := range recs.Bugs {
		cands = append(cands, bugCand(recs, b))
	}
	return pickSpec{
		Verb:   verb,
		Title:  fmt.Sprintf("%s %s: which bug?", name, verb),
		Noun:   "bug",
		Header: bugSectionHeader,
		Cands:  cands,
		Empty:  fmt.Sprintf("no bugs yet; see %s bug add", name),
	}
}

// bugExact finds the bug with exactly this ID. With referenced, a bug that only
// requests name (a hand-edited file) counts too, so bug rm can still take it out
// of them.
func bugExact(recs Records, referenced bool) func(string) (candidate, bool) {
	return func(s string) (candidate, bool) {
		if b, found := recs.bug(s); found {
			return bugCand(recs, b), true
		}
		if referenced && len(recs.under(s)) > 0 {
			return bugCand(recs, Bug{ID: s}), true
		}
		return candidate{}, false
	}
}

// bugRmPrompt is bug rm's question: the bug and what happens to its requests.
func bugRmPrompt(id string, n int) string {
	switch n {
	case 0:
		return fmt.Sprintf("remove bug %s (no review request is filed under it)? [y/N]", id)
	case 1:
		return fmt.Sprintf("remove bug %s (1 review request stays, unfiled if no bug is left)? [y/N]", id)
	}
	return fmt.Sprintf("remove bug %s (%d review requests stay, unfiled if no bug is left)? [y/N]", id, n)
}
