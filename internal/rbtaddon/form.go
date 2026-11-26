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

// fieldTitles are the words the form uses for each text field of a profile.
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
	// The two bug lines are the wrapper's own and optional: Enter skips them.
	"bug_from_branch": "bug from branch (regex, optional)",
	"bug_url":         "bug link (URL with {id}, optional)",
}

// formText reports whether a profile field is one of the form's text lines.
// api_token and bug_detect are not: the token needs a hidden input that is never
// prefilled (D-29) and bug_detect an on/off choice (D-26); until the form has
// those, it leaves both fields as they are.
func formText(f fieldFlag) bool {
	return !f.boolean && f.key != "api_token" && f.key != "bug_detect"
}

// profileFieldRule is the check a text line of the profile form applies to what
// was typed: the two bug lines have their own rules (an empty line is fine for
// both), every other line is a plain value.
func profileFieldRule(key string) func(string) error {
	switch key {
	case "bug_from_branch":
		return checkBugFromBranch
	case "bug_url":
		return checkBugURL
	}
	name := strings.ReplaceAll(key, "_", "-")
	return func(s string) error { return checkValue(name, s) }
}

// optionTitles are the words for the four on/off options, in profileFields order.
var optionTitles = map[string]string{
	"markdown":      "markdown (post text as Markdown)",
	"publish":       "publish (on every post)",
	"open":          "open (the review in a browser on every post)",
	"disable_proxy": "disable proxy",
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

// listHint is the footer of a multi-select field: its own keys, then the form's.
func listHint() []key.Binding {
	return []key.Binding{
		key.NewBinding(key.WithKeys("space", "x"), key.WithHelp("space", "pick")),
		key.NewBinding(key.WithKeys("up", "down"), key.WithHelp("↑/↓", "move in the list")),
		key.NewBinding(key.WithKeys("tab", "shift+tab"), key.WithHelp("tab", "next field")),
		key.NewBinding(key.WithKeys(formrun.SubmitKeys...), key.WithHelp("enter", "save")),
		key.NewBinding(key.WithKeys(formrun.CancelKeys...), key.WithHelp("esc", "cancel")),
	}
}

// hintedList is a huh multi-select whose footer says what the form's keys really
// do (inside a list the arrows move its cursor; Tab leaves it).
type hintedList struct{ *huh.MultiSelect[string] }

func (h *hintedList) KeyBinds() []key.Binding { return listHint() }

func (h *hintedList) Update(msg tea.Msg) (huh.Model, tea.Cmd) {
	m, cmd := h.MultiSelect.Update(msg)
	if ms, ok := m.(*huh.MultiSelect[string]); ok {
		h.MultiSelect = ms
	}
	return h, cmd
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

// profileForm asks for every field of p on tty, prefilled with its current values,
// and the repos the profile applies to when repos is not empty (linked holds the
// repo names that start ticked). The answers are stored in p only when the form is
// saved; picked is the set of repo names ticked at the end (nil when no repos were
// offered). Enter saves from any field once every field is valid; Esc and Ctrl-C
// cancel (formrun.ErrFormCancelled); a signal ends the process (exitForSignal).
// title heads the form. The name of p is not asked: it was given on the command line.
func profileForm(tty *os.File, title string, p *Profile, repos []protocol.RepoListEntry, linked map[string]bool) (picked map[string]bool, err error) {
	accessible := formrun.IsAccessible()
	opts := repoOptions(repos)
	total := 0
	for _, f := range profileFields {
		if formText(f) {
			total++
		}
	}
	total += 2 // the on/off options and the extra options
	if len(opts) > 0 {
		total++
	}

	var (
		fields []huh.Field
		checks []func() error
		list   []bool
	)
	add := func(f huh.Field, check func() error, isList bool) {
		fields, checks, list = append(fields, f), append(checks, check), append(list, isList)
	}

	values := map[string]*string{}
	for _, f := range profileFields {
		if !formText(f) {
			continue
		}
		v := *p.strField(f.key)
		values[f.key] = &v
		rule := profileFieldRule(f.key)
		validate := rule
		if accessible {
			// huh's line mode checks the raw line before an empty one becomes the
			// prefilled value, so an empty answer is judged as the value it becomes.
			validate = func(s string) error {
				if s == "" {
					s = v
				}
				return rule(s)
			}
		}
		field := formrun.NewHintedInput(huh.NewInput().Title(fieldTitles[f.key]).Value(&v).Validate(validate), total)
		add(field, func() error { return rule(v) }, false)
	}

	// The on/off options: one multi-select, the ticked ones are the true booleans.
	var onOff []string
	var onOffOpts []huh.Option[string]
	for _, f := range profileFields {
		if f.boolean {
			onOffOpts = append(onOffOpts, huh.NewOption(optionTitles[f.key], f.key))
			if *p.boolField(f.key) {
				onOff = append(onOff, f.key)
			}
		}
	}
	// The height is explicit, as in the scan checklist: huh v2.0.3 subtracts the
	// title from an options-only height and would draw one row too few.
	optSel := huh.NewMultiSelect[string]().Title("options (space picks)").Options(onOffOpts...).Value(&onOff).
		Height(len(onOffOpts) + 1)
	add(&hintedList{optSel}, nil, true)

	extra := strings.Join(p.Extra, "\n")
	extraRule := checkExtraLines
	extraField := huh.NewText().Title("extra options (one per line, alt+enter adds a line)").
		Value(&extra).Lines(3).CharLimit(8192).ExternalEditor(false).Validate(extraRule)
	add(&hintedText{extraField, total}, func() error { return extraRule(extra) }, false)

	var picks []string
	if len(opts) > 0 {
		var ro []huh.Option[string]
		for _, o := range opts {
			ro = append(ro, huh.NewOption(o.label, o.key))
			if linked[o.key] {
				picks = append(picks, o.key)
			}
		}
		sel := huh.NewMultiSelect[string]().Title("linked repos (space picks)").Options(ro...).Value(&picks).
			Height(min(len(ro), 8) + 1)
		add(&hintedList{sel}, nil, true)
	}

	if accessible {
		// Accessible mode draws no group title; say what the form is for.
		fmt.Fprintln(tty, title)
	}
	form := huh.NewForm(huh.NewGroup(fields...).Title(title))
	err = formrun.RunFormWith(tty, form, formrun.FieldsFilter(form, fields, checks, list))
	var interrupted *formrun.InterruptedError
	if errors.As(err, &interrupted) {
		exitForSignal(interruptName, interrupted.Signal)
		return nil, formrun.ErrFormCancelled
	}
	if err != nil {
		return nil, err
	}

	for _, f := range profileFields {
		switch {
		case f.boolean:
			*p.boolField(f.key) = slices.Contains(onOff, f.key)
		case formText(f):
			*p.strField(f.key) = strings.TrimSpace(*values[f.key])
		}
	}
	p.Extra = extraLines(extra)
	if len(opts) > 0 {
		picked = map[string]bool{}
		for _, k := range picks {
			picked[k] = true
		}
	}
	return picked, nil
}

// interruptName is the user's name for the command that is running; the verbs set
// it before a form can open, so the interrupted line names what the user typed.
var interruptName = "review"

// RED scaffold (replaced in the GREEN commit): the names the tests use, with no
// behaviour.
type profileFormState struct {
	fields   []huh.Field
	checks   []func() error
	list     []bool
	values   map[string]*string
	onOff    []string
	patterns string
}

var sampleSources = func() (branch, subject string) { return "", "" }

func buildProfileForm(_ io.Writer, _ string, _ *Profile, _ []protocol.RepoListEntry, _ map[string]bool) *profileFormState {
	return &profileFormState{values: map[string]*string{}}
}

func (s *profileFormState) apply(*Profile) (map[string]bool, error) { return nil, nil }

func parsePatternLine(string) (BugPattern, error) { return BugPattern{}, nil }

func parsePatternLines(string) ([]BugPattern, error) { return nil, nil }

func formatPatternLines([]BugPattern) string { return "" }

func patternSample(_, _, _ string) string { return "" }
