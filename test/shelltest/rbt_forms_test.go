package shelltest

import (
	"io"
	"os"
	"strings"
	"testing"
	"time"
)

// The forms tests run the rbt add-on's own forms in a live bash on a pty: the profile
// form (D-19, D-15) and the link offer (D-16). The repo add-on is enabled with two
// repos so the form's linked-repos field has something to offer.

// formsHome is a home with the repo and rbt add-ons enabled and repos p72 and p73
// registered (in that order), whose directories need not exist: the forms only
// list them.
func formsHome(t *testing.T) *Home {
	t.Helper()
	h := NewHome(t)
	h.WriteConfig("schema: 1\naddons:\n  repo:\n    enabled: true\n  rbt:\n    enabled: true\n")
	h.WriteFile(".config/my-workspace/repo.yaml", `schema: 1
profiles:
  - alias: p72
    parent: ~/work
    dir: prod-7.2
    project: prod
    version: "7.2"
    remote: git@example.com:team/prod.git
    ref: release/7.2
    ref_type: branch
  - alias: p73
    parent: ~/work
    dir: prod-7.3
    project: prod
    version: "7.3"
    remote: git@example.com:team/prod.git
    ref: release/7.3
    ref_type: branch
`)
	return h
}

// rbtYAML is rbt.yaml, "" when it does not exist.
func rbtYAML(h *Home) string {
	b, err := os.ReadFile(h.Path(".config/my-workspace/rbt.yaml"))
	if err != nil {
		return ""
	}
	return string(b)
}

// keyPause is the wait between the steps of a form session: huh moves focus
// between list fields with a message that comes back through its event loop, so
// the next key is sent only once that has been handled.
const keyPause = 250 * time.Millisecond

// runForm runs cmdline (a command that opens a full-screen form), waits for the
// form to show waitFor, then sends each piece of keys with keyPause between them,
// and waits for the command to finish like Run does.
func runForm(s *Session, cmdline, waitFor string, pieces ...string) Result {
	s.t.Helper()
	if strings.Contains(cmdline, waitFor) {
		s.t.Fatalf("runForm: %q occurs in the command line %q", waitFor, cmdline)
	}
	s.step++
	tail, marker := s.lineTail(s.step, nil)
	from := len(s.Transcript())
	if _, err := io.WriteString(s.f, cmdline+tail+"\n"); err != nil {
		s.t.Fatalf("write to pty: %v", err)
	}
	s.waitFor(waitFor, from, cmdline)
	for _, p := range pieces {
		time.Sleep(keyPause)
		if _, err := io.WriteString(s.f, p); err != nil {
			s.t.Fatalf("write keys to pty: %v", err)
		}
	}
	s.waitMarker(marker, cmdline)
	return s.collect(nil)
}

const (
	keyNext = "\x0e" // Ctrl-N: next field (the cursor, inside a list)
	keyTab  = "\t"   // Tab: next field, also out of a list
)

// toLinkedRepos is the keys that leave the server field for the linked-repos list:
// ten text fields (Ctrl-N), then Tab out of the options list and out of the extra
// options.
func toLinkedRepos() []string {
	return []string{strings.Repeat(keyNext, 10), keyTab, keyTab}
}

// TestRbtProfileForm (D-19, D-15; RBT-01, RBT-02): on a terminal `review profile
// add work` opens one form for the profile and the repos it applies to. The server
// is typed, p72 is ticked in the linked-repos list and Enter saves: rbt.yaml holds
// the server and the link p72 -> work. `review profile edit work` reopens it
// prefilled (p72 ticked); unticking p72 and Enter removes the link. Esc on a new
// profile writes nothing and the status is 130. Ctrl-Z while the form is open does
// nothing.
func TestRbtProfileForm(t *testing.T) {
	RequireContainer(t)
	sh := Bash
	t.Run(Lane()+"/"+string(sh), func(t *testing.T) {
		h := formsHome(t)
		s := Start(t, h, sh, Interactive, StartOpts{})

		// add: type the server, tick p72 (the first repo), save.
		pieces := append([]string{"https://rb.test"}, toLinkedRepos()...)
		pieces = append(pieces, " ", "\r")
		mark := len(s.Transcript())
		r := runForm(s, fullScreenCmd(sh, "review profile add work"), "server (URL)", pieces...)
		if r.RC != 0 {
			t.Fatalf("review profile add rc = %d, want 0\ntranscript:\n%s", r.RC, s.Transcript())
		}
		got := rbtYAML(h)
		for _, want := range []string{"name: work", "server: https://rb.test", "repo: p72", "profile: work"} {
			if !strings.Contains(got, want) {
				t.Errorf("rbt.yaml lacks %q:\n%s\ntranscript:\n%s", want, got, s.Transcript()[mark:])
			}
		}
		if strings.Contains(got, "p73") {
			t.Errorf("rbt.yaml links p73, which was not ticked:\n%s", got)
		}
		if tr := s.Transcript()[mark:]; !strings.Contains(tr, "saved rbt profile work") || !strings.Contains(tr, "linked p72 -> work") {
			t.Errorf("the save was not reported\ntranscript:\n%s", tr)
		}

		// edit: prefilled, untick p72, save: the link is gone, the server stays.
		mark = len(s.Transcript())
		pieces = append(toLinkedRepos(), " ", "\r")
		r = runForm(s, fullScreenCmd(sh, "review profile edit work"), "server (URL)", pieces...)
		if r.RC != 0 {
			t.Fatalf("review profile edit rc = %d, want 0\ntranscript:\n%s", r.RC, s.Transcript())
		}
		if tr := s.Transcript()[mark:]; !strings.Contains(tr, "https://rb.test") {
			t.Errorf("the edit form was not prefilled with the server\ntranscript:\n%s", tr)
		}
		got = rbtYAML(h)
		if strings.Contains(got, "repo: p72") || !strings.Contains(got, "server: https://rb.test") {
			t.Errorf("after unticking p72 rbt.yaml is:\n%s\ntranscript:\n%s", got, s.Transcript()[mark:])
		}
		if tr := s.Transcript()[mark:]; !strings.Contains(tr, "unlinked p72") {
			t.Errorf("the unlink was not reported\ntranscript:\n%s", tr)
		}

		// edit again, nothing ticked and nothing changed: Enter changes no byte.
		before := rbtYAML(h)
		r = runForm(s, fullScreenCmd(sh, "review profile edit work"), "server (URL)", "\r")
		if r.RC != 0 || rbtYAML(h) != before {
			t.Errorf("an unchanged edit: rc = %d, rbt.yaml changed:\n%s\nwas:\n%s", r.RC, rbtYAML(h), before)
		}

		// Esc on a new profile: nothing is written and the status is 130.
		r = runForm(s, fullScreenCmd(sh, "review profile add tmp"), "server (URL)", "https://never.test", "\x1b")
		if r.RC != 130 {
			t.Fatalf("Esc rc = %d, want 130\ntranscript:\n%s", r.RC, s.Transcript())
		}
		if got := rbtYAML(h); strings.Contains(got, "tmp") || strings.Contains(got, "never.test") {
			t.Errorf("Esc wrote a profile:\n%s", got)
		}

		// Ctrl-Z while the form is open does nothing: the form is still there for Esc.
		r = runForm(s, fullScreenCmd(sh, "review profile add tmp"), "server (URL)", "\x1a", "\x1b")
		if r.RC != 130 {
			t.Fatalf("Ctrl-Z then Esc rc = %d, want 130 (the form must have stayed open)\ntranscript:\n%s", r.RC, s.Transcript())
		}
		if got := rbtYAML(h); strings.Contains(got, "tmp") {
			t.Errorf("rbt.yaml has tmp:\n%s", got)
		}
	})
}
