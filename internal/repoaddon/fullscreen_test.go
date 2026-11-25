package repoaddon

import (
	"errors"
	"io"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"charm.land/bubbles/v2/help"
	tea "charm.land/bubbletea/v2"
	"charm.land/huh/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/creack/pty"

	"my-workspace/internal/formrun"
)

// keysFunc plays keys against a running full-screen form: drawn waits for text
// on the terminal, press sends one key and waits for the form's answer.
type keysFunc = func(master *os.File, drawn func(string) bool, press func(key string) bool)

// fullScreenRun runs profileForm over fullProfile() on a pty with TERM set, plays
// keys, and returns the profile and the error the form ended with.
//
// It is an in-process widget test on a pty pair: no shell is started and nothing
// is read from or written to disk. CLAUDE.md keeps integration tests in Docker;
// the user approved on 2026-11-23 that exactly TestFormFullScreen and
// TestProfileFormKeys run on the host too (the real-shell proof of the keys is in
// test/shelltest). Without a pty the tests skip.
func fullScreenRun(t *testing.T, keys keysFunc) (Profile, error) {
	t.Helper()
	master, slave, err := pty.Open()
	if err != nil {
		t.Skipf("no pty: %v", err)
	}
	defer master.Close()
	defer slave.Close()
	_ = pty.Setsize(master, &pty.Winsize{Rows: 40, Cols: 120})
	t.Setenv("TERM", "xterm-256color")
	var mu sync.Mutex
	var buf strings.Builder
	screen := func() string { mu.Lock(); defer mu.Unlock(); return buf.String() }
	got := make(chan struct{}, 64)
	go func() {
		b := make([]byte, 4096)
		for {
			n, err := master.Read(b)
			if n > 0 {
				mu.Lock()
				buf.Write(b[:n])
				mu.Unlock()
				select {
				case got <- struct{}{}:
				default:
				}
			}
			if err != nil {
				return
			}
		}
	}()
	p := fullProfile()
	done := make(chan error, 1)
	go func() { done <- profileForm(slave, "Register ~/work/prod-7.2", &p, allFields) }()
	drawn := func(s string) bool {
		deadline := time.After(10 * time.Second)
		for {
			// The hint draws a key and its text in different styles, so the raw
			// stream has escape sequences between them: match the stripped text too.
			if cur := screen(); strings.Contains(cur, s) || strings.Contains(ansi.Strip(cur), s) {
				return true
			}
			select {
			case <-got:
			case <-deadline:
				return false
			}
		}
	}
	// press sends one key and waits until the form has answered it with new
	// output, so a key is never sent before the form read the previous one
	// (no fixed sleeps; false means the form did not redraw within 5 s).
	press := func(key string) bool {
		before := len(screen())
		_, _ = io.WriteString(master, key)
		deadline := time.After(5 * time.Second)
		for len(screen()) <= before {
			select {
			case <-got:
			case <-deadline:
				return false
			}
		}
		return true
	}
	keys(master, drawn, press)
	select {
	case err := <-done:
		return p, err
	case <-time.After(15 * time.Second):
		t.Fatalf("form did not finish; screen so far:\n%q", screen())
		return p, nil
	}
}

// TestFormFullScreen drives the real full-screen (non line mode) form on a pty:
// it draws the prefilled values on the terminal, one Enter on the first field
// submits them (D-13), and Esc on another run cancels.
func TestFormFullScreen(t *testing.T) {
	t.Run("enter on the first field submits", func(t *testing.T) {
		p, err := fullScreenRun(t, func(m *os.File, drawn func(string) bool, press func(string) bool) {
			if !drawn("release/7.2") {
				t.Error("the prefilled ref was never drawn on the terminal")
			}
			// Enter submits from any field once every field is valid (D-13). The
			// form closes, so there may be no further output to wait for.
			_, _ = io.WriteString(m, "\r")
		})
		if err != nil {
			t.Fatal(err)
		}
		if p != fullProfile() {
			t.Errorf("answers = %+v, want the prefilled profile", p)
		}
	})
	t.Run("the hint line names the real keys", func(t *testing.T) {
		_, err := fullScreenRun(t, func(m *os.File, drawn func(string) bool, press func(string) bool) {
			if !drawn("enter save") || !drawn("esc cancel") {
				t.Error("the hint line (enter save, esc cancel) was never drawn on the terminal")
			}
			_, _ = io.WriteString(m, "\x1b")
		})
		if !errors.Is(err, ErrFormCancelled) {
			t.Errorf("err = %v, want ErrFormCancelled", err)
		}
	})
	t.Run("esc cancels", func(t *testing.T) {
		_, err := fullScreenRun(t, func(m *os.File, drawn func(string) bool, press func(string) bool) {
			drawn("release/7.2")
			// Tab moves to the next field: once the form has redrawn for it, it is
			// certainly reading keys, and Esc cannot be lost.
			if !press("\t") {
				t.Error("the form did not react to Tab")
			}
			_, _ = io.WriteString(m, "\x1b")
		})
		if !errors.Is(err, ErrFormCancelled) {
			t.Errorf("err = %v, want ErrFormCancelled", err)
		}
	})
}

// TestProfileFormKeys (D-13): the movement and submit keys of the full-screen
// profile form. A character typed after a move lands in the field that move
// reached, so the final profile shows where each key went; every typed character
// is sent with press, which waits for the redraw it causes, so no key is sent
// before the form has read the previous one. Same host-run exemption as
// TestFormFullScreen (see fullScreenRun).
func TestProfileFormKeys(t *testing.T) {
	// typeAfter sends each key then the matching character.
	typeAfter := func(t *testing.T, press func(string) bool, steps ...[2]string) {
		t.Helper()
		for _, st := range steps {
			if !press(st[0]) {
				t.Fatalf("the form did not react to %q", st[0])
			}
			if !press(st[1]) {
				t.Fatalf("the form did not take %q after %q", st[1], st[0])
			}
		}
	}
	const (
		down = "\x1b[B"
		up   = "\x1b[A"
	)
	remote := fullProfile().Remote

	t.Run("down, ctrl-j and ctrl-n go to the next field", func(t *testing.T) {
		p, err := fullScreenRun(t, func(m *os.File, drawn func(string) bool, press func(string) bool) {
			drawn("release/7.2")
			typeAfter(t, press, [2]string{down, "a"}, [2]string{"\n", "b"}, [2]string{"\x0e", "c"})
			_, _ = io.WriteString(m, "\r")
		})
		if err != nil {
			t.Fatal(err)
		}
		want := fullProfile()
		want.Project, want.Version, want.Remote = "proda", "7.2b", remote+"c"
		if p != want {
			t.Errorf("answers = %+v, want %+v", p, want)
		}
	})

	t.Run("a key typed in the same write as a move lands in the new field", func(t *testing.T) {
		p, err := fullScreenRun(t, func(m *os.File, drawn func(string) bool, press func(string) bool) {
			drawn("release/7.2")
			_, _ = io.WriteString(m, "\x0eX\x0eY\r")
		})
		if err != nil {
			t.Fatal(err)
		}
		want := fullProfile()
		want.Project, want.Version = "prodX", "7.2Y"
		if p != want {
			t.Errorf("answers = %+v, want %+v", p, want)
		}
	})

	t.Run("up, ctrl-k and ctrl-p go to the previous field", func(t *testing.T) {
		p, err := fullScreenRun(t, func(m *os.File, drawn func(string) bool, press func(string) bool) {
			drawn("release/7.2")
			for i := range 4 { // Alias to Branch or tag
				if !press("\x0e") {
					t.Fatalf("no reaction to ctrl-n %d", i+1)
				}
			}
			typeAfter(t, press, [2]string{up, "a"}, [2]string{"\x0b", "b"}, [2]string{"\x10", "c"})
			_, _ = io.WriteString(m, "\r")
		})
		if err != nil {
			t.Fatal(err)
		}
		want := fullProfile()
		want.Project, want.Version, want.Remote = "prodc", "7.2b", remote+"a"
		if p != want {
			t.Errorf("answers = %+v, want %+v", p, want)
		}
	})

	t.Run("ctrl-k on a prefilled field moves up and deletes nothing", func(t *testing.T) {
		p, err := fullScreenRun(t, func(m *os.File, drawn func(string) bool, press func(string) bool) {
			drawn("release/7.2")
			for i := range 3 { // Alias to Remote URL
				if !press("\x0e") {
					t.Fatalf("no reaction to ctrl-n %d", i+1)
				}
			}
			// Ctrl-A puts the cursor at the start, where a kill-line would delete
			// the whole remote.
			if !press("\x01") {
				t.Fatal("no reaction to ctrl-a")
			}
			if !press("\x0b") {
				t.Fatal("no reaction to ctrl-k")
			}
			_, _ = io.WriteString(m, "\r")
		})
		if err != nil {
			t.Fatal(err)
		}
		if p != fullProfile() {
			t.Errorf("answers = %+v, want the prefilled profile (ctrl-k must not delete text)", p)
		}
	})

	t.Run("enter on an invalid form goes to the first invalid field", func(t *testing.T) {
		var shown bool
		_, err := fullScreenRun(t, func(m *os.File, drawn func(string) bool, press func(string) bool) {
			drawn("release/7.2")
			for i := range 4 { // Alias to Branch or tag
				if !press("\x0e") {
					t.Fatalf("no reaction to ctrl-n %d", i+1)
				}
			}
			if !press("\x05\x15") { // clear the ref
				t.Fatal("no reaction to clearing the ref")
			}
			if !press(up) { // Version; the empty ref is not checked on the way out
				t.Fatal("no reaction to up")
			}
			// Enter on Version: the form must not submit, it takes the user to the
			// empty ref and draws the error.
			_, _ = io.WriteString(m, "\r")
			shown = drawn("ref is required")
			_, _ = io.WriteString(m, "\x1b")
		})
		if !shown {
			t.Error("the ref error was never drawn")
		}
		if !errors.Is(err, ErrFormCancelled) {
			t.Errorf("err = %v, want ErrFormCancelled (the form must not have submitted)", err)
		}
	})

	t.Run("esc cancels", func(t *testing.T) {
		_, err := fullScreenRun(t, func(m *os.File, drawn func(string) bool, press func(string) bool) {
			drawn("release/7.2")
			if !press("\x0e") {
				t.Fatal("no reaction to ctrl-n")
			}
			_, _ = io.WriteString(m, "\x1b")
		})
		if !errors.Is(err, ErrFormCancelled) {
			t.Errorf("err = %v, want ErrFormCancelled", err)
		}
	})

	t.Run("ctrl-z is ignored", func(t *testing.T) {
		p, err := fullScreenRun(t, func(m *os.File, drawn func(string) bool, press func(string) bool) {
			drawn("release/7.2")
			// The first byte is dropped by the form; the Enter that follows submits.
			_, _ = io.WriteString(m, "\x1a\r")
		})
		if err != nil {
			t.Fatalf("ctrl-z ended the form: %v", err)
		}
		if p != fullProfile() {
			t.Errorf("answers = %+v, want the prefilled profile", p)
		}
	})
}

// TestProfileFormFilterEnter drives the filter without a terminal: Enter on a
// valid form submits, and on an invalid one it walks focus to the first invalid
// field, forward or backward (T-03.1-03).
func TestProfileFormFilterEnter(t *testing.T) {
	build := func(p *Profile) (*huh.Form, []huh.Field, []fieldSpec) {
		specs := formSpecs(p, allFields, false)
		var inputs []huh.Field
		for _, s := range specs {
			inputs = append(inputs, huh.NewInput().Title(s.Title).Value(s.Value).Validate(s.Validate))
		}
		f := huh.NewForm(huh.NewGroup(inputs...))
		f.Init()
		return f, inputs, specs
	}
	focus := func(f *huh.Form, inputs []huh.Field, i int) {
		for n := 0; n < len(inputs) && f.GetFocusedField() != inputs[i]; n++ {
			if indexOf(inputs, f.GetFocusedField()) < i {
				f.NextField()
			} else {
				f.PrevField()
			}
		}
		if f.GetFocusedField() != inputs[i] {
			t.Fatalf("could not focus field %d", i)
		}
	}
	enter := tea.KeyPressMsg{Code: tea.KeyEnter}

	t.Run("valid form submits", func(t *testing.T) {
		p := fullProfile()
		f, inputs, specs := build(&p)
		filter := specFilter(f, inputs, specs)
		focus(f, inputs, 2)
		msg := filter(nil, enter)
		if _, ok := msg.(tea.KeyPressMsg); ok || msg == nil {
			t.Errorf("filter returned %T, want a message that ends the form", msg)
		}
		if f.State != huh.StateCompleted {
			t.Errorf("form state = %v, want completed", f.State)
		}
	})
	t.Run("invalid field below walks down", func(t *testing.T) {
		p := fullProfile()
		p.Ref = ""
		f, inputs, specs := build(&p)
		filter := specFilter(f, inputs, specs)
		focus(f, inputs, 1)
		msg := filter(nil, enter)
		if _, ok := msg.(tea.BatchMsg); !ok {
			t.Fatalf("filter returned %T, want a batch that follows the move with an Enter", msg)
		}
		if f.GetFocusedField() != inputs[4] || f.State != huh.StateNormal {
			t.Errorf("focus = field %d, state %v; want field 4, normal", indexOf(inputs, f.GetFocusedField()), f.State)
		}
	})
	t.Run("invalid field above walks up", func(t *testing.T) {
		p := fullProfile()
		p.Project = ""
		f, inputs, specs := build(&p)
		filter := specFilter(f, inputs, specs)
		focus(f, inputs, 3)
		filter(nil, enter)
		if f.GetFocusedField() != inputs[1] || f.State != huh.StateNormal {
			t.Errorf("focus = field %d, state %v; want field 1, normal", indexOf(inputs, f.GetFocusedField()), f.State)
		}
	})
	t.Run("invalid focused field is left to huh", func(t *testing.T) {
		p := fullProfile()
		p.Project = ""
		f, inputs, specs := build(&p)
		filter := specFilter(f, inputs, specs)
		focus(f, inputs, 1)
		if msg := filter(nil, enter); msg != enter {
			t.Errorf("filter returned %v, want the Enter unchanged", msg)
		}
	})
	t.Run("down from an invalid field is left to huh", func(t *testing.T) {
		p := fullProfile()
		p.Project = ""
		f, inputs, specs := build(&p)
		filter := specFilter(f, inputs, specs)
		focus(f, inputs, 1)
		msg, ok := filter(nil, tea.KeyPressMsg{Code: 'n', Mod: tea.ModCtrl}).(tea.KeyPressMsg)
		if !ok || msg.String() != "tab" || f.GetFocusedField() != inputs[1] {
			t.Errorf("filter returned %v, focus field %d; want a Tab for huh to validate and focus kept", msg, indexOf(inputs, f.GetFocusedField()))
		}
	})
	t.Run("movement at the ends does nothing", func(t *testing.T) {
		p := fullProfile()
		f, inputs, specs := build(&p)
		filter := specFilter(f, inputs, specs)
		focus(f, inputs, 0)
		if msg := filter(nil, tea.KeyPressMsg{Code: 'k', Mod: tea.ModCtrl}); msg != nil {
			t.Errorf("ctrl-k on the first field: %v, want it dropped", msg)
		}
		focus(f, inputs, len(inputs)-1)
		if msg := filter(nil, tea.KeyPressMsg{Code: 'j', Mod: tea.ModCtrl}); msg != nil {
			t.Errorf("ctrl-j on the last field: %v, want it dropped (a Tab there would submit)", msg)
		}
	})
}

func indexOf(fields []huh.Field, f huh.Field) int {
	for i, x := range fields {
		if x == f {
			return i
		}
	}
	return -1
}

// TestProfileFormHint: the hint line under the profile forms is built from the key
// lists specFilter acts on, says what those keys do, and never mentions
// huh's own next/back keys.
func TestProfileFormHint(t *testing.T) {
	render := func(fields int) string {
		return ansi.Strip(help.New().ShortHelpView(formrun.FieldKeys(fields)))
	}
	if got, want := render(6), "↑/↓ ctrl+n/p ctrl+j/k move • enter save • esc cancel"; got != want {
		t.Errorf("hint of a form = %q, want %q", got, want)
	}
	if got, want := render(1), "enter save • esc cancel"; got != want {
		t.Errorf("hint of a single input = %q, want %q", got, want)
	}
	for _, n := range []int{1, 2, 6} {
		for _, b := range formrun.FieldKeys(n) {
			h := b.Help()
			for _, bad := range []string{"shift+tab", "next", "back"} {
				if strings.Contains(h.Key, bad) || strings.Contains(h.Desc, bad) {
					t.Errorf("binding %+v mentions %q", h, bad)
				}
			}
		}
	}

	sorted := func(in ...[]string) []string {
		out := slices.Concat(in...)
		slices.Sort(out)
		return out
	}
	keys := formrun.FieldKeys(2)
	if len(keys) != 3 {
		t.Fatalf("%d bindings, want move, save, cancel", len(keys))
	}
	for i, want := range [][]string{
		sorted([]string{"up", "down", "ctrl+k", "ctrl+j", "ctrl+p", "ctrl+n"}),
		{"enter"},
		sorted([]string{"esc", "ctrl+c"}),
	} {
		if got := sorted(keys[i].Keys()); !slices.Equal(got, want) {
			t.Errorf("binding %d keys = %v, want %v", i, got, want)
		}
	}
	// ... and they are exactly the lists the filter switches on.
	if got, want := sorted(keys[0].Keys()), sorted(formrun.PrevKeys, formrun.NextKeys); !slices.Equal(got, want) {
		t.Errorf("move keys = %v, filter prev+next = %v", got, want)
	}
	if got, want := keys[1].Keys(), formrun.SubmitKeys; !slices.Equal(got, want) {
		t.Errorf("save keys = %v, filter submit = %v", got, want)
	}
	if got, want := sorted(keys[2].Keys()), sorted(formrun.CancelKeys); !slices.Equal(got, want) {
		t.Errorf("cancel keys = %v, want %v", got, want)
	}
}
