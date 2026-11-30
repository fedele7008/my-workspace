package rbtaddon

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"time"

	"charm.land/huh/v2"
	"github.com/charmbracelet/x/ansi"

	"my-workspace/internal/formrun"
	"my-workspace/internal/matcher"
)

// This file is the offer that follows a successful `rbt post` (RBT-09, D-21..D-23):
// the new review request is read from rbt's output and, on a terminal, one small
// form offers to save it under bugs and an alias. It runs after rbt has finished
// and never changes the status the wrapper returns.

// The seams of the offer: the controlling terminal, the form, and the branch name.
// Host tests replace them so no test touches a developer's terminal or repo.
var (
	// openTTY opens the controlling terminal; a terminal is available exactly when
	// it succeeds.
	openTTY = func() (*os.File, error) { return os.OpenFile("/dev/tty", os.O_RDWR, 0) }
	// runOfferForm asks the questions on tty and fills in the answers.
	runOfferForm = func(tty *os.File, title string, bugs []Bug, a *offerAnswer) error {
		return offerForm(tty, title, bugs, a)
	}
	// gitBranch is the branch checked out in the working directory, "" when there is
	// none (detached HEAD, not a repository, git missing or slow).
	gitBranch = currentBranch
	// runBugPrompt asks what a saved request should do with bug IDs its record does
	// not have: it returns one of the choices' values.
	runBugPrompt = func(tty *os.File, title string, choices []bugChoice) (string, error) {
		return bugPrompt(tty, title, choices)
	}
)

// bugChoice is one answer of the prompt about a saved request's new bugs.
type bugChoice struct{ Label, Value string }

// bugPrompt shows title and the choices on tty and returns the chosen value, the
// first choice when the user just presses Enter. It runs through formrun.RunFormWith,
// so keys typed ahead while rbt ran are discarded and never answer it, and Ctrl-Z
// is dropped. Esc, Ctrl-C and an interrupting signal are a cancel, which is "skip"
// (nothing changes); they never end the process, because rbt has already finished.
func bugPrompt(tty *os.File, title string, choices []bugChoice) (string, error) {
	if len(choices) == 0 {
		return "skip", nil
	}
	opts := make([]huh.Option[string], len(choices))
	for i, c := range choices {
		opts[i] = huh.NewOption(matcher.Sanitize(c.Label), c.Value)
	}
	value := choices[0].Value
	// The height is explicit, as in offerForm's checklist: huh v2.0.3 would size an
	// options-only select by its option count alone.
	sel := huh.NewSelect[string]().Options(opts...).Value(&value).Height(len(opts) + 1)
	if formrun.IsAccessible() {
		// Accessible mode draws no group title; say what the prompt is for.
		fmt.Fprintln(tty, title)
	}
	form := huh.NewForm(huh.NewGroup(sel).Title(title))
	err := formrun.RunFormWith(tty, form, formrun.FormFilter(nil))
	var interrupted *formrun.InterruptedError
	if errors.Is(err, formrun.ErrFormCancelled) || errors.As(err, &interrupted) {
		return "skip", nil
	}
	if err != nil {
		return "", err
	}
	return value, nil
}

// offerAnswer is what the save form collects: the detected bugs ticked (Picked,
// out of Found), an optional new bug typed in, the existing bugs ticked (Bugs), the
// alias (prefilled by the caller) and an optional note. Found is the post's bug IDs
// that have no record, each with its origin; Picked starts as the ones sent with
// the post, and Bugs as the recorded ones sent with it: only sent IDs start ticked,
// in either list (D-24 as amended 2026-11-30). The edit form passes no Found.
// Taken, when set, says whether an alias is already used, so the form can refuse
// it before it is submitted.
type offerAnswer struct {
	Bugs                []string
	Found               []foundBug
	Picked              []string
	NewBug, Alias, Note string
	Taken               func(string) bool
}

// foundBug is one row of the save form's detected-bugs list: a bug ID the post
// sent or detection found that has no record, and where it came from (the
// detection's Source, `branch <name>` or `commit <short>: <subject>`, or sentFrom).
type foundBug struct{ ID, From string }

const (
	// foundTitle is the title of the save form's detected-bugs list.
	foundTitle = "detected bugs (space picks)"
	// sentFrom is the origin of an ID that was sent with the post but not detected.
	sentFrom = "sent with the post"
	// maxFoundLabel is the widest a detected-bugs row may be, in display columns, so
	// the row with huh's cursor and check mark in front still fits 80 columns.
	maxFoundLabel = 72
)

// postBugs splits the IDs a post sent and the IDs detection found for it (D-24 as
// amended 2026-11-30), walking them once each in the order sent, then detected:
//   - found: every ID without a record (known false), with its detection Source,
//     or sentFrom when it was sent but not detected; the save form's first list;
//   - picked: the found IDs that were sent, which start ticked in that list;
//   - existing: the recorded IDs that were sent, which start ticked in the
//     existing-bugs list.
//
// A recorded ID that was only detected is in none of them: the existing-bugs list
// offers every recorded bug, so it is listed there unticked. Only IDs sent with the
// post start ticked, in either list, so Enter alone never files a detected-only ID
// (T-3q9-04).
func postBugs(sent []string, ds []detected, known func(string) bool) (found []foundBug, picked, existing []string) {
	from := make(map[string]string, len(ds))
	for _, d := range ds {
		if _, seen := from[d.ID]; !seen {
			from[d.ID] = d.Source
		}
	}
	for _, id := range mergeBugs(sent, detectedBugIDs(ds)) {
		wasSent := slices.Contains(sent, id)
		if known(id) {
			if wasSent {
				existing = append(existing, id)
			}
			continue
		}
		origin, detectedID := from[id]
		if !detectedID {
			origin = sentFrom
		}
		found = append(found, foundBug{ID: id, From: origin})
		if wasSent {
			picked = append(picked, id)
		}
	}
	return found, picked, existing
}

// foundLabel is the row text of f in the detected-bugs list, `<ID>   (<origin>)`
// like the pre-post checklist (askDetected): sanitised as a whole, since a branch
// name or a commit subject is anyone's text (T-3q9-01), then cut to maxFoundLabel
// columns with "…".
func foundLabel(f foundBug) string {
	return ansi.Truncate(matcher.Sanitize(f.ID+"   ("+f.From+")"), maxFoundLabel, "…")
}

// currentBranch asks git for the branch of the working directory. It reads only
// HEAD (symbolic-ref runs no repository-configured program), never prompts, and
// gives up after two seconds.
func currentBranch() string {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", "symbolic-ref", "--short", "-q", "HEAD")
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
	out, err := cmd.Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

// suggestAlias proposes the alias for a new review request: the repo and the
// branch joined by "-", every character outside letters, digits, dot, underscore
// and hyphen turned into a hyphen and runs of hyphens collapsed, at most 64 bytes,
// starting with a letter or digit. rr<id> stands in when nothing usable is left or
// the result is only digits (an alias that is a bare number reads as an id). While
// the result is taken, -2, -3 ... is added.
func suggestAlias(repo, branch string, id int, taken func(string) bool) string {
	var parts []string
	for _, s := range []string{repo, branch} {
		if s != "" {
			parts = append(parts, s)
		}
	}
	var b strings.Builder
	for _, r := range strings.Join(parts, "-") {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '.', r == '_':
			b.WriteRune(r)
		case b.Len() > 0 && strings.HasSuffix(b.String(), "-"):
			// a run of hyphens stays one
		default:
			b.WriteByte('-')
		}
	}
	base := strings.TrimLeft(b.String(), "-._")
	if len(base) > 64 {
		base = base[:64]
	}
	base = strings.TrimRight(base, "-")
	if base == "" || strings.Trim(base, "0123456789") == "" {
		base = "rr" + strconv.Itoa(id)
	}
	cand := base
	for n := 2; taken != nil && taken(cand); n++ {
		suffix := "-" + strconv.Itoa(n)
		head := base
		if len(head)+len(suffix) > 64 {
			head = strings.TrimRight(head[:64-len(suffix)], "-")
		}
		cand = head + suffix
	}
	return cand
}

// helpAsked reports whether the call asked rbt for its help text: such a call
// posts nothing, so there is nothing to offer or to hint about.
func helpAsked(argv []string) bool {
	for _, tok := range argv[min(2, len(argv)):] {
		if tok == "--" {
			return false
		}
		if tok == "-h" || tok == "--help" {
			return true
		}
	}
	return false
}

// postServers are the servers a post may have created its review request on, best
// first: a --server the user typed (the injected tokens are not the user's), the
// profile's server, and the URL prefix rbt printed. Each is kept only when it is
// an acceptable record server (checkServer); the sources are as in server_source.
func postServers(p Plan, derived string) (servers, sources []string) {
	add := func(server, source string) {
		if server != "" && checkServer(server) == nil {
			servers, sources = append(servers, server), append(sources, source)
		}
	}
	user := p.Argv[min(2+len(p.Injected), len(p.Argv)):]
	if v, given, readable := userServer(user); given && readable {
		add(v, sourceFlag)
	}
	if p.Sel.Profile != nil {
		add(p.Sel.Profile.Server, sourceProfile)
	}
	add(derived, sourceDerived)
	return servers, sources
}

// postHint tells the user how to save the review request by hand. With bug IDs the
// line is a command that can be pasted as it is: one `--bug <ID>` per ID, each
// quoted for bash, zsh and fish; without them it is Phase 4's line, `--bug …`.
func (a *App) postHint(id int, ids []string) {
	bugs := "--bug …"
	if len(ids) > 0 {
		words := make([]string, len(ids))
		for i, b := range ids {
			words[i] = "--bug " + QuoteWord(b)
		}
		bugs = strings.Join(words, " ")
	}
	fmt.Fprintf(a.Stderr, "review request %d created — save with: %s alias add %d <alias> %s\n", id, a.name("review"), id, bugs)
}

// afterPost is what follows a post that rbt finished with status 0. It reads the
// new review request from rbt's output and:
//   - says `could not read the new review request id` when it cannot;
//   - stays silent when that request is already recorded (an update, or `post -r`
//     of a saved id);
//   - on a terminal opens the save form and records what the user confirms;
//   - without a terminal saves the request by itself when the post carried bug IDs
//     (the IDs of the argv rbt got, D-03, D-04): under the suggested alias, filed
//     under those bugs, with one stderr line saying so; a post without IDs only
//     gets the hint on how to save it by hand.
//
// The form lists the post's IDs that have no record, the ones rbt was sent and then
// every one detection found (Plan.Detected), in its first list with their origin,
// and offers the recorded ones in the existing-bugs list (postBugs). Only IDs sent
// with the post start ticked, in either list (D-19, D-24 as amended 2026-11-30 by
// quick task 261130-3q9); the new-bug field starts empty. Enter saves the ticked
// detected IDs, then the typed ones, then the ticked existing bugs. Without a
// terminal only the IDs rbt was sent are filed: a detected-only ID needs the
// user's tick (T-04.4-39).
//
// It never fails the call: whatever happens here, the status stays rbt's.
func (a *App) afterPost(p Plan, tail []byte) {
	if helpAsked(p.Argv) {
		return
	}
	id, _, derived, ok := parsePosted(tail)
	if !ok {
		fmt.Fprintln(a.Stderr, "could not read the new review request id")
		return
	}
	servers, sources := postServers(p, derived)
	store := a.recordStore()
	// Bugs this post creates remember the profile it ran under (D-15): the form save,
	// the no-terminal save and the append to a saved request all go through this store.
	if p.Sel.Profile != nil {
		store.Profile = p.Sel.Profile.Name
	}
	recs, _, err := store.Load()
	if err != nil {
		fmt.Fprintf(a.Stderr, "review request %d created, not saved: %s\n", id, matcher.Sanitize(err.Error()))
		return
	}
	ids, invalid := listedBugs(p.Argv)
	for _, s := range append(slices.Clone(servers), derived) {
		if rec, found := recs.byID(s, id); found {
			// An ID the record already holds (one starting with "-", recorded before
			// newBugID refused them, and sent again by review update) is no new ID:
			// it is neither reported nor dropped from the record.
			var report []string
			for _, bad := range invalid {
				if slices.Contains(rec.Bugs, bad) {
					ids = append(ids, bad)
				} else {
					report = append(report, bad)
				}
			}
			a.reportInvalidBugs(report)
			a.bugsOnSaved(store, rec, ids)
			return
		}
	}
	if len(servers) == 0 {
		a.postHint(id, ids) // no server it could be recorded on
		return
	}
	a.reportInvalidBugs(invalid)
	tty, err := openTTY()
	if err != nil {
		if len(ids) > 0 {
			a.autoSavePost(store, recs, id, servers[0], sources[0], ids)
			return
		}
		a.postHint(id, ids)
		return
	}
	defer tty.Close()

	repo, _ := a.currentRepo()
	key := repoKey(repo)
	taken := func(alias string) bool { _, used := recs.byAlias(alias); return used }
	ans := offerAnswer{Alias: suggestAlias(key, gitBranch(), id, taken), Taken: taken}
	// The IDs the post carried (D-01, D-05) and every ID detection found for it,
	// ticked in the checklist or not, are split by postBugs: the ones without a
	// record are the detected list, the recorded ones are options of the
	// existing-bugs list. Only the sent ones start ticked, in either list (D-24 as
	// amended 2026-11-30); the new-bug field starts empty. No IDs, no change (D-16).
	known := func(b string) bool { _, ok := recs.bug(b); return ok }
	ans.Found, ans.Picked, ans.Bugs = postBugs(ids, p.Detected, known)
	title := fmt.Sprintf("save review request #%d (%s)", id, matcher.Sanitize(servers[0]))
	if err := runOfferForm(tty, title, recentBugs(recs), &ans); err != nil {
		var interrupted *formrun.InterruptedError
		if errors.Is(err, formrun.ErrFormCancelled) || errors.As(err, &interrupted) {
			return // Esc, Ctrl-C or a signal: nothing is saved
		}
		fmt.Fprintf(a.Stderr, "review request %d created, not saved: %s\n", id, matcher.Sanitize(err.Error()))
		return
	}

	// Only IDs that were offered in the detected list come back from it.
	var picked []string
	for _, b := range ans.Picked {
		if slices.ContainsFunc(ans.Found, func(f foundBug) bool { return f.ID == b }) {
			picked = append(picked, b)
		}
	}
	// The ticked detected IDs, then every ID of the new-bug field (split as rbt
	// splits the list), then the ticked existing bugs: the order the form asks them.
	bugs := mergeBugs(picked, splitBugIDs(ans.NewBug), ans.Bugs)
	q := Request{
		Alias: strings.TrimSpace(ans.Alias), Server: servers[0], ID: id, ServerSource: sources[0],
		Repo: key, Note: strings.TrimSpace(ans.Note), Bugs: bugs, Created: time.Now().UTC(),
	}
	created, err := store.addRequest(q)
	if err != nil {
		fmt.Fprintf(a.Stderr, "review request %d created, not saved: %s\n", id, matcher.Sanitize(err.Error()))
		a.postHint(id, ids)
		return
	}
	a.noteCreatedBugs(created)
	fmt.Fprintf(a.Stderr, "saved review request %d as %s\n", id, q.Alias)
}

// detectedBugIDs is the IDs of ds in their order, each one that newBugID accepts
// (detectBugs already drops the others; this keeps the form's pre-fill valid even
// if a caller does not).
func detectedBugIDs(ds []detected) []string {
	var out []string
	for _, d := range ds {
		if newBugID(d.ID) == nil {
			out = append(out, d.ID)
		}
	}
	return out
}

// reportInvalidBugs says which listed bug IDs are refused; they are never recorded
// and never change what rbt was sent.
func (a *App) reportInvalidBugs(invalid []string) {
	for _, bad := range invalid {
		fmt.Fprintf(a.Stderr, "not recording bug ID: %s\n", newBugID(bad))
	}
}

// joinBugIDs is ids as one sanitised line text, "A-1, A-2".
func joinBugIDs(ids []string) string {
	clean := make([]string, len(ids))
	for i, id := range ids {
		clean[i] = matcher.Sanitize(id)
	}
	return strings.Join(clean, ", ")
}

// bugsOnSaved handles the bug IDs of a post of a review request that is already
// saved (a plain `post -r <id>`, or the plan `review update` builds): only the IDs
// the record lacks matter (exact compare, D-07, D-08), and none means nothing is
// asked, printed or written. With a terminal the user picks Append, Replace or Skip
// (D-06); without one the new IDs are appended and one line says so. The record is
// shortened by an explicit Replace only; nothing else here removes a bug.
func (a *App) bugsOnSaved(store *RecordStore, rec Request, ids []string) {
	var fresh []string
	for _, b := range ids {
		if !slices.Contains(rec.Bugs, b) {
			fresh = append(fresh, b)
		}
	}
	if len(fresh) == 0 {
		return
	}
	tty, err := openTTY()
	if err != nil {
		a.fileUnder(store, rec, fresh, false)
		return
	}
	defer tty.Close()
	alias := matcher.Sanitize(rec.Alias)
	title := fmt.Sprintf("review request %d (%s) lists %s, which its record does not have", rec.ID, alias, bugsLabel(fresh))
	choices := []bugChoice{
		{Label: fmt.Sprintf("append: file %s under %s too", alias, joinBugIDs(fresh)), Value: "append"},
		{Label: fmt.Sprintf("replace: file %s under exactly %s, here only; Review Board still lists the old bugs because rbt can only add", alias, joinBugIDs(ids)), Value: "replace"},
		{Label: fmt.Sprintf("skip: leave %s as it is", alias), Value: "skip"},
	}
	choice, err := runBugPrompt(tty, title, choices)
	if err != nil {
		fmt.Fprintf(a.Stderr, "%s: bugs not filed: %s\n", alias, matcher.Sanitize(err.Error()))
		return
	}
	switch choice {
	case "append":
		a.fileUnder(store, rec, fresh, false)
	case "replace":
		a.fileUnder(store, rec, ids, true)
	}
}

// fileUnder files a saved request under ids: added to its bugs, or, with replace,
// as exactly its bugs (the only place a request's bug list is shortened). A bug
// that has no record yet is created in the same locked edit, with no title (D-02).
func (a *App) fileUnder(store *RecordStore, rec Request, ids []string, replace bool) {
	_, created, err := store.updateRequest(rec.Alias, func(r *Request) error {
		if replace {
			r.Bugs = mergeBugs(ids)
		} else {
			r.Bugs = mergeBugs(r.Bugs, ids)
		}
		return nil
	})
	alias := matcher.Sanitize(rec.Alias)
	if err != nil {
		fmt.Fprintf(a.Stderr, "%s: bugs not filed: %s\n", alias, matcher.Sanitize(err.Error()))
		return
	}
	a.noteCreatedBugs(created)
	if replace {
		fmt.Fprintf(a.Stderr, "%s: filed under %s only (Review Board still lists the old bugs)\n", alias, joinBugIDs(ids))
		return
	}
	fmt.Fprintf(a.Stderr, "%s: filed under %s\n", alias, joinBugIDs(ids))
}

// maxSaveAttempts bounds the no-terminal save: another terminal can take the
// suggested alias between the read and the write, and each retry reads again.
const maxSaveAttempts = 3

// autoSavePost saves a new review request without asking, which is what a post that
// carried bug IDs gets when there is no terminal (D-04). The alias is the one the
// form would offer, the bugs are the IDs rbt was sent (unknown ones are created in
// the same locked edit, D-02), and one stderr line says what was saved.
//
// Another terminal may write between the read and the write (D-04): when the
// suggested alias was taken meanwhile the save is tried again on a fresh read, at
// most maxSaveAttempts times in all; when the request itself was saved meanwhile
// nothing is said, since it is already recorded. A save that cannot be done prints
// the usual not-saved line and the hint, which carries the IDs.
func (a *App) autoSavePost(store *RecordStore, recs Records, id int, server, source string, ids []string) {
	repo, _ := a.currentRepo()
	key := repoKey(repo)
	for attempt := 1; ; attempt++ {
		taken := func(alias string) bool { _, used := recs.byAlias(alias); return used }
		q := Request{
			Alias: suggestAlias(key, gitBranch(), id, taken), Server: server, ID: id, ServerSource: source,
			Repo: key, Bugs: ids, Created: time.Now().UTC(),
		}
		created, err := store.addRequest(q)
		if err == nil {
			a.noteCreatedBugs(created)
			fmt.Fprintf(a.Stderr, "saved review request %d as %s (%s)\n", id, q.Alias, bugsLabel(ids))
			return
		}
		if errors.Is(err, errAlreadyRecorded) {
			return // saved by another terminal meanwhile
		}
		if errors.Is(err, errAliasUsed) && attempt < maxSaveAttempts {
			fresh, _, loadErr := store.Load()
			if loadErr == nil {
				if _, saved := fresh.byID(server, id); saved {
					return
				}
				recs = fresh
				continue
			}
			err = loadErr
		}
		fmt.Fprintf(a.Stderr, "review request %d created, not saved: %s\n", id, matcher.Sanitize(err.Error()))
		a.postHint(id, ids)
		return
	}
}

// orderBugOptions is the existing-bugs list order (D-19): the ticked bugs first,
// in the order the post line gave them, then every other bug in the order of bugs
// (recentBugs: most recently used first). A ticked ID that is not among bugs is
// left out; it belongs in the new-bug field. bugs is not changed.
func orderBugOptions(bugs []Bug, ticked []string) []Bug {
	out := make([]Bug, 0, len(bugs))
	first := make(map[string]bool, len(ticked))
	for _, id := range ticked {
		if first[id] {
			continue
		}
		for _, b := range bugs {
			if b.ID == id {
				out = append(out, b)
				first[id] = true
				break
			}
		}
	}
	for _, b := range bugs {
		if !first[b.ID] {
			out = append(out, b)
		}
	}
	return out
}

// validNewBugs checks the new-bug field: empty, or a list (comma and space, as rbt
// splits it) whose every element is a valid new bug ID (newBugID).
func validNewBugs(s string) error {
	for _, id := range splitBugIDs(strings.TrimSpace(s)) {
		if err := newBugID(id); err != nil {
			return err
		}
	}
	return nil
}

// offerFieldSet is the save form's fields in the order they are asked, with what
// FieldsFilter needs (a check and a list flag per field), each field's title, the
// detected-bugs list (nil without Found) with its rows, and the existing-bugs list
// (nil without recorded bugs) with its options in order.
type offerFieldSet struct {
	fields    []huh.Field
	titles    []string
	checks    []func() error
	list      []bool
	foundList *formrun.HintedList
	found     []foundBug
	bugList   *formrun.HintedList
	options   []Bug
}

// offerFields builds the save form's fields in the D-19 order as amended on
// 2026-11-30: when a.Found is not empty the detected-bugs list first (focused when
// the form starts; the IDs in a.Picked ticked), then the new-bug input (empty
// unless the caller filled it), then, when there are recorded bugs, the
// existing-bugs list (orderBugOptions: the ticked bugs first, then bugs in the
// order given), then the alias and the optional note. Without Found (the edit
// form) the new-bug input is first. Each list has the shared list footer and keys
// for its position (formrun.NewHintedList, D-02, D-03, C-WR-03: the first field's
// hint names no previous field); every input keeps its check.
func offerFields(bugs []Bug, a *offerAnswer) offerFieldSet {
	accessible := formrun.IsAccessible()
	type input struct {
		title    string
		value    *string
		validate func(string) error
	}
	newBug := input{"new bug (optional)", &a.NewBug, validNewBugs}
	rest := []input{
		{"alias", &a.Alias, func(s string) error {
			s = strings.TrimSpace(s)
			if err := validAlias(s); err != nil {
				return err
			}
			if a.Taken != nil && a.Taken(s) {
				return refuse("alias %s is already used", matcher.Sanitize(s))
			}
			return nil
		}},
		{"note (optional)", &a.Note, func(s string) error { return checkValue("note", s) }},
	}
	total := 1 + len(rest)
	if len(bugs) > 0 {
		total++
	}
	if len(a.Found) > 0 {
		total++
	}
	var set offerFieldSet
	addInput := func(in input) {
		validate := in.validate
		if accessible {
			// huh's line mode checks the raw line before an empty one becomes the
			// prefilled value, so an empty answer is judged as the value it becomes.
			validate = func(s string) error {
				if s == "" {
					s = *in.value
				}
				return in.validate(s)
			}
		}
		field := formrun.NewHintedInput(huh.NewInput().Title(in.title).Value(in.value).Validate(validate), total)
		set.fields = append(set.fields, field)
		set.titles = append(set.titles, in.title)
		set.checks = append(set.checks, func() error { return in.validate(*in.value) })
		set.list = append(set.list, false)
	}
	if len(a.Found) > 0 {
		set.found = slices.Clone(a.Found)
		opts := make([]huh.Option[string], len(set.found))
		for i, f := range set.found {
			opts[i] = huh.NewOption(foundLabel(f), f.ID)
		}
		// Options before Value, as in the existing list, so the pre-ticks show; the
		// height is explicit for the same reason as there.
		sel := huh.NewMultiSelect[string]().Title(foundTitle).Options(opts...).Value(&a.Picked).
			Height(min(len(opts), 8) + 1)
		set.foundList = formrun.NewHintedList(sel, total, 0)
		set.fields = append(set.fields, set.foundList)
		set.titles = append(set.titles, foundTitle)
		set.checks = append(set.checks, nil)
		set.list = append(set.list, true)
	}
	addInput(newBug)
	if len(bugs) > 0 {
		set.options = orderBugOptions(bugs, a.Bugs)
		opts := make([]huh.Option[string], len(set.options))
		for i, b := range set.options {
			opts[i] = huh.NewOption(strings.TrimSpace(matcher.Sanitize(b.ID+" "+b.Title)), b.ID)
		}
		const title = "existing bugs (space picks)"
		// The height is explicit, as in the scan checklist: huh v2.0.3 subtracts the
		// title from an options-only height and would draw one row too few.
		sel := huh.NewMultiSelect[string]().Title(title).Options(opts...).Value(&a.Bugs).
			Height(min(len(opts), 8) + 1)
		set.bugList = formrun.NewHintedList(sel, total, len(set.fields))
		set.fields = append(set.fields, set.bugList)
		set.titles = append(set.titles, title)
		set.checks = append(set.checks, nil)
		set.list = append(set.list, true)
	}
	for _, in := range rest {
		addInput(in)
	}
	return set
}

// offerForm asks on tty, in the D-19 order as amended 2026-11-30 (offerFields),
// for the detected bugs to keep (omitted without a.Found; the sent ones ticked),
// an optional new bug, the existing bugs the review request is filed under
// (omitted when there are none; bugs comes most recently used first, recentBugs),
// the alias and an optional note, prefilled from a, and stores the answers in a.
// In line mode (TERM=dumb) each list is huh's numbered list. Enter saves from
// any field once every field is valid, Esc and Ctrl-C cancel
// (formrun.ErrFormCancelled); an interrupting signal is a cancellation too, since
// the form runs after rbt has finished and there is nothing left to end.
func offerForm(tty *os.File, title string, bugs []Bug, a *offerAnswer) error {
	set := offerFields(bugs, a)
	if formrun.IsAccessible() {
		// Accessible mode draws no group title; say what the form is for.
		fmt.Fprintln(tty, title)
	}
	form := huh.NewForm(huh.NewGroup(set.fields...).Title(title))
	err := formrun.RunFormWith(tty, form, formrun.FieldsFilter(form, set.fields, set.checks, set.list))
	var interrupted *formrun.InterruptedError
	if errors.As(err, &interrupted) {
		return formrun.ErrFormCancelled
	}
	return err
}
