package rbtaddon

import (
	"errors"
	"os"
	"slices"
	"strings"
	"syscall"
	"testing"

	tea "charm.land/bubbletea/v2"
	"charm.land/huh/v2"

	"my-workspace/internal/formrun"
)

// detectItems is the D-24 example: the built-in branch hit ticked, the commit hit
// not.
func detectItems() []detectItem {
	return []detectItem{
		{ID: "JIRA-12", Label: "JIRA-12   (branch JIRA-12-fix)", Ticked: true},
		{ID: "JIRA-15", Label: "JIRA-15   (commit 3f2a1c: fix null deref)"},
	}
}

// TestDetectPrompt: the pre-post checklist lists each detected ID with its source,
// the branch hit ticked, under its title; its hint names the keys that act (Enter
// posts, Esc posts without, Ctrl-C aborts), / opens no filter, Esc posts without,
// Ctrl-C aborts the post (A-WR-05), and a signal ends the wrapper before rbt runs
// (D-24).
func TestDetectPrompt(t *testing.T) {
	if detectTitle != "Detected bug IDs — add to --bugs-closed?" {
		t.Errorf("title = %q", detectTitle)
	}
	t.Run("labels, preselection and title", func(t *testing.T) {
		f := buildDetectForm(detectTitle, detectItems())
		if want := []string{"JIRA-12   (branch JIRA-12-fix)", "JIRA-15   (commit 3f2a1c: fix null deref)"}; !slices.Equal(f.labels, want) {
			t.Errorf("labels = %q, want %q", f.labels, want)
		}
		if !slices.Equal(*f.picked, []string{"JIRA-12"}) {
			t.Errorf("ticked = %q, want [JIRA-12]", *f.picked)
		}
		f.form.Init()
		if v := f.list.View(); !strings.Contains(v, detectTitle) || !strings.Contains(v, "JIRA-15") {
			t.Errorf("view lacks the title or a row:\n%s", v)
		}
	})
	t.Run("a hostile source cannot reach the terminal", func(t *testing.T) {
		f := buildDetectForm(detectTitle, []detectItem{{ID: "A-1", Label: "A-1   (commit abc: x\x1b[2Jy)"}})
		for _, l := range f.labels {
			if strings.ContainsRune(l, 0x1b) {
				t.Errorf("label holds an escape character: %q", l)
			}
		}
	})
	t.Run("the hint names the keys that act", func(t *testing.T) {
		f := buildDetectForm(detectTitle, detectItems())
		f.list.WithWidth(200)
		full := []string{"space pick", "↑/↓ ctrl+n/p move", "ctrl+a all/none", "enter post", "esc post without", "ctrl+c abort"}
		if got := helpTexts(f.list.KeyBinds()); !slices.Equal(got, full) {
			t.Errorf("wide hint = %q, want %q", got, full)
		}
		// 80 columns: the full hint would be cut, so the short one keeps enter and esc.
		f.list.WithWidth(70)
		short := []string{"space pick", "↑/↓ ctrl+n/p move", "enter post", "esc post without"}
		if got := helpTexts(f.list.KeyBinds()); !slices.Equal(got, short) {
			t.Errorf("narrow hint = %q, want %q", got, short)
		}
		if w := formrun.HintWidth(f.list.KeyBinds()); w > 70 {
			t.Errorf("narrow hint is %d columns wide, want at most 70", w)
		}
		// A-WR-05: Esc posts without; Ctrl-C aborts the post.
		f.list.WithWidth(200)
		for _, b := range f.list.KeyBinds() {
			if b.Help().Desc == "post without" && !slices.Equal(b.Keys(), []string{"esc"}) {
				t.Errorf("post without binds %q, want [esc]", b.Keys())
			}
			if b.Help().Desc == "abort" && !slices.Equal(b.Keys(), []string{"ctrl+c"}) {
				t.Errorf("abort binds %q, want [ctrl+c]", b.Keys())
			}
		}
	})
	t.Run("/ opens no filter", func(t *testing.T) {
		f := buildDetectForm(detectTitle, detectItems())
		f.form.Init()
		f.list.Focus()
		f.list.Update(tea.KeyPressMsg{Code: '/', Text: "/"})
		if !slices.Equal(*f.picked, []string{"JIRA-12"}) {
			t.Errorf("/ changed the ticks to %q", *f.picked)
		}
		// The cursor starts on the ticked row; with the filter open Space would not
		// toggle it.
		f.list.Update(tea.KeyPressMsg{Code: tea.KeySpace, Text: " "})
		if len(*f.picked) != 0 {
			t.Errorf("space after / left the ticks %q, want none: the / filter opened", *f.picked)
		}
	})
	for _, tc := range []struct {
		name    string
		err     error
		want    []string
		wantErr bool
		signal  os.Signal
	}{
		{name: "enter posts the ticked IDs", err: nil, want: []string{"JIRA-12"}},
		{name: "esc posts without", err: formrun.ErrFormCancelled, want: nil},
		{name: "ctrl+c aborts the post", err: formrun.ErrFormAborted, wantErr: true},
		{name: "a signal ends the wrapper", err: &formrun.InterruptedError{Signal: syscall.SIGTERM}, wantErr: true, signal: syscall.SIGTERM},
		{name: "another error is returned", err: errors.New("boom"), wantErr: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			oldRun, oldExit := runDetectForm, exitForSignal
			t.Cleanup(func() { runDetectForm, exitForSignal = oldRun, oldExit })
			ran := 0
			runDetectForm = func(*os.File, *huh.Form) error { ran++; return tc.err }
			var exited os.Signal
			exitForSignal = func(_ string, sig os.Signal) { exited = sig }
			got, err := detectPrompt(nil, detectTitle, detectItems())
			if ran != 1 {
				t.Fatalf("the form ran %d times, want 1", ran)
			}
			if (err != nil) != tc.wantErr {
				t.Errorf("err = %v, want error %v", err, tc.wantErr)
			}
			if !slices.Equal(got, tc.want) {
				t.Errorf("got %q, want %q", got, tc.want)
			}
			if exited != tc.signal {
				t.Errorf("exitForSignal got %v, want %v", exited, tc.signal)
			}
		})
	}
}
