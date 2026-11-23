package repoaddon

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"runtime/debug"
	"slices"
	"strings"
	"sync"
	"syscall"

	"charm.land/bubbles/v2/key"
	tea "charm.land/bubbletea/v2"
	"charm.land/huh/v2"
)

// openTTY opens the controlling terminal for reading and writing. It is a
// variable so host tests never touch a developer's terminal; a terminal is
// available exactly when it succeeds (D-03).
var openTTY = func() (*os.File, error) {
	return os.OpenFile("/dev/tty", os.O_RDWR, 0)
}

// ErrFormCancelled is returned when the user abandoned a form or a selection
// (Esc or Ctrl-C, or end of input). Callers map it to exit 130 and write nothing.
var ErrFormCancelled = errors.New("cancelled")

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

// allFields is every field of the add and edit forms.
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
			value, check := s.Value, s.Validate
			s.Validate = func(in string) error {
				if in == "" {
					in = *value
				}
				return check(in)
			}
		}
		out = append(out, s)
	}
	return out
}

// isAccessible reports whether huh will use its line-based mode: it does so
// itself when TERM is dumb.
func isAccessible() bool { return os.Getenv("TERM") == "dumb" }

// profileForm asks for the named fields of p on tty, prefilled with their
// current values, and stores the answers in p. title heads the form. A
// password in the remote is shown masked and restored if the user keeps it.
func profileForm(tty *os.File, title string, p *Profile, fields []string) error {
	accessible := isAccessible()
	secret, shown := p.Remote, RedactURL(p.Remote)
	masked := HasPassword(secret) && slices.Contains(fields, fieldRemote)
	if masked {
		p.Remote = shown
	}
	var inputs []huh.Field
	specs := formSpecs(p, fields, accessible)
	for _, s := range specs {
		inputs = append(inputs, huh.NewInput().Title(s.Title).Value(s.Value).Validate(s.Validate))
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
	for _, s := range formSpecs(p, fields, false) {
		*s.Value = strings.TrimSpace(*s.Value)
	}
	return nil
}

// eofReader reports, on hit, that its source reached end of input. In accessible
// mode huh swallows end of input, keeps the default and asks the next field,
// which would register a profile the user never confirmed (and block again on
// the next read of a terminal).
type eofReader struct {
	r    io.Reader
	hit  chan struct{}
	once sync.Once
}

func (e *eofReader) Read(b []byte) (int, error) {
	n, err := e.r.Read(b)
	if err != nil && n == 0 {
		e.once.Do(func() { close(e.hit) })
	}
	return n, err
}

// holdSuspendKey turns the terminal's suspend character off while a line-mode
// form is open and returns the func that puts it back. It is a variable, like
// openTTY, so host tests can observe it; the default does nothing, and
// suspend_linux.go installs the real one on Linux, the only platform the tool
// supports (other builds exist only so host tests compile on the developer's
// macOS).
var holdSuspendKey = func(tty *os.File) (restore func(), err error) {
	return func() {}, nil
}

// dropSuspend removes every 0x1a byte (Ctrl-Z) from what it reads. With the
// suspend character off, Ctrl-Z reaches the form as an ordinary byte in the line;
// it is dropped so it changes no answer (the terminal may still echo ^Z). It
// reads again when that left nothing and there was no error, so it never returns
// 0 bytes with a nil error.
type dropSuspend struct{ r io.Reader }

func (d dropSuspend) Read(b []byte) (int, error) {
	if len(b) == 0 {
		return d.r.Read(b)
	}
	for {
		n, err := d.r.Read(b)
		k := 0
		for _, c := range b[:n] {
			if c != 0x1a {
				b[k] = c
				k++
			}
		}
		if k > 0 || err != nil {
			return k, err
		}
	}
}

// formSignals is what can end a line-mode form from outside: Ctrl-C and
// Ctrl-\, which the cooked terminal turns into SIGINT and SIGQUIT for the whole
// foreground job, SIGTERM, and SIGHUP when the terminal hangs up. They are caught,
// never ignored (an ignored disposition survives exec), as clone.go does.
var formSignals = []os.Signal{syscall.SIGINT, syscall.SIGQUIT, syscall.SIGTERM, syscall.SIGHUP}

// notifyForm starts catching formSignals and returns the channel they arrive on
// and the func that stops the catch. It is a variable, like openTTY, so host
// tests can deliver a signal to runForm without signalling the test process.
var notifyForm = func() (<-chan os.Signal, func()) {
	ch := make(chan os.Signal, len(formSignals))
	signal.Notify(ch, formSignals...)
	return ch, func() { signal.Stop(ch) }
}

// exitForSignal ends the add-on after a form was ended by a signal other than
// SIGINT, only once the terminal is restored. 128 plus the signal number is what
// an interrupted clone returns and what core run reports for an add-on killed by
// that signal (exitCodeOf in internal/cli/run.go). Ending the process here skips
// the caller's remaining code, which is safe because every form runs before its
// command writes anything and the only open resource is the tty, which exit
// closes. It is a variable so host tests can observe it instead of exiting.
var exitForSignal = func(sig os.Signal) {
	fmt.Fprintf(os.Stderr, "repo: interrupted (%s); nothing written\n", sig)
	code := 130
	if s, ok := sig.(syscall.Signal); ok {
		code = 128 + int(s)
	}
	os.Exit(code)
}

// formFilter is the Bubble Tea message filter of a full-screen form. Bubble Tea
// runs it on the program's event loop before the model's Update, so a field
// resized from here is never being rendered at the same moment. A window-size
// message calls onResize (when it is not nil) with the new width and is passed
// on unchanged; Ctrl-Z is dropped; every other message is passed on unchanged.
func formFilter(onResize func(width int)) func(tea.Model, tea.Msg) tea.Msg {
	return func(_ tea.Model, msg tea.Msg) tea.Msg {
		switch m := msg.(type) {
		case tea.WindowSizeMsg:
			if onResize != nil {
				onResize(m.Width)
			}
		case tea.KeyPressMsg:
			// Ignored on purpose (user decision 2026-11-22, UAT G-02-1; D-14 as
			// amended): huh has no suspend handling of its own, and a suspend would
			// stop core run, the add-on and the form together, after which the shell
			// function cannot finish (docs/dev/architecture.md "The picker"). The
			// line-mode forms get the same rule in runForm's line-mode branch.
			if m.String() == "ctrl+z" {
				return nil
			}
		}
		return msg
	}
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
// Esc and Ctrl-C are huh's Quit binding (see runFormBody). fields and specs are
// the inputs of f and the rules they were built from, in the same order. The
// filter runs on the program's event loop before Update, so it may move focus
// itself without racing the form.
func profileFormFilter(f *huh.Form, fields []huh.Field, specs []fieldSpec) func(tea.Model, tea.Msg) tea.Msg {
	base := formFilter(nil)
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
		switch k.String() {
		case "up", "ctrl+k", "ctrl+p":
			cur := focused()
			if cur == 0 {
				return nil
			}
			if cur < 0 {
				return tea.KeyPressMsg{Code: tea.KeyTab, Mod: tea.ModShift}
			}
			return moveFocus(f.PrevField)
		case "down", "ctrl+j", "ctrl+n":
			cur := focused()
			if cur == len(fields)-1 {
				return nil
			}
			if cur < 0 || specs[cur].Validate(*specs[cur].Value) != nil {
				// huh's own Tab: it checks the field it leaves and shows the error.
				return tea.KeyPressMsg{Code: tea.KeyTab}
			}
			return moveFocus(f.NextField)
		case "enter":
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

// runForm runs f on tty with the multi-select keys of huh (scan and import).
// Cancelling it (Esc or Ctrl-C in the full-screen form, Ctrl-C or Ctrl-D in line
// mode) returns ErrFormCancelled. onResize, when not nil, is called with the
// terminal width on every window-size message of the full-screen form; the line
// mode does not use it.
func runForm(tty *os.File, f *huh.Form, onResize func(width int)) error {
	return runFormBody(tty, f, formFilter(onResize))
}

// discardTypeAhead throws away the input already queued on tty, before a profile
// form draws (user decision 2026-11-23, "Ignore typed-ahead Enter"). It is a
// variable, like holdSuspendKey, so host tests can observe it; the default does
// nothing, and formflush_linux.go installs the real one on Linux, the only
// platform the tool supports.
var discardTypeAhead = func(tty *os.File) error { return nil }

// runFormWith is the runner of the profile forms (add, edit, the clone questions,
// the duplicate-alias prompt): it discards the input typed ahead on tty, so a
// quick Enter typed before the form appeared never submits or moves a form the
// user has not seen (user decision 2026-11-23), then runs f with filter
// (profileFormFilter) in either mode. If the discard fails the form is not
// opened, so nothing is drawn or written (fail closed). The scan and import
// multi-selects use runForm, which keeps the input.
func runFormWith(tty *os.File, f *huh.Form, filter func(tea.Model, tea.Msg) tea.Msg) error {
	if err := discardTypeAhead(tty); err != nil {
		return fmt.Errorf("discard typed-ahead input: %w", err)
	}
	return runFormBody(tty, f, filter)
}

// runFormBody runs f on tty: full-screen with filter in front of the form, or
// huh's line mode, which has no keys and does not use filter.
func runFormBody(tty *os.File, f *huh.Form, filter func(tea.Model, tea.Msg) tea.Msg) error {
	if !isAccessible() {
		// huh quits on Ctrl-C only; Esc cancels too (D-03).
		km := huh.NewDefaultKeyMap()
		km.Quit = key.NewBinding(key.WithKeys("ctrl+c", "esc"), key.WithHelp("esc", "cancel"))
		// The order matters: huh v2.0.3 Form.WithProgramOptions replaces the whole
		// option list while WithInput and WithOutput append to it, so calling it
		// after them would drop the terminal and run the form on stdin and stdout.
		err := f.WithKeyMap(km).WithProgramOptions(tea.WithFilter(filter)).WithInput(tty).WithOutput(tty).Run()
		if errors.Is(err, huh.ErrUserAborted) {
			return ErrFormCancelled
		}
		return err
	}

	// Line mode leaves the terminal cooked with ISIG on, so Ctrl-C arrives as
	// SIGINT and Ctrl-Z as the kernel's suspend signal for the whole job (core run
	// and this add-on), after which the shell function cannot finish. Ctrl-Z is
	// ignored on purpose while a form is open (docs/dev/architecture.md "The
	// picker"): the suspend character is switched off and 0x1a is dropped from the
	// lines read. Whatever ends the add-on then has to put the character back
	// first, which Go's default action for a signal and a panic in another
	// goroutine would not do, hence the catch and the panic forwarding below.
	//
	// The order matters: the catch comes first, so a signal that arrives before it
	// finds the terminal untouched and every later one waits on sigs, and no signal
	// can find the character off with nothing to put it back. The restore is
	// deferred after the catch's stop, so on every return it runs first, while the
	// signals are still caught.
	sigs, stop := notifyForm()
	defer stop()
	restore, err := holdSuspendKey(tty)
	if err != nil {
		return err
	}
	restore = sync.OnceFunc(restore)
	defer restore()
	// ended is the way out when a signal arrives: Ctrl-C is a cancellation like
	// any other; the rest restore the terminal and end the process.
	ended := func(sig os.Signal) error {
		if sig != syscall.SIGINT {
			restore()
			exitForSignal(sig)
		}
		return ErrFormCancelled
	}
	select {
	case sig := <-sigs: // arrived between the catch and the hold
		return ended(sig)
	default:
	}

	in := &eofReader{r: dropSuspend{tty}, hit: make(chan struct{})}
	done := make(chan error, 1)
	crashed := make(chan string, 1)
	go func() {
		// huh runs every field, its validator and the reads on this goroutine and
		// recovers nothing; a panic here would end the process without running
		// runForm's deferred restore, so it is forwarded to runForm's goroutine.
		defer func() {
			if r := recover(); r != nil {
				crashed <- fmt.Sprintf("%v\n\n%s", r, debug.Stack())
			}
		}()
		done <- f.WithAccessible(true).WithInput(in).WithOutput(tty).Run()
	}()
	select {
	case err := <-done:
		select {
		case <-in.hit: // end of input at the last prompt is a cancellation too
			return ErrFormCancelled
		default:
		}
		if errors.Is(err, huh.ErrUserAborted) {
			return ErrFormCancelled
		}
		return err
	case <-in.hit:
		// The form goroutine stays blocked in its next read; the process is about
		// to exit with the cancellation.
		return ErrFormCancelled
	case sig := <-sigs:
		return ended(sig)
	case p := <-crashed:
		panic(p)
	}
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
