package shelltest

import (
	"strings"
	"testing"
)

// The pickers tests drive the rbt add-on's name resolution (resolveName) and its
// removal question (confirmRemove) through the shipped binaries on a pty, in a live
// bash, zsh and fish of every lane: a command that takes an existing name and is
// given none opens the core picker, a removal asks [y/N] on the terminal, the
// update picker has a section per kind, and link picks the repo and then the
// profile (D-04, D-08, D-10, D-12, D-13).

// pickersHome is a home with the repo and rbt add-ons enabled, the repo p72
// registered (its directory need not exist: link only lists it), the rbt profiles
// work (https://rb.test, the default) and other (https://other.test), the review
// requests p72-fix (#4567, filed under the bug JIRA-1) and p73-ui (#4570), and
// the bug JIRA-1. The session starts in the home, outside any repo, with the fake
// rbt on PATH logging to fake.log.
func pickersHome(t *testing.T, sh Shell) (*Home, *Session) {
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
`)
	s := Start(t, h, sh, Interactive, StartOpts{ExtraEnv: []string{
		fakePATH, "MW_FAKE_LOG=" + h.Path("fake.log"), "MW_FAKE_RBT_RR=4567",
	}})
	for _, cmd := range []string{
		"review profile add work --server https://rb.test",
		"review profile add other --server https://other.test",
		"review profile use work --global",
		"review bug add JIRA-1 --title 'login is slow'",
		"review alias add 4567 p72-fix --bug JIRA-1",
		"review alias add 4570 p73-ui",
	} {
		if r := s.Run(cmd); r.RC != 0 {
			t.Fatalf("%q rc = %d\ntranscript:\n%s", cmd, r.RC, s.Transcript())
		}
	}
	return h, s
}

// The picker's count line (shown/total) is drawn only by the picker, so the pty's
// echo of the command line can never satisfy a wait for it.
const (
	twoRows = "2/2"
	oneRow  = "1/1"
	// threeRows is the update picker: two requests and one bug.
	threeRows = "3/3"
	// pickedOther is the profile picker after `other` was typed: one of two shown.
	pickedOther = "1/2"
)

// keyDown is the Down arrow.
const keyDown = "\x1b[B"

// TestRbtPickers (D-04, D-08, D-10, D-12, D-13; UX-01..06, RBT-18..25): on a real
// terminal in every shell of every lane, `review alias rm` with no name picks the
// alias, asks [y/N] and removes it on y; `review alias rm p73-ui` asks too and n
// changes nothing; `review update` with no name shows the review requests and bugs
// sections, Tab jumps to the bugs and Enter on a bug with one request posts
// `-r <id>`; `review link` with no arguments, outside any repo, picks the repo and
// then the profile and links them; `review profile use` with no name picks and
// switches this terminal.
func TestRbtPickers(t *testing.T) {
	ForEachShellModeIn(t, []Mode{Interactive}, func(t *testing.T, sh Shell, mode Mode) {
		t.Run("alias rm picks, asks and removes on y", func(t *testing.T) {
			h, s := pickersHome(t, sh)
			mark := len(s.Transcript())
			r := s.RunKeys("review alias rm",
				Key{WaitFor: twoRows, Send: "\r"},
				Key{WaitFor: "[y/N]", Send: "y\n"})
			if r.RC != 0 {
				t.Fatalf("review alias rm rc = %d, want 0\ntranscript:\n%s", r.RC, s.Transcript()[mark:])
			}
			tr := s.Transcript()[mark:]
			if !strings.Contains(tr, "which alias?") {
				t.Errorf("the alias picker was not shown\ntranscript:\n%s", tr)
			}
			if !strings.Contains(tr, "remove alias p72-fix (review request 4567 on https://rb.test)? [y/N]") {
				t.Errorf("the removal question does not name the picked alias\ntranscript:\n%s", tr)
			}
			rec := reviewRecords(h)
			if strings.Contains(rec, "p72-fix") || !strings.Contains(rec, "p73-ui") || !strings.Contains(rec, "JIRA-1") {
				t.Errorf("after the remove, rbt.reviews.yaml should lack p72-fix and keep p73-ui and JIRA-1:\n%s", rec)
			}
		})

		t.Run("alias rm with a name asks and n changes nothing", func(t *testing.T) {
			h, s := pickersHome(t, sh)
			before := reviewRecords(h)
			mark := len(s.Transcript())
			r := s.RunKeys("review alias rm p73-ui", Key{WaitFor: "[y/N]", Send: "n\n"})
			if r.RC != 0 {
				t.Fatalf("review alias rm p73-ui + n rc = %d, want 0\ntranscript:\n%s", r.RC, s.Transcript()[mark:])
			}
			if got := reviewRecords(h); got != before {
				t.Errorf("rbt.reviews.yaml changed after n:\n%s\nwas:\n%s", got, before)
			}
			if tr := s.Transcript()[mark:]; !strings.Contains(tr, "nothing removed") {
				t.Errorf("the transcript never says nothing removed\ntranscript:\n%s", tr)
			}
		})

		t.Run("update Tab to the bugs posts the bug's request", func(t *testing.T) {
			h, s := pickersHome(t, sh)
			mark := len(s.Transcript())
			r := s.RunKeys("review update",
				Key{WaitFor: "── bugs ──", Send: ""},
				Key{WaitFor: threeRows, Send: "\t\r"})
			if r.RC != 0 {
				t.Fatalf("review update + Tab Enter rc = %d, want 0\ntranscript:\n%s", r.RC, s.Transcript()[mark:])
			}
			if tr := s.Transcript()[mark:]; !strings.Contains(tr, "── review requests ──") {
				t.Errorf("the update picker has no review requests section\ntranscript:\n%s", tr)
			}
			if log := fakeLog(t, h.Path("fake.log")); !strings.Contains(log, "\x00-r\x004567\x00") || strings.Contains(log, "\x004570\x00") {
				t.Errorf("the fake rbt was not asked to post -r 4567 (JIRA-1's only request): %q\ntranscript:\n%s", log, s.Transcript()[mark:])
			}
		})

		t.Run("link picks the repo then the profile", func(t *testing.T) {
			h, s := pickersHome(t, sh)
			mark := len(s.Transcript())
			r := s.RunKeys("review link",
				Key{WaitFor: oneRow, Send: "\r"},
				Key{WaitFor: twoRows, Send: keyDown + "\r"})
			if r.RC != 0 {
				t.Fatalf("review link rc = %d, want 0\ntranscript:\n%s", r.RC, s.Transcript()[mark:])
			}
			tr := s.Transcript()[mark:]
			for _, want := range []string{"link: which repo?", "link: which profile?", "linked p72 -> other"} {
				if !strings.Contains(tr, want) {
					t.Errorf("the transcript lacks %q\ntranscript:\n%s", want, tr)
				}
			}
			if r := s.Run(`review link ls > "$MW_OUT/links"`); r.RC != 0 {
				t.Fatalf("review link ls rc = %d\ntranscript:\n%s", r.RC, s.Transcript()[mark:])
			}
			found := false
			for _, line := range strings.Split(readOut(t, h, "links"), "\n") {
				if f := strings.Fields(line); len(f) == 2 && f[0] == "p72" && f[1] == "other" {
					found = true
				}
			}
			if !found {
				t.Errorf("review link ls does not list p72 -> other:\n%s", readOut(t, h, "links"))
			}
		})

		t.Run("profile use picks and switches this terminal", func(t *testing.T) {
			h, s := pickersHome(t, sh)
			mark := len(s.Transcript())
			r := s.RunKeys("review profile use",
				Key{WaitFor: twoRows, Send: "other"},
				Key{WaitFor: pickedOther, Send: "\r"})
			if r.RC != 0 {
				t.Fatalf("review profile use rc = %d, want 0\ntranscript:\n%s", r.RC, s.Transcript()[mark:])
			}
			if tr := s.Transcript()[mark:]; !strings.Contains(tr, "this terminal now uses rbt profile other") {
				t.Errorf("the switch was not reported\ntranscript:\n%s", tr)
			}
			if v, ok := s.Getenv(switchVar); !ok || v != "other" {
				t.Errorf("%s = %q (set: %v) after picking other, want other\ntranscript:\n%s", switchVar, v, ok, s.Transcript()[mark:])
			}
			if r := s.Run(`review profile > "$MW_OUT/show"`); r.RC != 0 {
				t.Fatalf("review profile rc = %d\ntranscript:\n%s", r.RC, s.Transcript()[mark:])
			}
			if got := strings.TrimSpace(readOut(t, h, "show")); got != "other (this terminal)" {
				t.Errorf("review profile printed %q, want %q\ntranscript:\n%s", got, "other (this terminal)", s.Transcript()[mark:])
			}
		})
	})
}
