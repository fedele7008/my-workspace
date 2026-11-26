package rbtaddon

import (
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/spf13/pflag"

	"my-workspace/internal/matcher"
	"my-workspace/pkg/addonsdk"
	"my-workspace/pkg/protocol"
)

func init() {
	register(subcommand{
		names:   []string{"update"},
		summary: "post new changes to the review request an alias or bug names",
		run:     func(a *App, args []string) int { return a.runUpdate(args) },
		spec:    updateSpec,
	})
}

// updateSpec is the one definition of `update`: its help text. The words after the
// alias or bug are rbt post's own, so there is no flag set to parse them with.
func updateSpec() addonsdk.CommandSpec {
	return addonsdk.CommandSpec{
		Sub: "update",
		Summary: "post new changes to the review request an alias or bug names, refused on any other server; " +
			"a request filed under bugs also sends them (--bugs-closed; --no-bugs skips)",
		Usage: "update <alias or bug> [--bug ID]... [--no-bugs] [--dry-run] [--no-profile] [--profile NAME] [rbt post options] [revisions]",
		Examples: []string{
			"update p72-fix",
			"update JIRA-1234",
			"update p72-fix --bug JIRA-1240 --dry-run",
		},
		Flags:   pflag.NewFlagSet("update", pflag.ContinueOnError),
		MinArgs: 1,
		MaxArgs: -1,
	}
}

// userServer reads the --server the user put on the line the way rbt's argparse
// would: given is whether the line carries a --server in any spelling, value is
// the last one rbt reads as an option, and ok is false when the line mentions one
// that rbt would not read as the server (it sits after the first free argument, or
// has no value), so the server the call would reach cannot be told.
func userServer(rest []string) (value string, given, ok bool) {
	if !passed("post", rest, "server") {
		return "", false, true
	}
	p := parserFor("post")
	found := false
	for _, t := range scan("post", rest) {
		if t.Dest != "server" {
			continue
		}
		switch t.Kind {
		case tokValue:
			value, found = rest[t.Index], true
		case tokOption:
			if c := p.classify(rest[t.Index]); c.explicit != nil {
				value, found = *c.explicit, true
			}
		}
	}
	return value, true, found && value != ""
}

// mergeOwn adds the own flags found later in the line to those found earlier.
func mergeOwn(into *ownFlags, o ownFlags) {
	into.DryRun = into.DryRun || o.DryRun
	into.NoProfile = into.NoProfile || o.NoProfile
	if o.Profile != "" {
		into.Profile = o.Profile
	}
	into.Tokens = append(into.Tokens, o.Tokens...)
	into.Bugs = append(into.Bugs, o.Bugs...)
	into.NoBugs = into.NoBugs || o.NoBugs
}

// runUpdate is `update <alias> [rbt post options]`: it posts new changes to the
// review request the alias names, as `rbt post -r <id>` with the active profile's
// options. It never uses -u (that would let rbt guess which request), and it
// refuses before rbt runs when the alias belongs to another server than the call
// would reach, or when that server cannot be told (RBT-07, D-26, T-04-23).
func (a *App) runUpdate(args []string) int {
	spec := updateSpec()
	if len(args) == 1 && (args[0] == "-h" || args[0] == "--help" || addonsdk.HelpRequested(args)) {
		spec.WriteHelp(a.Stdout, a.Ctx, a.cmdID())
		return 0
	}
	name := a.name(a.cmdID())
	// The wrapper hands over the own flags it found before the verb first; a user of
	// the review command may type them there too.
	var own ownFlags
	i := 0
	for i < len(args) {
		n, err := own.take(args, i)
		if err == nil && n == 0 {
			n, err = own.takeBug(args, i)
		}
		if err != nil {
			fmt.Fprintf(a.Stderr, "%s update: %v\n", name, err)
			return 2
		}
		if n == 0 {
			break
		}
		i += n
	}
	if i >= len(args) {
		return spec.UsageError(a.Stderr, a.Ctx, a.cmdID(), errors.New("missing <alias>"))
	}
	alias := aliasArg(args[i])
	if len(alias) > 0 && alias[0] == '-' {
		return spec.UsageError(a.Stderr, a.Ctx, a.cmdID(), fmt.Errorf("%q is not an alias; the alias comes first", matcher.Sanitize(alias)))
	}
	// The words after the alias are rbt post's: its own flags are found the way the
	// wrapper finds them after the verb post.
	later, tail, err := splitOwnFlags(slices.Concat([]string{"post"}, args[i+1:]))
	if err != nil {
		fmt.Fprintf(a.Stderr, "%s update: %v\n", name, err)
		return 2
	}
	mergeOwn(&own, later)
	rest := tail[1:]

	recs, code, ok := a.loadRecords("update")
	if !ok {
		return code
	}
	rec, code, ok := a.resolveUpdateTarget(recs, args[i])
	if !ok {
		return code
	}
	return a.updateRecord(rec, own, rest)
}

// resolveUpdateTarget finds the review request arg names (D-11): the request, or
// the exit code to end with. An exact alias is the request it names; an exact bug ID
// is the requests filed under it. One request is the answer; several (an alias and a
// bug of one name, or a bug with several requests) are asked about with the core
// picker, and so is a name that matches nothing, pre-filtered with it. Without a
// terminal the picker exits 75 and nothing runs. A whole search result line is
// reduced to its alias first (aliasArg).
func (a *App) resolveUpdateTarget(recs Records, arg string) (Request, int, bool) {
	name := a.name(a.cmdID())
	x := aliasArg(arg)
	var cands []Request
	if q, found := recs.byAlias(x); found {
		cands = append(cands, q)
	}
	for _, q := range recs.under(x) {
		if !slices.ContainsFunc(cands, func(c Request) bool { return c.Alias == q.Alias }) {
			cands = append(cands, q)
		}
	}
	if len(cands) == 1 {
		return cands[0], 0, true
	}
	query := ""
	if len(cands) == 0 {
		if _, isBug := recs.bug(x); isBug {
			return Request{}, a.recFailure("update", refuse("bug %s has no review requests; see %s bug show %s", matcher.Sanitize(x), name, matcher.Sanitize(x))), false
		}
		if len(recs.Requests) == 0 {
			return Request{}, a.recFailure("update", refuse("no review request aliases yet; see %s alias add", name)), false
		}
		fmt.Fprintf(a.Stderr, "no review request alias or bug %s\n", matcher.Sanitize(x))
		cands, query = recs.Requests, x
	}
	rows := make([]protocol.PickItem, 0, len(cands))
	seen := map[string]bool{}
	for _, q := range cands {
		if row := requestRow(q); !seen[row.ID] {
			seen[row.ID] = true
			rows = append(rows, row)
		}
	}
	if len(rows) > protocol.PickMaxItems {
		fmt.Fprintf(a.Stderr, "%s update: showing the first %d of %d review requests\n", name, protocol.PickMaxItems, len(rows))
		rows = rows[:protocol.PickMaxItems]
	}
	id, code, ok := a.pickIn("update", protocol.PickRequest{
		Title:  name + " update: which review request?",
		Header: searchHeader,
		Items:  rows,
		Query:  query,
		Prompt: "> ",
	})
	if !ok {
		return Request{}, code, false
	}
	if alias, isReq := strings.CutPrefix(id, "r:"); isReq {
		if q, found := recs.byAlias(alias); found {
			return q, 0, true
		}
	}
	fmt.Fprintf(a.Stderr, "%s update: the picker returned an unknown choice\n", name)
	return Request{}, 1, false
}

// updateRecord posts new changes to rec: the server rule, the plan, then a dry run
// or the run. Whichever way rec was chosen, the server rule runs here (T-04.3-17).
func (a *App) updateRecord(rec Request, own ownFlags, rest []string) int {
	name := a.name(a.cmdID())
	alias := rec.Alias
	if passed("post", rest, "rid") || passed("post", rest, "update") {
		return a.recFailure("update", refuse("update sets -r itself; remove -r/-u from the arguments"))
	}

	sel, err := a.selectProfile(own)
	if err != nil {
		fmt.Fprintf(a.Stderr, "%s update: %s\n", name, matcher.Sanitize(err.Error()))
		return 2
	}
	effective, from := "", ""
	if v, given, readable := userServer(rest); given {
		if !readable {
			return a.recFailure("update", refuse("cannot tell which server %s would post to: --server must come before the revisions and carry a value", matcher.Sanitize(alias)))
		}
		effective, from = v, "--server on the line"
	} else if sel.Profile != nil && sel.Profile.Server != "" {
		effective, from = sel.Profile.Server, "the active rbt profile "+sel.Profile.Name
	}
	if effective == "" {
		hint := "no rbt profile applies here; pass --server URL"
		if sel.Profile != nil {
			hint = fmt.Sprintf("set server in rbt profile %s or pass --server", sel.Profile.Name)
		}
		return a.recFailure("update", refuse("cannot check the server for %s: %s", matcher.Sanitize(alias), hint))
	}
	if normServer(effective) != normServer(rec.Server) {
		return a.recFailure("update", refuse("%s belongs to %s (review request %d); %s posts to %s",
			matcher.Sanitize(alias), matcher.Sanitize(rec.Server), rec.ID, from, matcher.Sanitize(effective)))
	}

	// The record's bugs go to rbt too (D-12), unless --no-bugs. rbt splits a bug list
	// at a comma or a space, so a recorded ID holding either would arrive as two
	// bugs: it is not sent, and one line says so. A --bug on the line was taken
	// earlier, before or after the alias: it merges with the rest as on a plain post
	// and is never dropped here. The token is the =-form, so a recorded "-x" can
	// never become an option of its own (T-04.3-18).
	var recBugs []string
	if !own.NoBugs {
		for _, b := range rec.Bugs {
			if ids := splitBugIDs(b); len(ids) != 1 || ids[0] != b {
				fmt.Fprintf(a.Stderr, "not sending bug ID %s from %s: rbt would split it at the space or comma\n", matcher.Sanitize(b), matcher.Sanitize(rec.Alias))
				continue
			}
			recBugs = append(recBugs, b)
		}
	}
	words, bug := planBugs(slices.Concat([]string{"-r", strconv.Itoa(rec.ID)}, rest), bugSources{Own: own.Bugs, Record: recBugs, RecordAlias: rec.Alias})
	plan := buildPlanWith("post", words, sel, bug)
	if own.DryRun {
		return a.printDryRun(plan)
	}
	a.announce(plan)
	fmt.Fprintf(a.Stderr, "%s updating review request %d on %s (%s)\n", a.Ctx.Symbols().Arrow, rec.ID, matcher.Sanitize(rec.Server), matcher.Sanitize(rec.Alias))
	return a.runPlan(plan)
}
