package rbtaddon

import (
	"errors"
	"fmt"
	"slices"
	"strconv"

	"github.com/spf13/pflag"

	"my-workspace/internal/matcher"
	"my-workspace/pkg/addonsdk"
)

func init() {
	register(subcommand{
		names:   []string{"update"},
		summary: "post new changes to the review request an alias names",
		run:     func(a *App, args []string) int { return a.runUpdate(args) },
		spec:    updateSpec,
	})
}

// updateSpec is the one definition of `update`: its help text. The words after the
// alias are rbt post's own, so there is no flag set to parse them with.
func updateSpec() addonsdk.CommandSpec {
	return addonsdk.CommandSpec{
		Sub:     "update",
		Summary: "post new changes to the review request an alias names, refused on any other server",
		Usage:   "update <alias> [--dry-run] [--no-profile] [--profile NAME] [rbt post options] [revisions]",
		Examples: []string{
			"update p72-fix",
			"update p72-fix --dry-run",
			"update p72-fix --summary 'second round' HEAD~2..HEAD",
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
// the exit code to end with.
func (a *App) resolveUpdateTarget(recs Records, arg string) (Request, int, bool) {
	name := a.name(a.cmdID())
	alias := aliasArg(arg)
	rec, found := recs.byAlias(alias)
	if !found {
		return Request{}, a.recFailure("update", refuse("no review request alias %s; see %s alias ls", matcher.Sanitize(alias), name)), false
	}
	return rec, 0, true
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

	// A --bug on the line was taken above, before or after the alias: it goes to rbt
	// as the one merged --bugs-closed, exactly as on a plain post, and is never
	// dropped here. Record and branch IDs are not filled in by this plan.
	words, bug := planBugs(slices.Concat([]string{"-r", strconv.Itoa(rec.ID)}, rest), bugSources{Own: own.Bugs})
	plan := buildPlanWith("post", words, sel, bug)
	if own.DryRun {
		return a.printDryRun(plan)
	}
	a.announce(plan)
	fmt.Fprintf(a.Stderr, "%s updating review request %d on %s (%s)\n", a.Ctx.Symbols().Arrow, rec.ID, matcher.Sanitize(rec.Server), matcher.Sanitize(rec.Alias))
	return a.runPlan(plan)
}
