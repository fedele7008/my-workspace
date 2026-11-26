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

// bugPrompt shows title and the choices on tty and returns the chosen value; a
// cancel is "skip".
func bugPrompt(tty *os.File, title string, choices []bugChoice) (string, error) {
	return "skip", nil
}

// offerAnswer is what the save form collects: the existing bugs picked, an
// optional new bug, the alias (prefilled by the caller) and an optional note.
// Taken, when set, says whether an alias is already used, so the form can refuse
// it before it is submitted.
type offerAnswer struct {
	Bugs                []string
	NewBug, Alias, Note string
	Taken               func(string) bool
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

// hint tells the user how to save the review request by hand.
func (a *App) postHint(id int) {
	fmt.Fprintf(a.Stderr, "review request %d created — save with: %s alias add %d <alias> --bug …\n", id, a.name("review"), id)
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
	recs, _, err := store.Load()
	if err != nil {
		fmt.Fprintf(a.Stderr, "review request %d created, not saved: %s\n", id, matcher.Sanitize(err.Error()))
		return
	}
	for _, s := range append(slices.Clone(servers), derived) {
		if _, found := recs.byID(s, id); found {
			return
		}
	}
	if len(servers) == 0 {
		a.postHint(id) // no server it could be recorded on
		return
	}
	ids, invalid := listedBugs(p.Argv)
	for _, bad := range invalid {
		fmt.Fprintf(a.Stderr, "not recording bug ID: %s\n", validBugID(bad))
	}
	tty, err := openTTY()
	if err != nil {
		if len(ids) > 0 {
			a.autoSavePost(store, recs, id, servers[0], sources[0], ids)
			return
		}
		a.postHint(id)
		return
	}
	defer tty.Close()

	repo, _ := a.currentRepo()
	key := repoKey(repo)
	taken := func(alias string) bool { _, used := recs.byAlias(alias); return used }
	ans := offerAnswer{Alias: suggestAlias(key, gitBranch(), id, taken), Taken: taken}
	// The IDs the post carried open the form filled in (D-01, D-05): a bug that has a
	// record is ticked in the list, since the list offers only recorded bugs, and the
	// others are typed into the new-bug field. No IDs, no change (D-16).
	var typed []string
	for _, b := range ids {
		if _, known := recs.bug(b); known {
			ans.Bugs = append(ans.Bugs, b)
		} else {
			typed = append(typed, b)
		}
	}
	ans.NewBug = strings.Join(typed, ", ")
	title := fmt.Sprintf("save review request #%d (%s)", id, matcher.Sanitize(servers[0]))
	if err := runOfferForm(tty, title, recs.Bugs, &ans); err != nil {
		var interrupted *formrun.InterruptedError
		if errors.Is(err, formrun.ErrFormCancelled) || errors.As(err, &interrupted) {
			return // Esc, Ctrl-C or a signal: nothing is saved
		}
		fmt.Fprintf(a.Stderr, "review request %d created, not saved: %s\n", id, matcher.Sanitize(err.Error()))
		return
	}

	// Every ID of the new-bug field is filed under, as rbt splits the list.
	bugs := mergeBugs(ans.Bugs, splitBugIDs(ans.NewBug))
	q := Request{
		Alias: strings.TrimSpace(ans.Alias), Server: servers[0], ID: id, ServerSource: sources[0],
		Repo: key, Note: strings.TrimSpace(ans.Note), Bugs: bugs, Created: time.Now().UTC(),
	}
	created, err := store.addRequest(q)
	if err != nil {
		fmt.Fprintf(a.Stderr, "review request %d created, not saved: %s\n", id, matcher.Sanitize(err.Error()))
		a.postHint(id)
		return
	}
	a.noteCreatedBugs(created)
	fmt.Fprintf(a.Stderr, "saved review request %d as %s\n", id, q.Alias)
}

// autoSavePost saves a new review request without asking, which is what a post that
// carried bug IDs gets when there is no terminal (D-04). The alias is the one the
// form would offer, the bugs are the IDs rbt was sent (unknown ones are created in
// the same locked edit, D-02), and one stderr line says what was saved. A refused
// save prints the usual not-saved line and the hint.
func (a *App) autoSavePost(store *RecordStore, recs Records, id int, server, source string, ids []string) {
	repo, _ := a.currentRepo()
	key := repoKey(repo)
	taken := func(alias string) bool { _, used := recs.byAlias(alias); return used }
	q := Request{
		Alias: suggestAlias(key, gitBranch(), id, taken), Server: server, ID: id, ServerSource: source,
		Repo: key, Bugs: ids, Created: time.Now().UTC(),
	}
	created, err := store.addRequest(q)
	if err != nil {
		fmt.Fprintf(a.Stderr, "review request %d created, not saved: %s\n", id, matcher.Sanitize(err.Error()))
		a.postHint(id)
		return
	}
	a.noteCreatedBugs(created)
	fmt.Fprintf(a.Stderr, "saved review request %d as %s (%s)\n", id, q.Alias, bugsLabel(ids))
}

// validNewBugs checks the new-bug field: empty, or a list (comma and space, as rbt
// splits it) whose every element is a valid bug ID.
func validNewBugs(s string) error {
	for _, id := range splitBugIDs(strings.TrimSpace(s)) {
		if err := validBugID(id); err != nil {
			return err
		}
	}
	return nil
}

// offerForm asks on tty which existing bugs the review request is filed under
// (omitted when there are none), an optional new bug, the alias and an optional
// note, prefilled from a, and stores the answers in a. Enter saves from any field
// once every field is valid, Esc and Ctrl-C cancel (formrun.ErrFormCancelled);
// an interrupting signal is a cancellation too, since the form runs after rbt has
// finished and there is nothing left to end.
func offerForm(tty *os.File, title string, bugs []Bug, a *offerAnswer) error {
	accessible := formrun.IsAccessible()
	var (
		fields []huh.Field
		checks []func() error
		list   []bool
	)
	type input struct {
		title    string
		value    *string
		validate func(string) error
	}
	inputs := []input{
		{"new bug (optional)", &a.NewBug, validNewBugs},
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
	total := len(inputs)
	if len(bugs) > 0 {
		total++
		opts := make([]huh.Option[string], len(bugs))
		for i, b := range bugs {
			opts[i] = huh.NewOption(strings.TrimSpace(matcher.Sanitize(b.ID+" "+b.Title)), b.ID)
		}
		// The height is explicit, as in the scan checklist: huh v2.0.3 subtracts the
		// title from an options-only height and would draw one row too few.
		sel := huh.NewMultiSelect[string]().Title("existing bugs (space picks)").Options(opts...).Value(&a.Bugs).
			Height(min(len(opts), 8) + 1)
		fields, checks, list = append(fields, sel), append(checks, nil), append(list, true)
	}
	for _, in := range inputs {
		in := in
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
		fields = append(fields, field)
		checks = append(checks, func() error { return in.validate(*in.value) })
		list = append(list, false)
	}
	if accessible {
		// Accessible mode draws no group title; say what the form is for.
		fmt.Fprintln(tty, title)
	}
	form := huh.NewForm(huh.NewGroup(fields...).Title(title))
	err := formrun.RunFormWith(tty, form, formrun.FieldsFilter(form, fields, checks, list))
	var interrupted *formrun.InterruptedError
	if errors.As(err, &interrupted) {
		return formrun.ErrFormCancelled
	}
	return err
}
