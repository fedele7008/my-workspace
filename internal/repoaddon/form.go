package repoaddon

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"sync"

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
		{fieldRemote, "Remote URL", &p.Remote, required("remote")},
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
	for _, s := range formSpecs(p, fields, accessible) {
		inputs = append(inputs, huh.NewInput().Title(s.Title).Value(s.Value).Validate(s.Validate))
	}
	if accessible {
		// Accessible mode draws no group title; say what the form is for.
		fmt.Fprintln(tty, title)
	}
	err := runForm(tty, huh.NewForm(huh.NewGroup(inputs...).Title(title)), nil)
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

// runForm runs f on tty. Cancelling it (Esc or Ctrl-C in the full-screen form,
// Ctrl-C or Ctrl-D in line mode) returns ErrFormCancelled. onResize, when not
// nil, is called with the terminal width on every window-size message of the
// full-screen form; the line mode does not use it.
func runForm(tty *os.File, f *huh.Form, onResize func(width int)) error {
	if !isAccessible() {
		// huh quits on Ctrl-C only; Esc cancels too (D-03).
		km := huh.NewDefaultKeyMap()
		km.Quit = key.NewBinding(key.WithKeys("ctrl+c", "esc"), key.WithHelp("esc", "cancel"))
		// The order matters: huh v2.0.3 Form.WithProgramOptions replaces the whole
		// option list while WithInput and WithOutput append to it, so calling it
		// after them would drop the terminal and run the form on stdin and stdout.
		err := f.WithKeyMap(km).WithProgramOptions(tea.WithFilter(formFilter(onResize))).WithInput(tty).WithOutput(tty).Run()
		if errors.Is(err, huh.ErrUserAborted) {
			return ErrFormCancelled
		}
		return err
	}

	// Line mode leaves the terminal cooked, so Ctrl-C arrives as SIGINT: take it
	// here instead of dying, so every caller sees the same cancellation.
	in := &eofReader{r: tty, hit: make(chan struct{})}
	sigs := make(chan os.Signal, 1)
	signal.Notify(sigs, os.Interrupt)
	defer signal.Stop(sigs)
	done := make(chan error, 1)
	go func() { done <- f.WithAccessible(true).WithInput(in).WithOutput(tty).Run() }()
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
	case <-sigs:
		return ErrFormCancelled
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
