package rbtaddon

import (
	"errors"
	"fmt"
	"os"
	"regexp"
	"slices"
	"strings"

	"my-workspace/internal/formrun"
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
// (newBugID): it could never be passed back to the wrapper or recorded. A bug:
// prefix on an ID is stripped and an alias: one is refused (D-15).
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
	var ids []string
	for _, id := range splitBugIDs(value) {
		// An optional bug: prefix is stripped, as everywhere (D-15); an alias: one
		// names the other kind.
		name, kind := parseKindPrefix(id)
		if kind == kindAlias {
			return 0, fmt.Errorf("--bug takes a bug ID, but %s names an alias", matcher.Sanitize(id))
		}
		if name == "" {
			return 0, errors.New("--bug needs a bug ID")
		}
		if strings.HasPrefix(name, "-") {
			return 0, fmt.Errorf("--bug: %w", newBugID(name))
		}
		ids = append(ids, name)
	}
	if len(ids) == 0 {
		return 0, errors.New("--bug needs a bug ID")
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
// the verb, what was injected and the profile selection. Notes are stderr lines
// the wrapper prints with the profile line (an api_token that was not sent).
// Secret is the api_token when it was injected: it is in Argv for rbt and nowhere
// else, and every print of the plan shows it masked (D-28). The runner, the
// dry-run printer and the tests all read it.
type Plan struct {
	Argv     []string
	Verb     string
	Injected []Injection
	Sel      Selection
	Notes    []string
	Secret   string
	// Detected is every bug ID detection found for a new post, sent or not, in
	// order of first appearance: the save form after the post pre-fills its new-bug
	// field with them (D-24), and --dry-run reports them (D-25). DetectNote is
	// detection's line for --dry-run (only the branch name could be read).
	Detected   []detected
	DetectNote string
}

// mask is s with every occurrence of the plan's secret replaced by maskToken's
// "****". Over-masking a user's word that happens to hold the token is the safe
// direction.
func (p Plan) mask(s string) string {
	if p.Secret == "" {
		return s
	}
	return strings.ReplaceAll(s, p.Secret, maskToken(p.Secret))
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
//
// The profile's api_token (a gated field) never goes through the generic loop: rbt
// 0.6 has no --api-token, and a later rbt accepts it. It is sent as one
// `--api-token=TOKEN` token right after the profile's --server token, and only when
// that --server was injected (the token is bound to the profile's server,
// A-CR-01), the user did not type --api-token in any spelling, and the installed
// rbt says it accepts the option (rbtAcceptsAPIToken, asked only then, D-27).
// When it is not sent, Plan.Notes says why.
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
		// field injects f and reports whether it did.
		field := func(f fieldFlag) bool {
			// A wrapper-only field (bug_from_branch, bug_url) never reaches rbt, even
			// if a later rbt gains an option of the same name; a gated one (api_token)
			// has its own step, addToken.
			if f.own || f.gated || !p.isSet(f) {
				return false
			}
			spec, ok := optionByLong(verb, f.flag)
			if !ok || spec.Since != "0.6" || passed(verb, rest, spec.Dest) {
				return false
			}
			if f.boolean {
				add(f.flag)
			} else {
				add(f.flag + "=" + *p.strField(f.key))
			}
			return true
		}
		for _, f := range profileFields {
			injected := field(f)
			if f.key == "server" {
				pl.addToken(p, verb, rest, injected, addInjection)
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

// addToken is the api_token step of buildPlanWith (D-27): the token goes in through
// add when the profile has one, the verb takes --server in rbt 0.6, the user did
// not type --api-token, the wrapper itself injected the profile's own --server
// (serverInjected) and rbt accepts the option; when rbt does not, a note says it
// was not sent. rbt is asked about the verb being run (A-WR-06). A user without a
// token never makes rbt be asked.
//
// The token is bound to the profile's server (A-CR-01): without the profile's
// --server on the line, rbt talks to the server the user typed or the one the
// repository's .reviewboardrc names, and the token would go to that host. So a
// --server typed in any spelling, or a profile without a server, sends no token
// and rbt is not even asked; one note says why.
func (pl *Plan) addToken(p Profile, verb string, rest []string, serverInjected bool, add func(Injection)) {
	if p.APIToken == "" || userPassedAPIToken(rest) {
		return
	}
	spec, ok := optionByLong(verb, "--server")
	if !ok || spec.Since != "0.6" {
		return
	}
	if !serverInjected {
		why := "the profile has no server"
		if passed(verb, rest, spec.Dest) {
			why = "--server was typed"
		}
		pl.Notes = append(pl.Notes, fmt.Sprintf("api_token of rbt profile %s not sent: %s", matcher.Sanitize(p.Name), why))
		return
	}
	// A failed check is a no here (fail closed); only doctor tells them apart.
	if ok, _ := rbtAcceptsAPIToken(verb); !ok {
		pl.Notes = append(pl.Notes, fmt.Sprintf("api_token of rbt profile %s not sent: this rbt does not accept --api-token", matcher.Sanitize(p.Name)))
		return
	}
	// The token travels in rbt's argv (A-WR-07, accepted and documented): while rbt
	// runs, /proc/<pid>/cmdline and ps show it to other local users unless /proc is
	// mounted with hidepid. A temporary 0600 .reviewboardrc holding only API_TOKEN,
	// found through RBTOOLS_CONFIG_PATH, would keep it out of argv, but that
	// transport is unverified for RBTools 0.7+ (research A1: no 0.7+ in any project
	// image) and 0.6 has no token at all. So the transport stays as it is until it
	// can be checked against a real 0.7+; doctor's ok line and the docs state the
	// risk, and the profile form's hidden field keeps the token off the profile
	// commands' own command line.
	add(Injection{Token: "--api-token=" + p.APIToken, Source: "profile " + p.Name})
	pl.Secret = p.APIToken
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
	var det detection
	if verb == "post" {
		det = a.detectForPost(sel, own, words)
		src := bugSources{Own: own.Bugs}
		for i, hit := range det.Auto {
			if i == 0 {
				src.Branch, src.BranchName = hit.ID, det.Branch
				continue
			}
			src.Checked = append(src.Checked, hit.ID)
		}
		// The other hits are asked about before rbt runs, on a terminal only and
		// never in a dry run (D-24, D-25).
		if len(det.Ask) > 0 && !own.DryRun {
			ids, code, stop := a.askDetected(det.Ask)
			if stop {
				return code
			}
			src.Checked = append(src.Checked, ids...)
		}
		words, bug = planBugs(words, src)
	}
	plan := buildPlanWith(verb, words, sel, bug)
	plan.Detected, plan.DetectNote = det.All, det.Note
	if own.DryRun {
		return a.printDryRun(plan)
	}
	a.announce(plan)
	return a.runPlan(plan)
}

// detection is what detectForPost found for one new post. All is every ID in order
// of first appearance; Auto is the hit sent without asking (a lone ID from the
// profile's own patterns in the branch name: 04.3 D-14, splitDetected); Ask are
// the rest, which only a ticked checklist sends (D-24). Branch is the
// branch name that was read. Note is a line for --dry-run when the commits could
// not be read (no base branch resolved), "" otherwise.
type detection struct {
	All, Auto, Ask []detected
	Note           string
	Branch         string
}

// scanForPost reads the git facts detection works on: the branch name and the
// commits since the base, or the branch name alone when branchOnly; a variable so
// host tests never run git against the developer's checkout.
var scanForPost = func(trackingBranch string, branchOnly bool) gitScan {
	if branchOnly {
		return scanGitBranch()
	}
	return scanGitForBugs(trackingBranch)
}

// typedRangeNote is detection's --dry-run line when the post line chooses its own
// diff, so only the branch name was read (A-WR-08); it is shown only when the
// branch name gave an ID.
const typedRangeNote = "bug detection read the branch name only: the post line names its revisions"

// typedRange reports whether the words after post choose the diff themselves: a
// revision (any free argument, as rbt's argparse reads the line), or
// --tracking-branch, --parent or --revision-range in any spelling. The commit scan
// reads merge-base..HEAD, which may then hold commits that are not in the posted
// diff, and ticking one of their IDs would close an unrelated bug (A-WR-08).
func typedRange(words []string) bool {
	for _, dest := range []string{"tracking", "parent_branch", "revision_range"} {
		if passed("post", words, dest) {
			return true
		}
	}
	return slices.ContainsFunc(scan("post", words), func(t scanned) bool { return t.Kind == tokPositional })
}

// detectForPost finds the bug IDs of a new post (D-20..D-24, D-34). It finds
// nothing, and git is not even asked, unless an rbt profile is selected, the
// profile does not set bug_detect: off, and the user has given no bug ID of any
// kind: no --bug, no --no-bugs, and none of --bugs-closed, -r or -u in the words
// after the verb in any spelling. passed() is wider than the option scan on
// purpose: never add a bug next to one the user mentioned, and never to an update
// of an existing request. A help call (-h, --help) is skipped too. update builds
// its own plan and never calls this.
//
// Otherwise the branch and the commits since the base (the profile's tracking
// branch first) are scanned and matched with the profile's patterns, or the
// built-in default when it sets none. When the line chooses its own diff
// (typedRange: revisions, --tracking-branch, --parent, --revision-range), only the
// branch name is read (A-WR-08). A profile pattern that does not compile, as
// after a hand edit, is ignored with one line and the post goes on (doctor names
// it).
func (a *App) detectForPost(sel Selection, own ownFlags, words []string) detection {
	// A help call (post -h, post --help) posts nothing, so it is never asked about.
	if sel.Profile == nil || !sel.Profile.detectOn() || own.NoBugs || len(own.Bugs) > 0 ||
		helpAsked(slices.Concat([]string{"rbt", "post"}, words)) {
		return detection{}
	}
	for _, dest := range []string{"bugs_closed", "rid", "update"} {
		if passed("post", words, dest) {
			return detection{}
		}
	}
	p := sel.Profile
	ps := p.effectivePatterns()
	a.warnBadPatterns(*p, ps)
	branchOnly := typedRange(words)
	gs := scanForPost(p.TrackingBranch, branchOnly)
	if branchOnly {
		gs.Base, gs.Commits = "", nil
	}
	d := detection{All: detectBugs(ps, gs), Branch: gs.Branch}
	d.Auto, d.Ask = splitDetected(d.All)
	switch {
	case branchOnly:
		// Said only next to a report, so a user without bugs still sees nothing
		// new (04.3 D-16).
		if len(d.All) > 0 {
			d.Note = typedRangeNote
		}
	case gs.Branch != "" && gs.Base == "":
		d.Note = "bug detection read the branch name only: no base branch to read commits from (set tracking_branch in the rbt profile)"
	}
	return d
}

// splitDetected splits the hits of one detection into the ones sent without
// asking and the ones the checklist asks about (D-24). Only a lone ID is sent
// without asking, and only when it is a hit of the profile's own patterns in the
// branch name (04.3 D-14 sent one ID). As soon as a second ID turns up, from the
// commits or from the branch name itself, every ID is asked about, the branch
// ones ticked (A-WR-04), so a second match is never sent unseen.
func splitDetected(all []detected) (auto, ask []detected) {
	if len(all) == 1 && all[0].ByProfile && all[0].FromBranch {
		return all, nil
	}
	return nil, all
}

// askDetected shows the pre-post checklist for the hits in ask, when a terminal
// can be opened, and returns the IDs the user ticked: none without a terminal (D-24),
// after Esc, or when the checklist cannot run (said in one line; the post goes on).
// Ctrl-C aborts the post (A-WR-05): stop is true and code is 130, so rbt never
// runs and no review request is created. A signal while it is open stops the
// wrapper before rbt runs too: code is 128 plus the signal (exitForSignal normally
// ends the process first). Only IDs that were offered come back.
func (a *App) askDetected(ask []detected) (ids []string, code int, stop bool) {
	tty, err := openTTY()
	if err != nil {
		return nil, 0, false
	}
	defer tty.Close()
	items := make([]detectItem, len(ask))
	for i, hit := range ask {
		items[i] = detectItem{ID: hit.ID, Label: hit.ID + "   (" + hit.Source + ")", Ticked: hit.FromBranch}
	}
	interruptName = a.name("rbt")
	got, err := runDetectPrompt(tty, detectTitle, items)
	var interrupted *formrun.InterruptedError
	if errors.As(err, &interrupted) {
		return nil, signalStatus(interrupted.Signal), true
	}
	if errors.Is(err, errDetectAborted) || errors.Is(err, formrun.ErrFormAborted) {
		return nil, 130, true
	}
	if err != nil {
		fmt.Fprintf(a.Stderr, "could not ask about the detected bug IDs: %v; posting without them\n", err)
		return nil, 0, false
	}
	for _, id := range got {
		offered := slices.ContainsFunc(ask, func(d detected) bool { return d.ID == id })
		if offered && !slices.Contains(ids, id) {
			ids = append(ids, id)
		}
	}
	return ids, 0, false
}

// warnBadPatterns prints one line for each pattern of ps that does not compile
// (detectBugs skips it). The old bug_from_branch keeps its own wording.
func (a *App) warnBadPatterns(p Profile, ps []BugPattern) {
	for i, bp := range ps[:min(len(ps), maxBugPatterns)] {
		if _, err := compileBugPatterns([]BugPattern{bp}); err == nil {
			continue
		}
		what := fmt.Sprintf("bug pattern %d is not valid", i+1)
		if len(p.BugPatterns) == 0 {
			what = "bug_from_branch is not a valid regular expression"
		}
		fmt.Fprintf(a.Stderr, "rbt profile %s: %s; ignored (see %s doctor)\n", matcher.Sanitize(p.Name), what, a.name("review"))
	}
}

// announce prints the one stderr line that says which profile the call uses
// (D-09), or that none does (D-14, D-08), then the plan's notes (an api_token that
// was not sent). A verb that has no profile option, a flags-only call and a word
// rbt does not know print nothing.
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
	for _, n := range p.Notes {
		fmt.Fprintln(a.Stderr, p.mask(n))
	}
}

// printDryRun shows the call and does not run it (WRAP-05, D-10): the profile
// line, then on stdout the exact command line as one copy-pasteable line (every
// word through shellarg.Quote, valid in bash, zsh and fish), then on stderr one
// `injected:` line per injected token. It runs nothing and works without rbt
// installed, and it exits 0; only a profile with an api_token asks rbt (once a
// day, cached) whether it takes --api-token, so the line shows what would be sent.
// The token is shown as `--api-token=****` on both streams, never as itself
// (D-28): the masked word is printed as it is, not quoted, because it is a
// placeholder and not something to paste.
//
// A token the user typed is masked the same way (A-IN-04): in every spelling
// userPassedAPIToken recognises before a bare --, the =value or the next word is
// shown as ****.
func (a *App) printDryRun(p Plan) int {
	a.announce(p)
	words := make([]string, len(p.Argv))
	maskNext, ended := false, false
	for i, w := range p.Argv {
		switch {
		case maskNext:
			words[i], maskNext = maskToken(w), false
			if words[i] == "" {
				words[i] = QuoteWord(w)
			}
			continue
		case i > 0 && w == "--":
			ended = true
		case i > 0 && !ended && userPassedAPIToken([]string{w}):
			if name, value, ok := strings.Cut(w, "="); ok {
				words[i] = name + "=" + maskToken(value)
			} else {
				words[i], maskNext = w, true
			}
			continue
		}
		if p.Secret != "" && w == "--api-token="+p.Secret {
			words[i] = p.mask(w)
			continue
		}
		words[i] = QuoteWord(p.mask(w))
	}
	fmt.Fprintln(a.Stdout, strings.Join(words, " "))
	for _, in := range p.Injected {
		fmt.Fprintf(a.Stderr, "injected: %s (%s)\n", p.mask(in.Token), in.Source)
	}
	a.printDetected(p)
	return 0
}

// printDetected is the dry run's detection report (D-25): one `detected:` line per
// ID with where it was found, then the IDs a terminal would be asked about (the
// branch hits marked ticked), then detection's note. A hit sent without asking
// (splitDetected) is in the planned argv and not in the would-ask line.
func (a *App) printDetected(p Plan) {
	var ask []string
	auto, _ := splitDetected(p.Detected)
	for _, d := range p.Detected {
		id := matcher.Sanitize(d.ID)
		fmt.Fprintf(a.Stderr, "detected: %s (%s)\n", id, d.Source)
		if len(auto) > 0 {
			continue
		}
		if d.FromBranch {
			id += " (ticked)"
		}
		ask = append(ask, id)
	}
	if len(ask) > 0 {
		fmt.Fprintf(a.Stderr, "would ask: %s\n", strings.Join(ask, ", "))
	}
	if p.DetectNote != "" {
		fmt.Fprintln(a.Stderr, p.DetectNote)
	}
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
		fmt.Fprintf(a.Stderr, "%s: cannot run rbt: %s\n", a.name("rbt"), p.mask(err.Error()))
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
