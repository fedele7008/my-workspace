package rbtaddon

import (
	"fmt"
	"slices"
	"strconv"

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
			"no name, or one that names nothing or both kinds, picks it; " +
			"alias:/bug: forces the kind; a request filed under bugs also sends them (--bugs-closed; --no-bugs skips)",
		Usage: "update [<alias or bug>] [--bug ID]... [--no-bugs] [--dry-run] [--no-profile] [--profile NAME] [rbt post options] [revisions]",
		Examples: []string{
			"update p72-fix",
			"update JIRA-1234",
			"update bug:JIRA-1234",
			"update p72-fix --bug JIRA-1240 --dry-run",
		},
		Flags:   pflag.NewFlagSet("update", pflag.ContinueOnError),
		MinArgs: 0,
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

// runUpdate is `update [<alias or bug>] [rbt post options]`: it posts new changes
// to the review request the name resolves to (resolveUpdateTarget), as
// `rbt post -r <id>` with the active profile's options. With no name the picker
// chooses (D-04). It never uses -u (that would let rbt guess which request), and it
// refuses before rbt runs when the request belongs to another server than the call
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
	// The first other word is the name; none left means the picker chooses (D-04).
	var target string
	var after []string
	if i < len(args) {
		target, after = args[i], args[i+1:]
		if x := aliasArg(target); len(x) > 0 && x[0] == '-' {
			return spec.UsageError(a.Stderr, a.Ctx, a.cmdID(), fmt.Errorf("%q is not an alias or bug; the name comes first", matcher.Sanitize(x)))
		}
	}
	// The words after the name are rbt post's: its own flags are found the way the
	// wrapper finds them after the verb post.
	later, tail, err := splitOwnFlags(slices.Concat([]string{"post"}, after))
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
	rec, code, ok := a.resolveUpdateTarget(recs, target)
	if !ok {
		return code
	}
	return a.updateRecord(rec, own, rest)
}

// updateHits are the distinct requests a typed name names exactly, in this order:
// the request of the alias of that name (unless kind forces a bug), then the
// requests filed under the bug of that name (unless kind forces an alias).
func updateHits(recs Records, x, kind string) []Request {
	var hits []Request
	if kind != kindBug {
		if q, found := recs.byAlias(x); found {
			hits = append(hits, q)
		}
	}
	if kind != kindAlias {
		for _, q := range recs.under(x) {
			if !slices.ContainsFunc(hits, func(c Request) bool { return c.Alias == q.Alias }) {
				hits = append(hits, q)
			}
		}
	}
	return hits
}

// updateSections are the two sections of the update picker over cands (D-12): the
// requests under "review requests", the bugs under "bugs". keep names the kind a
// prefix forced ("" for both); only that section is sent.
func updateSections(cands []candidate, keep string) []protocol.PickSection {
	reqs := protocol.PickSection{Title: "review requests", Header: requestSectionHeader}
	bugs := protocol.PickSection{Title: "bugs", Header: bugSectionHeader}
	for _, c := range cands {
		if c.Kind == kindAlias {
			reqs.Items = append(reqs.Items, c.Row)
		} else {
			bugs.Items = append(bugs.Items, c.Row)
		}
	}
	switch keep {
	case kindAlias:
		return []protocol.PickSection{reqs}
	case kindBug:
		return []protocol.PickSection{bugs}
	}
	return []protocol.PickSection{reqs, bugs}
}

// resolveUpdateTarget finds the review request arg names (D-04, D-11, D-12, D-15):
// the request, or the exit code to end with. arg is read by nameArg, so a whole
// search line counts as its first field and an alias: or bug: prefix forces the
// kind. One distinct request (an alias, or a bug with one request) runs at once;
// a bug with several requests asks which of them in a flat picker. A name that is
// both an alias and a bug opens the picker with two sections, the alias's request
// under "review requests" and the bug under "bugs" (this replaces the flat list of
// 04.3). No name, or one that matches nothing, opens the picker over every request
// and bug, pre-filtered with the name; a forced kind keeps only its section. A
// picked bug then resolves its requests the same way. Without a terminal the
// picker exits 75 and nothing runs; with no requests at all the hint points at
// alias add (exit 1, as every pick with nothing to pick from).
func (a *App) resolveUpdateTarget(recs Records, arg string) (Request, int, bool) {
	name := a.name(a.cmdID())
	typed, kind, err := a.nameArg("update", arg, kindAlias, kindBug)
	if err != nil { // cannot happen: both kinds are accepted
		fmt.Fprintf(a.Stderr, "%s update: %s\n", name, err)
		return Request{}, 2, false
	}
	sp := pickSpec{Verb: "update", Empty: fmt.Sprintf("no review request aliases yet; see %s alias add", name)}
	if typed != "" {
		hits := updateHits(recs, typed, kind)
		_, isAlias := recs.byAlias(typed)
		isAlias = isAlias && kind != kindBug
		switch {
		case len(hits) == 1:
			return hits[0], 0, true
		case len(hits) > 1 && isAlias:
			// An alias and a bug of one name, holding different requests (D-12).
			q, _ := recs.byAlias(typed)
			bug, found := recs.bug(typed)
			if !found {
				bug = Bug{ID: typed}
			}
			sp.Cands = []candidate{aliasCand(q), bugCand(recs, bug)}
			sp.Sections = updateSections(sp.Cands, "")
			sp.Title = fmt.Sprintf("%s update: %s is an alias and a bug", name, matcher.Sanitize(typed))
			return a.pickUpdate(recs, sp, "")
		case len(hits) > 1:
			return a.updateBug(recs, typed)
		}
		if _, isBug := recs.bug(typed); isBug && kind != kindAlias {
			return a.updateBug(recs, typed)
		}
	}
	switch kind {
	case kindAlias:
		sp.Noun, sp.Title = "review request alias", name+" update: which review request?"
	case kindBug:
		sp.Noun, sp.Title = "bug", name+" update: which bug?"
	default:
		sp.Noun, sp.Title = "review request alias or bug", name+" update: which review request or bug?"
	}
	// With no request saved no bug has one either: nothing to pick from.
	if len(recs.Requests) > 0 {
		if kind != kindBug {
			for _, q := range recs.Requests {
				sp.Cands = append(sp.Cands, aliasCand(q))
			}
		}
		if kind != kindAlias {
			for _, b := range recs.Bugs {
				sp.Cands = append(sp.Cands, bugCand(recs, b))
			}
		}
		if kind == kindBug && len(sp.Cands) == 0 {
			sp.Empty = fmt.Sprintf("no bugs yet; see %s bug add", name)
		}
	}
	sp.Sections = updateSections(sp.Cands, kind)
	return a.pickUpdate(recs, sp, typed)
}

// pickUpdate asks the update picker sp, pre-filtered with typed, and resolves the
// answer: a request is the answer, a bug resolves its requests (updateBug).
func (a *App) pickUpdate(recs Records, sp pickSpec, typed string) (Request, int, bool) {
	noExact := func(string) (candidate, bool) { return candidate{}, false }
	c, _, code, ok := a.resolveName(sp, typed, noExact)
	if !ok {
		return Request{}, code, false
	}
	if c.Kind == kindBug {
		return a.updateBug(recs, c.Key)
	}
	if q, found := recs.byAlias(c.Key); found {
		return q, 0, true
	}
	fmt.Fprintf(a.Stderr, "%s update: the picker returned an unknown choice\n", a.name(a.cmdID()))
	return Request{}, 1, false
}

// updateBug resolves the requests filed under bugID: none is refused (exit 2), one
// is the answer, several are asked about in a flat picker titled "<ID> requests".
func (a *App) updateBug(recs Records, bugID string) (Request, int, bool) {
	name := a.name(a.cmdID())
	reqs := recs.under(bugID)
	switch len(reqs) {
	case 0:
		return Request{}, a.recFailure("update", refuse("bug %s has no review requests; see %s bug show %s", matcher.Sanitize(bugID), name, matcher.Sanitize(bugID))), false
	case 1:
		return reqs[0], 0, true
	}
	sp := pickSpec{
		Verb:   "update",
		Title:  matcher.Sanitize(bugID) + " requests",
		Header: requestSectionHeader,
	}
	for _, q := range reqs {
		sp.Cands = append(sp.Cands, aliasCand(q))
	}
	return a.pickUpdate(recs, sp, "")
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
