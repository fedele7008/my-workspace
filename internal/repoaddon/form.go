package repoaddon

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"

	"charm.land/bubbles/v2/key"
	tea "charm.land/bubbletea/v2"
	"charm.land/huh/v2"

	"my-workspace/internal/formrun"
)

// openTTY opens the controlling terminal for reading and writing. It is a
// variable so host tests never touch a developer's terminal; a terminal is
// available exactly when it succeeds (D-03).
var openTTY = func() (*os.File, error) {
	return os.OpenFile("/dev/tty", os.O_RDWR, 0)
}

// ErrFormCancelled is returned when the user abandoned a form or a selection
// (Esc or Ctrl-C, or end of input). Callers map it to exit 130 and write nothing.
// It is the core's value, so errors.Is holds across the two packages.
var ErrFormCancelled = formrun.ErrFormCancelled

// exitCancelled is the exit status of a cancelled form (A4).
const exitCancelled = 130

// Names of the profile fields a form can ask for, in the order they are asked.
const (
	fieldAlias   = "alias"
	fieldProject = "project"
	fieldVersion = "version"
	fieldRemote  = "remote"
	fieldRef     = "ref"
	fieldRefType = "ref_type"
)

// fieldFolder is the extra input of the edit form only: the checkout's own path.
// It is not a profile key and is not in allFields (the register form and the
// editor's key allowlist use that list); editInteractive passes it as an extra
// spec to profileForm.
const fieldFolder = "folder"

// allFields is every key a profile form can ask for (the add and edit forms; the
// edit form adds fieldFolder on top).
var allFields = []string{fieldAlias, fieldProject, fieldVersion, fieldRemote, fieldRef, fieldRefType}

// fieldSpec is one input of a profile form: its title, the profile field its
// value lives in, and the rule the answer must satisfy.
type fieldSpec struct {
	Name     string
	Title    string
	Value    *string
	Validate func(string) error
}

func noControl(s string) error {
	if strings.ContainsFunc(s, func(r rune) bool { return r < 0x20 || r == 0x7f }) {
		return errors.New("must not contain control characters")
	}
	return nil
}

func required(name string) func(string) error {
	return func(s string) error {
		if strings.TrimSpace(s) == "" {
			return fmt.Errorf("%s is required", name)
		}
		return noControl(s)
	}
}

// ValidateAliasField accepts an empty alias (none) or a valid one.
func ValidateAliasField(s string) error {
	if s == "" {
		return nil
	}
	return ValidateAlias(s)
}

// formSpecs lists the inputs for names (in the fixed order of allFields), each
// bound to the matching field of p so it starts prefilled.
//
// In accessible (line) mode huh runs the validator on the raw line before it
// substitutes the default for an empty one, so there an empty answer is judged
// as the value it will become.
func formSpecs(p *Profile, names []string, accessible bool) []fieldSpec {
	all := []fieldSpec{
		{fieldAlias, "Alias", &p.Alias, ValidateAliasField},
		{fieldProject, "Project", &p.Project, required("project")},
		{fieldVersion, "Version", &p.Version, noControl},
		{fieldRemote, "Remote URL", &p.Remote, noControl},
		{fieldRef, "Branch or tag", &p.Ref, required("ref")},
		{fieldRefType, "Ref type (branch, tag or commit)", &p.RefType, ValidateRefType},
	}
	var out []fieldSpec
	for _, s := range all {
		if !slices.Contains(names, s.Name) {
			continue
		}
		if accessible {
			s = lineModeSpec(s)
		}
		out = append(out, s)
	}
	return out
}

// lineModeSpec wraps the rule of s for huh's line mode: the raw line is checked
// before an empty one becomes the prefilled value, so an empty answer is judged as
// the value it will become.
func lineModeSpec(s fieldSpec) fieldSpec {
	value, check := s.Value, s.Validate
	s.Validate = func(in string) error {
		if in == "" {
			in = *value
		}
		return check(in)
	}
	return s
}

// isAccessible reports whether huh will use its line-based mode: it does so
// itself when TERM is dumb.
func isAccessible() bool { return formrun.IsAccessible() }

// profileForm asks for the named fields of p on tty, prefilled with their
// current values, and stores the answers in p. title heads the form. A
// password in the remote is shown masked and restored if the user keeps it. extra
// are further inputs asked after the profile's own (the edit form's Folder); they
// are bound to their own values, not to p, and trimmed like the profile fields.
func profileForm(tty *os.File, title string, p *Profile, fields []string, extra ...fieldSpec) error {
	accessible := isAccessible()
	secret, shown := p.Remote, RedactURL(p.Remote)
	masked := HasPassword(secret) && slices.Contains(fields, fieldRemote)
	if masked {
		p.Remote = shown
	}
	var inputs []huh.Field
	specs := formSpecs(p, fields, accessible)
	for _, e := range extra {
		if accessible {
			e = lineModeSpec(e)
		}
		specs = append(specs, e)
	}
	for _, s := range specs {
		inputs = append(inputs, newHintedInput(huh.NewInput().Title(s.Title).Value(s.Value).Validate(s.Validate), len(specs)))
	}
	if accessible {
		// Accessible mode draws no group title; say what the form is for.
		fmt.Fprintln(tty, title)
	}
	form := huh.NewForm(huh.NewGroup(inputs...).Title(title))
	err := runFormWith(tty, form, profileFormFilter(form, inputs, specs))
	if masked && p.Remote == shown {
		p.Remote = secret
	}
	if err != nil {
		return err
	}
	for _, s := range slices.Concat(formSpecs(p, fields, false), extra) {
		*s.Value = strings.TrimSpace(*s.Value)
	}
	return nil
}

// interruptName is the user's name for the command that is running (D-04); run
// sets it once, before any form can open, so the interrupted line names what the
// user typed and not a literal default.
var interruptName = "repo"

// exitForSignal ends the add-on after a line-mode form was ended by a signal
// other than SIGINT, only once the terminal is restored (formrun restored it
// before returning the error). 128 plus the signal number is what an interrupted
// clone returns and what core run reports for an add-on killed by that signal
// (exitCodeOf in internal/cli/run.go). Ending the process here skips the caller's
// remaining code, which is safe because every form runs before its command
// writes anything and the only open resource is the tty, which exit closes. It is
// a variable so host tests can observe it instead of exiting.
var exitForSignal = func(sig os.Signal) {
	fmt.Fprintf(os.Stderr, "%s: interrupted (%s); nothing written\n", interruptName, sig)
	code := 130
	if s, ok := sig.(syscall.Signal); ok {
		code = 128 + int(s)
	}
	os.Exit(code)
}

// formFilter is the core's message filter of a full-screen form (Ctrl-Z dropped,
// window-size forwarded to onResize); see formrun.FormFilter.
func formFilter(onResize func(width int)) func(tea.Model, tea.Msg) tea.Msg {
	return formrun.FormFilter(onResize)
}

// The keys of the profile forms. profileFormFilter acts on prevKeys, nextKeys and
// submitKeys; cancelKeys are formrun's Quit binding. profileHintKeys draws the hint
// line from these same lists.
var (
	prevKeys   = []string{"up", "ctrl+k", "ctrl+p"}
	nextKeys   = []string{"down", "ctrl+j", "ctrl+n"}
	submitKeys = []string{"enter"}
	cancelKeys = []string{"esc", "ctrl+c"}
)

// profileHintKeys is the hint line under a profile form: move (only when there is
// more than one field), save and cancel. huh's own footer would say "enter next"
// and "shift+tab back", which are not what these forms do.
func profileHintKeys(fields int) []key.Binding {
	var out []key.Binding
	if fields > 1 {
		out = append(out, key.NewBinding(key.WithKeys(slices.Concat(prevKeys, nextKeys)...), key.WithHelp("↑/↓ ctrl+n/p ctrl+j/k", "move")))
	}
	return append(out,
		key.NewBinding(key.WithKeys(submitKeys...), key.WithHelp("enter", "save")),
		key.NewBinding(key.WithKeys(cancelKeys...), key.WithHelp("esc", "cancel")),
	)
}

// hintedInput is a huh input whose footer is profileHintKeys. huh enables its own
// Prev/Next/Submit bindings by the field's position and never shows Quit, so its
// keymap alone cannot give a stable, true hint; the wrapper overrides KeyBinds and
// delegates everything else to the input.
type hintedInput struct {
	*huh.Input
	fields int
}

func newHintedInput(in *huh.Input, fields int) *hintedInput {
	return &hintedInput{Input: in, fields: fields}
}

// KeyBinds is the hint line of the form.
func (h *hintedInput) KeyBinds() []key.Binding { return profileHintKeys(h.fields) }

// Update delegates to the input and returns the wrapper itself, so huh keeps the
// wrapper (and its hint) in the group.
func (h *hintedInput) Update(msg tea.Msg) (huh.Model, tea.Cmd) {
	m, cmd := h.Input.Update(msg)
	if in, ok := m.(*huh.Input); ok {
		h.Input = in
	}
	return h, cmd
}

// profileFormFilter is the Bubble Tea message filter of the full-screen profile
// forms (add, edit, the clone questions; D-13). It keeps formFilter's rules and
// adds the form keys the user asked for:
//
//   - Down, Ctrl-J and Ctrl-N go to the next field, Up, Ctrl-K and Ctrl-P to the
//     previous one. The text input never sees them, so Ctrl-K cannot kill the
//     rest of a prefilled value (movement wins over kill-line). Leaving a field
//     downward is checked like huh's Tab: an invalid field keeps the focus and
//     shows its error. Down on the last field and Up on the first do nothing:
//     huh would submit on a Tab at the end.
//   - Enter submits from any field, but only when every field passes its rule;
//     otherwise focus goes to the first invalid field and its error is shown, and
//     nothing is submitted.
//
// Esc and Ctrl-C are huh's Quit binding (see runFormBody). The key lists the
// filter switches on are the package variables below, and the hint line under the
// form (hintedInput, profileHintKeys) is built from the same lists, so what the
// hint says is what the filter does. fields and specs are the inputs of f and the
// rules they were built from, in the same order. The filter runs on the program's
// event loop before Update, so it may move focus itself without racing the form.
func profileFormFilter(f *huh.Form, fields []huh.Field, specs []fieldSpec) func(tea.Model, tea.Msg) tea.Msg {
	base := formrun.FormFilter(nil)
	focused := func() int {
		cur := f.GetFocusedField()
		for i, fl := range fields {
			if fl == cur {
				return i
			}
		}
		return -1
	}
	return func(m tea.Model, msg tea.Msg) tea.Msg {
		msg = base(m, msg)
		k, ok := msg.(tea.KeyPressMsg)
		if !ok {
			return msg
		}
		switch name := k.String(); {
		case slices.Contains(prevKeys, name):
			cur := focused()
			if cur == 0 {
				return nil
			}
			if cur < 0 {
				return tea.KeyPressMsg{Code: tea.KeyTab, Mod: tea.ModShift}
			}
			return moveFocus(f.PrevField)
		case slices.Contains(nextKeys, name):
			cur := focused()
			if cur == len(fields)-1 {
				return nil
			}
			if cur < 0 || specs[cur].Validate(*specs[cur].Value) != nil {
				// huh's own Tab: it checks the field it leaves and shows the error.
				return tea.KeyPressMsg{Code: tea.KeyTab}
			}
			return moveFocus(f.NextField)
		case slices.Contains(submitKeys, name):
			first := -1
			for i, s := range specs {
				if s.Validate(*s.Value) != nil {
					first = i
					break
				}
			}
			if first < 0 {
				return submitForm(f)
			}
			cur := focused()
			if cur < 0 || cur == first {
				return msg // huh validates the field and shows its error
			}
			// Move to the first invalid field, then press Enter there so huh
			// validates it and draws the error. The moves are made here, at once,
			// not as queued keys: a queued key would be read by the field that is
			// still focused.
			var cmds []tea.Cmd
			for n := 0; cur != first && n < len(fields); n++ {
				if cur < first {
					cmds = append(cmds, f.NextField())
				} else {
					cmds = append(cmds, f.PrevField())
				}
				cur = focused()
			}
			cmds = append(cmds, func() tea.Msg { return tea.KeyPressMsg{Code: tea.KeyEnter} })
			return tea.BatchMsg(cmds)
		}
		return msg
	}
}

// moveFocus moves the focus of a form with step, which is f.NextField or f.PrevField,
// at once, and returns the message that gets the commands step produced run and
// the form drawn. The move is made here, on the event loop, and not by queueing
// a Tab: a queued Tab moves focus only when huh's follow-up message arrives, so
// a key typed right after it would still land in the field that was left.
func moveFocus(step func() tea.Cmd) tea.Msg {
	redraw := func() tea.Msg { return formRedrawn{} }
	return tea.BatchMsg{step(), redraw}
}

// formRedrawn is a message that changes nothing: it makes the event loop draw
// the form once more before the message that follows it in a sequence.
type formRedrawn struct{}

// submitForm submits f the way huh does when Enter is pressed on its last field,
// so the form's last frame is erased from the terminal, and returns the message
// that ends the program. If huh refuses (a field still carries an error) the
// program is ended without the erase: the values were already checked.
func submitForm(f *huh.Form) tea.Msg {
	cmd := f.NextGroup()
	if f.State != huh.StateCompleted || cmd == nil {
		return tea.QuitMsg{}
	}
	// A sequence is delivered in order and each message is processed, with its
	// redraw, before the next is read: the blank view is drawn, then Quit.
	return tea.Sequence(func() tea.Msg { return formRedrawn{} }, cmd)()
}

// runForm runs f on tty with the multi-select keys of huh (scan and import); see
// formrun.RunForm. Cancelling it returns ErrFormCancelled.
func runForm(tty *os.File, f *huh.Form, onResize func(width int)) error {
	return translateForm(formrun.RunForm(tty, f, onResize))
}

// runFormWith is the runner of the profile forms (add, edit, the clone questions,
// the duplicate-alias prompt): it discards the input typed ahead on tty before
// the form draws and fails closed when it cannot (formrun.RunFormWith). The scan
// and import multi-selects use runForm, which keeps the input.
func runFormWith(tty *os.File, f *huh.Form, filter func(tea.Model, tea.Msg) tea.Msg) error {
	return translateForm(formrun.RunFormWith(tty, f, filter))
}

// translateForm turns the core runner's interrupt into this add-on's behaviour:
// the line naming the user's command, then the exit with 128 plus the signal. The
// terminal was restored before the error came back. The cancellation the caller
// maps to exit 130 is returned when exitForSignal returns (host tests).
func translateForm(err error) error {
	var ie *formrun.InterruptedError
	if errors.As(err, &ie) {
		exitForSignal(ie.Signal)
		return ErrFormCancelled
	}
	return err
}

// inferInto fills the empty project, version, remote, ref and ref_type of p from
// the checkout at dir (D-17). A field that is already set is never replaced. The
// checkout's ref type only applies while p.Ref is the checkout's own ref: a
// different ref given by hand says nothing about what it is.
func inferInto(p *Profile, dir string, s Settings) error {
	co, err := inspectFn(dir)
	if err != nil {
		return err
	}
	if p.Remote == "" {
		p.Remote = co.Remote
	}
	if p.Ref == "" {
		p.Ref = co.Ref
	}
	if p.RefType == "" && p.Ref == co.Ref {
		p.RefType = co.RefType
	}
	if p.Project == "" {
		if p.Remote == "" {
			p.Project = filepath.Base(dir)
		} else {
			p.Project = ProjectFromRemote(p.Remote)
		}
	}
	if p.Version == "" && p.Ref != "" {
		p.Version = VersionFromRef(s.VersionRegex, p.Ref)
	}
	return nil
}
