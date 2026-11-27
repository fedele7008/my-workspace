package rbtaddon

import (
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"syscall"

	"charm.land/bubbles/v2/key"
	tea "charm.land/bubbletea/v2"
	"charm.land/huh/v2"

	"my-workspace/internal/formrun"
	"my-workspace/internal/matcher"
	"my-workspace/pkg/protocol"
)

// This file is the profile form (D-19): `review profile add <name>` and `review
// profile edit <name>` with no field flag, on a terminal. One form asks for every
// field of a profile and, when the repo add-on can list the repos, which repos the
// profile applies to (D-15). It uses the keys of the repo forms: formrun.FieldsFilter
// over the fields, so arrows, Ctrl-J/K and Ctrl-N/P move between fields, Enter saves
// from any field once every field is valid, Esc cancels and Ctrl-Z does nothing.

// runProfileForm is the form of the profile verbs; a variable so host tests answer
// it without a terminal.
var runProfileForm = profileForm

// exitForSignal ends the add-on after a line-mode form was ended by a signal other
// than SIGINT, once formrun has restored the terminal: 128 plus the signal, the
// status core run reports for an add-on killed by that signal. Ending the process
// here is safe because the form runs before the command writes anything. A
// variable so host tests can observe it instead of exiting.
var exitForSignal = func(name string, sig os.Signal) {
	fmt.Fprintf(os.Stderr, "%s: interrupted (%s); nothing written\n", name, sig)
	code := 130
	if s, ok := sig.(syscall.Signal); ok {
		code = 128 + int(s)
	}
	os.Exit(code)
}

// exitCancelled is the exit status of a form the user abandoned (Esc, Ctrl-C).
const exitCancelled = 130

// fieldTitles are the words the form uses for each text line of a profile.
var fieldTitles = map[string]string{
	"server":          "server (URL)",
	"repository":      "repository",
	"repository_type": "repository type",
	"repository_url":  "repository URL",
	"target_groups":   "target groups (comma separated)",
	"target_people":   "target people (comma separated)",
	"submit_as":       "submit as (user)",
	"branch":          "branch (shown on the review)",
	"tracking_branch": "tracking branch",
	"parent":          "parent (branch or revision)",
	// The bug link is the wrapper's own and optional: Enter skips it.
	"bug_url": "bug link (URL with {id}, optional)",
}

// formText reports whether a profile field is one of the form's plain text lines.
// The booleans are ticked in the options list, bug_detect is an option there too
// (D-26), api_token has its own hidden input that is never prefilled (D-29), and
// bug_from_branch is shown as the first line of the bug patterns field (D-22).
func formText(f fieldFlag) bool {
	return !f.boolean && f.key != "api_token" && f.key != "bug_detect" && f.key != "bug_from_branch"
}

// profileFieldRule is the check a text line of the profile form applies to what
// was typed: the bug link has its own rule (an empty line is fine), every other
// line is a plain value.
func profileFieldRule(key string) func(string) error {
	if key == "bug_url" {
		return checkBugURL
	}
	name := strings.ReplaceAll(key, "_", "-")
	return func(s string) error { return checkValue(name, s) }
}

// bugDetectKey is the options-list entry for bug_detect.
const bugDetectKey = "bug_detect"

// optionTitles are the words for the on/off options, in profileFields order.
var optionTitles = map[string]string{
	"markdown":      "markdown (post text as Markdown)",
	"publish":       "publish (on every post)",
	"open":          "open (the review in a browser on every post)",
	"disable_proxy": "disable proxy",
	bugDetectKey:    "find bug IDs on new posts (bug_detect)",
}

// extraLines splits the extra-options text into its options: one per line, blanks
// dropped.
func extraLines(text string) []string {
	var out []string
	for _, l := range strings.Split(text, "\n") {
		if l = strings.TrimSpace(l); l != "" {
			out = append(out, l)
		}
	}
	return out
}

// checkExtraLines applies the rule of `--extra` to every line.
func checkExtraLines(text string) error {
	for _, x := range extraLines(text) {
		if err := checkExtra(x); err != nil {
			return err
		}
	}
	return nil
}

// patternArrow separates a bug pattern's regex from its ID template on one line.
const patternArrow = " => "

// parsePatternLine reads one bug pattern written as `REGEX` or `REGEX =>
// TEMPLATE`, split on the last ` => ` (so a regex may itself hold ` => ` when a
// template follows). A line ending in ` =>` has no template. Whether the regex
// compiles is checked by checkBugPatterns (parsePatternLines runs it).
func parsePatternLine(s string) (BugPattern, error) {
	s = strings.TrimSpace(s)
	var bp BugPattern
	switch i := strings.LastIndex(s, patternArrow); {
	case i >= 0:
		bp = BugPattern{Match: strings.TrimSpace(s[:i]), ID: strings.TrimSpace(s[i+len(patternArrow):])}
	case strings.HasSuffix(s, " =>"):
		bp = BugPattern{Match: strings.TrimSpace(strings.TrimSuffix(s, " =>"))}
	default:
		bp = BugPattern{Match: s}
	}
	if bp.Match == "" {
		return BugPattern{}, refuse("a bug pattern needs a regular expression (REGEX or REGEX => TEMPLATE)")
	}
	return bp, nil
}

// parsePatternLines reads the bug patterns field: one pattern per non-blank line
// through parsePatternLine, then the save-time checks (checkBugPatterns), whose
// errors name the pattern by its place among the patterns, from 1.
func parsePatternLines(text string) ([]BugPattern, error) {
	var ps []BugPattern
	for _, l := range strings.Split(text, "\n") {
		if strings.TrimSpace(l) == "" {
			continue
		}
		bp, err := parsePatternLine(l)
		if err != nil {
			return nil, fmt.Errorf("bug pattern %d: %w", len(ps)+1, err)
		}
		ps = append(ps, bp)
	}
	if err := checkBugPatterns(ps); err != nil {
		return nil, err
	}
	return ps, nil
}

// formatPatternLines writes bug patterns as the field shows them, one per line.
func formatPatternLines(ps []BugPattern) string {
	lines := make([]string, len(ps))
	for i, bp := range ps {
		lines[i] = bp.Match
		if bp.ID != "" {
			lines[i] += patternArrow + bp.ID
		}
	}
	return strings.Join(lines, "\n")
}

// sampleSources gives the branch name and the last commit subject the patterns
// field tries its patterns on; a variable so host tests never ask git.
var sampleSources = func() (branch, subject string) { return gitBranch(), lastCommitSubject() }

// patternSample is the live check under the patterns field: what the patterns in
// text find in branch and in the commit subject, one line per source, the way a
// new post would detect them (detectBugs; with no patterns the built-in default,
// labelled as such). Patterns that do not compile give the error instead. Every
// text from the repository is sanitised before it is drawn.
func patternSample(text, branch, subject string) string {
	ps, err := parsePatternLines(text)
	if err != nil {
		return matcher.Sanitize(err.Error())
	}
	if branch == "" && subject == "" {
		return "no git branch or commit here to try the patterns on"
	}
	label := ""
	if len(ps) == 0 {
		label = "built-in: "
	}
	found := func(scan gitScan) string {
		var ids []string
		for _, d := range detectBugs(ps, scan) {
			ids = append(ids, matcher.Sanitize(d.ID))
		}
		if len(ids) == 0 {
			return "nothing"
		}
		return strings.Join(ids, ", ")
	}
	var lines []string
	if branch == "" {
		lines = append(lines, label+"branch: none checked out")
	} else {
		lines = append(lines, label+"branch "+cutRunes(matcher.Sanitize(branch), maxSourceSubject)+" → "+found(gitScan{Branch: branch}))
	}
	if subject == "" {
		lines = append(lines, label+"commit: none yet")
	} else {
		lines = append(lines, label+`commit "`+cutRunes(matcher.Sanitize(subject), maxSourceSubject)+`" → `+
			found(gitScan{Commits: []commitText{{Subject: subject}}}))
	}
	return strings.Join(lines, "\n")
}

// repoOption is one repo of the linked-repos field.
type repoOption struct{ key, label string }

// repoOptions lists the repos as the multi-select shows them: one per name (the
// alias, else the directory; a repeated name is listed once), the label adding the
// project and version.
func repoOptions(repos []protocol.RepoListEntry) []repoOption {
	var out []repoOption
	seen := map[string]bool{}
	for _, e := range repos {
		k := entryKey(e)
		if k == "" || seen[k] {
			continue
		}
		seen[k] = true
		label := k
		if pv := strings.TrimSpace(e.Project + " " + e.Version); pv != "" {
			label += "  " + pv
		}
		out = append(out, repoOption{key: k, label: matcher.Sanitize(label)})
	}
	return out
}

// hintedText is a huh text area whose footer is the form's keys plus the key that
// starts a new line (Enter saves the form here, as in every field).
type hintedText struct {
	*huh.Text
	fields int
}

func (h *hintedText) KeyBinds() []key.Binding {
	return append([]key.Binding{key.NewBinding(key.WithKeys("alt+enter"), key.WithHelp("alt+enter", "new line"))},
		formrun.FieldKeys(h.fields)...)
}

func (h *hintedText) Update(msg tea.Msg) (huh.Model, tea.Cmd) {
	m, cmd := h.Text.Update(msg)
	if t, ok := m.(*huh.Text); ok {
		h.Text = t
	}
	return h, cmd
}

// profileFormState is the profile form built but not yet run: its fields with
// their checks and list marks for formrun.FieldsFilter, and the answers they edit.
// apply stores the answers in a profile once the form was saved.
type profileFormState struct {
	form   *huh.Form
	fields []huh.Field
	checks []func() error
	list   []bool

	values   map[string]*string // the plain text lines, by profileFields key
	onOff    []string           // the ticked options: true booleans and bug_detect
	patterns string             // the bug patterns, one per line
	extra    string             // the extra options, one per line
	opts     []repoOption       // the repos offered (none: no linked-repos field)
	picks    []string           // the repos ticked

	// token is what was typed in the hidden api token input, which starts empty
	// (D-29); tokenField is nil in accessible mode, which leaves the input out.
	token      string
	tokenField *formrun.HintedInput
}

// applyTokenInput is the api token after the form's token input: blank keeps
// the stored token, `-` clears it, anything else replaces it (D-29).
func applyTokenInput(stored, typed string) string {
	switch typed {
	case "":
		return stored
	case "-":
		return ""
	}
	return typed
}

// checkTokenInput checks what was typed in the token input. Like every token
// check it never quotes the value (D-28).
func checkTokenInput(typed string) error {
	switch typed = strings.TrimSpace(typed); typed {
	case "", "-":
		return nil
	}
	return checkValue("api token", typed)
}

// tokenTitle is the title of the hidden token input; it never holds the token.
const tokenTitle = "api token (hidden; blank keeps it, - clears it)"

// buildProfileForm builds the form for p (prefilled with its values) and, when
// repos is not empty, the repos it applies to (linked holds the names that start
// ticked). In accessible mode the title, which huh's line mode does not draw, is
// written to out first.
func buildProfileForm(out io.Writer, title string, p *Profile, repos []protocol.RepoListEntry, linked map[string]bool) *profileFormState {
	accessible := formrun.IsAccessible()
	s := &profileFormState{values: map[string]*string{}, opts: repoOptions(repos)}
	total := 0
	for _, f := range profileFields {
		if formText(f) {
			total++
		}
	}
	total += 3 // the bug patterns, the options and the extra options
	if !accessible {
		total++ // the api token
	}
	if len(s.opts) > 0 {
		total++
	}
	add := func(f huh.Field, check func() error, isList bool) {
		s.fields, s.checks, s.list = append(s.fields, f), append(s.checks, check), append(s.list, isList)
	}
	// lineMode makes a check judge an empty answer as the prefilled value it
	// becomes: huh's line mode checks the raw line before that happens.
	lineMode := func(rule func(string) error, prefill *string) func(string) error {
		if !accessible {
			return rule
		}
		return func(v string) error {
			if v == "" {
				v = *prefill
			}
			return rule(v)
		}
	}

	for _, f := range profileFields {
		if !formText(f) {
			continue
		}
		v := *p.strField(f.key)
		s.values[f.key] = &v
		rule := profileFieldRule(f.key)
		field := formrun.NewHintedInput(huh.NewInput().Title(fieldTitles[f.key]).Value(&v).Validate(lineMode(rule, &v)), total)
		add(field, func() error { return rule(v) }, false)
		if f.key == "server" && !accessible {
			// The api token, right after the server (D-29): a password-style input
			// that is never prefilled, so the stored token is never drawn.
			s.tokenField = formrun.NewHintedInput(huh.NewInput().Title(tokenTitle).
				EchoMode(huh.EchoModePassword).Value(&s.token).Validate(checkTokenInput), total)
			add(s.tokenField, func() error { return checkTokenInput(s.token) }, false)
		}
	}

	// The bug patterns (D-26): the old bug_from_branch shows as the first line
	// (D-22). The description is the live sample check against the branch and
	// the last commit subject, read once when the form opens.
	s.patterns = formatPatternLines(p.effectivePatterns())
	prefilled := s.patterns
	branch, subject := sampleSources()
	patternRule := func(text string) error { _, err := parsePatternLines(text); return err }
	patternField := huh.NewText().Title("bug patterns (one per line; REGEX or REGEX => TEMPLATE)").
		Value(&s.patterns).Lines(3).CharLimit(8192).ExternalEditor(false).Validate(lineMode(patternRule, &prefilled)).
		DescriptionFunc(func() string { return patternSample(s.patterns, branch, subject) }, &s.patterns)
	add(&hintedText{patternField, total}, func() error { return patternRule(s.patterns) }, false)

	// The on/off options: one multi-select; the ticked ones are the true booleans,
	// and bug_detect is ticked while detection is on.
	var onOffOpts []huh.Option[string]
	for _, f := range profileFields {
		if f.boolean {
			onOffOpts = append(onOffOpts, huh.NewOption(optionTitles[f.key], f.key))
			if *p.boolField(f.key) {
				s.onOff = append(s.onOff, f.key)
			}
		}
	}
	onOffOpts = append(onOffOpts, huh.NewOption(optionTitles[bugDetectKey], bugDetectKey))
	if p.detectOn() {
		s.onOff = append(s.onOff, bugDetectKey)
	}
	// The height is explicit, as in the scan checklist: huh v2.0.3 subtracts the
	// title from an options-only height and would draw one row too few.
	optSel := huh.NewMultiSelect[string]().Title("options (space picks)").Options(onOffOpts...).Value(&s.onOff).
		Height(len(onOffOpts) + 1)
	add(formrun.NewHintedList(optSel, total, len(s.fields)), nil, true)

	s.extra = strings.Join(p.Extra, "\n")
	extraField := huh.NewText().Title("extra options (one per line, alt+enter adds a line)").
		Value(&s.extra).Lines(3).CharLimit(8192).ExternalEditor(false).Validate(checkExtraLines)
	add(&hintedText{extraField, total}, func() error { return checkExtraLines(s.extra) }, false)

	if len(s.opts) > 0 {
		var ro []huh.Option[string]
		for _, o := range s.opts {
			ro = append(ro, huh.NewOption(o.label, o.key))
			if linked[o.key] {
				s.picks = append(s.picks, o.key)
			}
		}
		sel := huh.NewMultiSelect[string]().Title("linked repos (space picks)").Options(ro...).Value(&s.picks).
			Height(min(len(ro), 8) + 1)
		add(formrun.NewHintedList(sel, total, len(s.fields)), nil, true)
	}

	if accessible {
		// Accessible mode draws no group title; say what the form is for. huh's
		// line mode cannot ask for a hidden value without a terminal file
		// (research C8), so the token is set with the flag instead.
		fmt.Fprintln(out, title)
		fmt.Fprintf(out, "api token: set it with %s profile edit %s --api-token=...\n", interruptName, matcher.Sanitize(p.Name))
	}
	s.form = huh.NewForm(huh.NewGroup(s.fields...).Title(title))
	return s
}

// apply stores the answers in p and returns the set of repo names ticked (nil
// when no repos were offered). The bug patterns are stored as bug_patterns and
// the old bug_from_branch is cleared (D-22). bug_detect changes only when its
// tick differs from the profile's state: unticked stores off, ticked clears an
// off (unset is on), so a hand-written spelling survives an unchanged form.
func (s *profileFormState) apply(p *Profile) (map[string]bool, error) {
	ps, err := parsePatternLines(s.patterns)
	if err != nil {
		return nil, err
	}
	for _, f := range profileFields {
		switch {
		case f.boolean:
			*p.boolField(f.key) = slices.Contains(s.onOff, f.key)
		case formText(f):
			*p.strField(f.key) = strings.TrimSpace(*s.values[f.key])
		}
	}
	if on := slices.Contains(s.onOff, bugDetectKey); on != p.detectOn() {
		p.BugDetect = "off"
		if on {
			p.BugDetect = ""
		}
	}
	p.BugPatterns, p.BugFromBranch = ps, ""
	if s.tokenField != nil {
		p.APIToken = applyTokenInput(p.APIToken, strings.TrimSpace(s.token))
	}
	p.Extra = extraLines(s.extra)
	if len(s.opts) == 0 {
		return nil, nil
	}
	picked := map[string]bool{}
	for _, k := range s.picks {
		picked[k] = true
	}
	return picked, nil
}

// profileForm asks for every field of p on tty, prefilled with its current values,
// and the repos the profile applies to when repos is not empty (linked holds the
// repo names that start ticked). The answers are stored in p only when the form is
// saved; picked is the set of repo names ticked at the end (nil when no repos were
// offered). Enter saves from any field once every field is valid; Esc and Ctrl-C
// cancel (formrun.ErrFormCancelled); a signal ends the process (exitForSignal).
// title heads the form. The name of p is not asked: it was given on the command line.
func profileForm(tty *os.File, title string, p *Profile, repos []protocol.RepoListEntry, linked map[string]bool) (picked map[string]bool, err error) {
	s := buildProfileForm(tty, title, p, repos, linked)
	err = formrun.RunFormWith(tty, s.form, formrun.FieldsFilter(s.form, s.fields, s.checks, s.list))
	var interrupted *formrun.InterruptedError
	if errors.As(err, &interrupted) {
		exitForSignal(interruptName, interrupted.Signal)
		return nil, formrun.ErrFormCancelled
	}
	if err != nil {
		return nil, err
	}
	return s.apply(p)
}

// interruptName is the user's name for the command that is running; the verbs set
// it before a form can open, so the interrupted line names what the user typed.
var interruptName = "review"
