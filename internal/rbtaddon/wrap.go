package rbtaddon

import (
	"errors"
	"fmt"
	"os"
	"regexp"
	"slices"
	"strings"

	"my-workspace/internal/matcher"
	"my-workspace/internal/shellarg"
)

// This file is the wrapper's own work around one rbt call: peel off the wrapper's
// flags, pick the profile, build the one argv real rbt will get (injecting each
// profile option only where rbt 0.6 accepts it and never over what the user typed),
// and either show it (--dry-run) or run it. The argv is a []string end to end, so a
// stored value can never become a second word.

// ownFlags are the wrapper's own flags (D-04): --dry-run, --no-profile and
// --profile NAME (-P NAME). They are removed before rbt sees the line. Tokens are
// the removed words in the order they were found, for a wrapper verb that wants to
// see them. Bugs are the IDs of the repeatable --bug flag (D-09), which only the
// verb post takes: rbt 0.6 reads --bug as a prefix of its own --bugs-closed, so the
// wrapper takes the word first and sends one merged --bugs-closed instead. NoBugs is
// --no-bugs (D-10), also post's only: it asks the wrapper not to fill bug IDs in by
// itself (from a record or the branch). IDs the user passes explicitly always go
// through, and rbt never sees the word.
type ownFlags struct {
	DryRun, NoProfile bool
	Profile           string
	Tokens            []string
	Bugs              []string
	NoBugs            bool
}

// take recognises the own flag at args[i] and returns how many tokens it used (0
// when args[i] is not one). A --profile without a name is an error.
func (o *ownFlags) take(args []string, i int) (int, error) {
	tok := args[i]
	n := 0
	switch {
	case tok == "--dry-run":
		o.DryRun, n = true, 1
	case tok == "--no-profile":
		o.NoProfile, n = true, 1
	case tok == "--profile" || tok == "-P":
		if i+1 >= len(args) || args[i+1] == "" || strings.HasPrefix(args[i+1], "-") {
			return 0, fmt.Errorf("%s needs a profile name", tok)
		}
		o.Profile, n = args[i+1], 2
	case strings.HasPrefix(tok, "--profile="):
		if tok == "--profile=" {
			return 0, errors.New("--profile needs a profile name")
		}
		o.Profile, n = strings.TrimPrefix(tok, "--profile="), 1
	case strings.HasPrefix(tok, "-P") && len(tok) > 2:
		o.Profile, n = tok[2:], 1
	}
	if n > 0 {
		o.Tokens = append(o.Tokens, args[i:i+n]...)
	}
	return n, nil
}

// takeBug recognises the wrapper's --bug ID (two words), --bug=ID (one word) or
// --no-bugs at args[i] and returns how many tokens it used (0 when args[i] is not one). The value
// may be a comma or space list. A --bug without a usable ID is an error, shaped like
// the --profile refusal: the space form needs a next word that is not empty and does
// not start with "-". An ID that starts with "-" is refused in the =-form too
// (newBugID): it could never be passed back to the wrapper or recorded.
func (o *ownFlags) takeBug(args []string, i int) (int, error) {
	tok := args[i]
	var value string
	n := 0
	switch {
	case tok == "--no-bugs":
		o.NoBugs = true
		o.Tokens = append(o.Tokens, tok)
		return 1, nil
	case tok == "--bug":
		if i+1 >= len(args) || args[i+1] == "" || strings.HasPrefix(args[i+1], "-") {
			return 0, errors.New("--bug needs a bug ID")
		}
		value, n = args[i+1], 2
	case strings.HasPrefix(tok, "--bug="):
		value, n = strings.TrimPrefix(tok, "--bug="), 1
	default:
		return 0, nil
	}
	ids := splitBugIDs(value)
	if len(ids) == 0 {
		return 0, errors.New("--bug needs a bug ID")
	}
	for _, id := range ids {
		if strings.HasPrefix(id, "-") {
			return 0, fmt.Errorf("--bug: %w", newBugID(id))
		}
	}
	o.Bugs = append(o.Bugs, ids...)
	o.Tokens = append(o.Tokens, args[i:i+n]...)
	return n, nil
}

// splitOwnFlags removes the wrapper's own flags from args and returns them with
// the rest. It looks in two places only: before the verb, and in the option region
// after an rbt verb (the tokens up to the first free argument or a bare --, with
// the values of value-taking rbt options skipped, as rbt's argparse reads them).
// After the first free argument the words are rbt's own free arguments and stay.
// A wrapper verb and a word rbt does not know keep everything after the verb, so
// a verb's own flags and an `rbt-<word>` program's flags are never taken.
func splitOwnFlags(args []string) (ownFlags, []string, error) {
	var o ownFlags
	i := 0
	for i < len(args) {
		n, err := o.take(args, i)
		if err != nil {
			return o, nil, err
		}
		if n == 0 {
			break
		}
		i += n
	}
	if i >= len(args) {
		return o, nil, nil
	}
	verb := args[i]
	if strings.HasPrefix(verb, "-") {
		return o, slices.Clone(args[i:]), nil
	}
	rest := []string{verb}
	i++
	if _, own := findSubcommand(verb); own || !isRbtVerb(verb) {
		return o, append(rest, args[i:]...), nil
	}
	p := parserFor(verb)
	for i < len(args) {
		tok := args[i]
		if tok == "--" {
			break
		}
		n, err := o.take(args, i)
		if err != nil {
			return o, nil, err
		}
		if n > 0 {
			i += n
			continue
		}
		// --bug is a unique prefix of post's --bugs-closed, so it must be looked at
		// before classify turns it into rbt's option (RESEARCH Pitfall 1).
		if verb == "post" {
			n, err := o.takeBug(args, i)
			if err != nil {
				return o, nil, err
			}
			if n > 0 {
				i += n
				continue
			}
		}
		c := p.classify(tok)
		if !c.opt || c.ambiguous {
			break
		}
		rest = append(rest, tok)
		i++
		if c.ref != nil && i < len(args) && takesNext(p, c, args[i]) {
			rest = append(rest, args[i])
			i++
		}
	}
	return o, append(rest, args[i:]...), nil
}

// takesNext reports whether the option token c reads next as its value: the option
// (the last of a bundle) takes a value, none is attached, and, for an optional
// value, next is one of the allowed choices.
func takesNext(p *verbParser, c classified, next string) bool {
	w := p.walk(c)
	if !w.ok || w.explicit != nil || len(w.refs) == 0 {
		return false
	}
	spec := w.refs[len(w.refs)-1].spec
	switch spec.Takes {
	case takesValue:
		return true
	case takesOptional:
		return slices.Contains(spec.Choices, next)
	}
	return false
}

// Injection is one token the wrapper added and where it came from.
type Injection struct{ Token, Source string }

// Plan is everything one rbt call is: the argv real rbt gets (Argv[0] is "rbt"),
// the verb, what was injected and the profile selection. The runner, the dry-run
// printer and the tests all read it.
type Plan struct {
	Argv     []string
	Verb     string
	Injected []Injection
	Sel      Selection
	Notes    []string
	Secret   string
}

// buildPlan builds the argv for verb with the words the user typed after it
// (rest). For an rbt verb and a selected profile, each profile option that
// rbt 0.6 accepts for the verb, and that the user has not already passed in any
// spelling, is inserted as one `--option=value` token (a bare `--flag` for a
// boolean that is true) right after the verb, never at the end: after the first
// free argument rbt reads options as free arguments (F10). Extras follow, for
// every verb whose table lists the option. The user's words keep their order and
// content.
func buildPlan(verb string, rest []string, sel Selection) Plan {
	return buildPlanWith(verb, rest, sel, nil)
}

// buildPlanWith is buildPlan with the one bug token the wrapper adds (D-09), when
// bug is not nil. The token goes after the profile's field tokens and before its
// extras, so an extra --bugs-closed is seen as already passed and never doubles up
// (rbt keeps only the last --bugs-closed). It is recorded in Plan.Injected like
// every added token, so the user's part of the argv is still Argv[2+len(Injected):].
func buildPlanWith(verb string, rest []string, sel Selection, bug *Injection) Plan {
	pl := Plan{Verb: verb, Sel: sel}
	var tokens []string
	addInjection := func(in Injection) {
		pl.Injected = append(pl.Injected, in)
		tokens = append(tokens, in.Token)
	}
	profile := sel.Profile != nil && isRbtVerb(verb)
	var p Profile
	if profile {
		p = *sel.Profile
		add := func(tok string) { addInjection(Injection{Token: tok, Source: "profile " + p.Name}) }
		for _, f := range profileFields {
			// A wrapper-only field (bug_from_branch, bug_url) never reaches rbt, even
			// if a later rbt gains an option of the same name.
			if f.own || !p.isSet(f) {
				continue
			}
			spec, ok := optionByLong(verb, f.flag)
			if !ok || spec.Since != "0.6" || passed(verb, rest, spec.Dest) {
				continue
			}
			if f.boolean {
				add(f.flag)
			} else {
				add(f.flag + "=" + *p.strField(f.key))
			}
		}
	}
	if bug != nil {
		addInjection(*bug)
	}
	if profile {
		for _, x := range p.Extra {
			name, _, _ := strings.Cut(x, "=")
			spec, ok := optionByLong(verb, name)
			if !ok || passed(verb, slices.Concat(tokens, rest), spec.Dest) {
				continue
			}
			addInjection(Injection{Token: x, Source: "profile " + p.Name})
		}
	}
	pl.Argv = slices.Concat([]string{"rbt", verb}, tokens, rest)
	return pl
}

// hasProfileOption reports whether the verb's rbt 0.6 table has at least one
// option a profile can set; only such a verb gets the profile line.
func hasProfileOption(verb string) bool {
	if !isRbtVerb(verb) {
		return false
	}
	for _, f := range profileFields {
		if f.own {
			continue
		}
		if spec, ok := optionByLong(verb, f.flag); ok && spec.Since == "0.6" {
			return true
		}
	}
	return false
}

// wrap is the rbt wrapper command after the recursion guard: the wrapper's own
// flags are split off, a wrapper verb runs, and everything else goes to real rbt
// with the selected profile's options added (D-01..D-04, D-07..D-10, D-14).
func (a *App) wrap(args []string) int {
	// The help words alone are the wrapper's to answer: real rbt's help plus what
	// the wrapper adds (D-01). `help <own verb>` is that verb's own help (D-02);
	// `help <rbt verb>` is real rbt's and goes through below.
	if len(args) == 1 && isHelpWord(args[0]) {
		return a.wrapperHelp(args[0])
	}
	if len(args) == 2 && args[0] == "help" {
		if sc, ok := findSubcommand(args[1]); ok {
			return sc.run(a, []string{"-h"})
		}
	}
	own, rest, err := splitOwnFlags(args)
	if err != nil {
		fmt.Fprintf(a.Stderr, "%s: %v\n", a.name("rbt"), err)
		fmt.Fprintf(a.Stderr, "usage: %s [--dry-run] [--no-profile] [--profile NAME] <verb> [args]\n", a.name("rbt"))
		return 2
	}
	// A flags-only call (rbt --version, rbt -h) is rbt's own business.
	if len(rest) > 0 && strings.HasPrefix(rest[0], "-") {
		if own.DryRun {
			return a.printDryRun(Plan{Argv: slices.Concat([]string{"rbt"}, rest)})
		}
		return a.passthrough(rest)
	}
	if len(rest) == 0 {
		if own.DryRun {
			return a.printDryRun(Plan{Argv: []string{"rbt"}})
		}
		return a.passthrough(nil)
	}
	if sc, ok := findSubcommand(rest[0]); ok {
		return sc.run(a, slices.Concat(own.Tokens, rest[1:]))
	}
	verb := rest[0]
	var sel Selection
	if isRbtVerb(verb) {
		sel, err = a.selectProfile(own)
		if err != nil {
			fmt.Fprintf(a.Stderr, "%s: %v\n", a.name("rbt"), err)
			return selectExit(err)
		}
	}
	words, bug := rest[1:], (*Injection)(nil)
	if verb == "post" {
		src := bugSources{Own: own.Bugs}
		src.Branch, src.BranchName = a.branchBugSource(sel, own, words)
		words, bug = planBugs(words, src)
	}
	plan := buildPlanWith(verb, words, sel, bug)
	if own.DryRun {
		return a.printDryRun(plan)
	}
	a.announce(plan)
	return a.runPlan(plan)
}

// branchBugSource is the opt-in branch source of a new post (D-14): the bug ID the
// selected profile's bug_from_branch finds in the current branch name, and that
// branch name. It finds nothing, and git is not even asked, unless the profile sets
// the rule and the user has given no bug ID of any kind: no --bug, no --no-bugs, and
// none of --bugs-closed, -r or -u in the words after the verb (passed() is wider
// than the option scan on purpose: never add a bug next to one the user mentioned,
// and never to an update of an existing request). A rule that does not compile, as
// after a hand edit, is ignored with one line and the post goes on unchanged.
// update builds its own plan and never calls this, so the branch is never used there.
func (a *App) branchBugSource(sel Selection, own ownFlags, words []string) (id, branch string) {
	if sel.Profile == nil || sel.Profile.BugFromBranch == "" || own.NoBugs || len(own.Bugs) > 0 {
		return "", ""
	}
	for _, dest := range []string{"bugs_closed", "rid", "update"} {
		if passed("post", words, dest) {
			return "", ""
		}
	}
	name := gitBranch()
	if name == "" {
		return "", ""
	}
	got, ok, err := branchBug(sel.Profile.BugFromBranch, name)
	if err != nil {
		fmt.Fprintf(a.Stderr, "rbt profile %s: bug_from_branch is not a valid regular expression; ignored (see %s doctor)\n",
			matcher.Sanitize(sel.Profile.Name), a.name("review"))
		return "", ""
	}
	if !ok {
		return "", ""
	}
	return got, name
}

// announce prints the one stderr line that says which profile the call uses
// (D-09), or that none does (D-14, D-08). A verb that has no profile option, a
// flags-only call and a word rbt does not know print nothing.
func (a *App) announce(p Plan) {
	if !hasProfileOption(p.Verb) {
		return
	}
	switch {
	case p.Sel.Profile != nil:
		fmt.Fprintf(a.Stderr, "%s rbt profile %s (%s)\n", a.Ctx.Symbols().Arrow, p.Sel.Profile.Name, p.Sel.Why)
	case p.Sel.Why == whyNoProfile:
		fmt.Fprintln(a.Stderr, "no rbt profile (--no-profile)")
	default:
		fmt.Fprintln(a.Stderr, "no rbt profile applies here")
	}
}

// printDryRun shows the call and does not run it (WRAP-05, D-10): the profile
// line, then on stdout the exact command line as one copy-pasteable line (every
// word through shellarg.Quote, valid in bash, zsh and fish), then on stderr one
// `injected:` line per injected token. It never looks for rbt, so it works
// without rbt installed, and it exits 0.
func (a *App) printDryRun(p Plan) int {
	a.announce(p)
	words := make([]string, len(p.Argv))
	for i, w := range p.Argv {
		words[i] = QuoteWord(w)
	}
	fmt.Fprintln(a.Stdout, strings.Join(words, " "))
	for _, in := range p.Injected {
		fmt.Fprintf(a.Stderr, "injected: %s (%s)\n", in.Token, in.Source)
	}
	return 0
}

var plainOptionName = regexp.MustCompile(`^--[a-z][a-z0-9-]*$`)

// QuoteWord is one word of the dry-run line. A `--option=value` word keeps its
// option name and quotes only the value, so the common line reads
// `--server=https://rb.example.com` and still pastes as one word in bash, zsh and
// fish: shellarg.Quote on the whole word would quote it because of the "=", which
// is only unsafe at the start of a word. A value that starts with "~" is left to
// quote the whole word, so no shell can expand it after the "=". Every other word
// goes through shellarg.Quote as it is.
func QuoteWord(w string) string {
	if name, val, ok := strings.Cut(w, "="); ok && plainOptionName.MatchString(name) && !strings.HasPrefix(val, "~") {
		return name + "=" + shellarg.Quote(val)
	}
	return shellarg.Quote(w)
}

// runChildFn is runChild(path, argv, env, tee); a test replaces it so no real rbt
// is started.
var runChildFn = runChild

// runPlan runs the plan's argv with real rbt. A call that has nothing to do
// afterwards is handed over as it always was (passthrough: exec, so rbt is the
// shell job). Two things make rbt a waited child instead: the verb post, whose
// stdout is piped to read the new review request id from (RBT-09, D-21), and a
// registered run hook that wants to run after this call. Only then, and only when
// rbt exits 0, the offer after a post and each hook run; the status returned is
// rbt's, always (SHELL-06).
func (a *App) runPlan(p Plan) int {
	tee := p.Verb == "post"
	var hooks []runHook
	for _, h := range runHooks {
		if h.Wants != nil && h.Wants(a, p) {
			hooks = append(hooks, h)
		}
	}
	if !tee && len(hooks) == 0 {
		return a.passthrough(p.Argv[1:])
	}
	path, err := findRealRbt()
	if err != nil {
		fmt.Fprintf(a.Stderr, "%s: rbt not found on PATH\n", a.name("rbt"))
		return 127
	}
	a.launched = true
	code, tail, err := runChildFn(path, p.Argv, append(os.Environ(), envWrapActive+"=1"), tee)
	if err != nil {
		fmt.Fprintf(a.Stderr, "%s: cannot run rbt: %v\n", a.name("rbt"), err)
		return 126
	}
	if code != 0 {
		return code
	}
	if tee {
		a.afterPost(p, tail)
	}
	for _, h := range hooks {
		if h.After != nil {
			h.After(a, p)
		}
	}
	return code
}
