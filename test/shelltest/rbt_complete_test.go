package shelltest

import (
	"strings"
	"testing"
)

// rbtCompleteHome starts a live shell of kind sh in a home with the rbt add-on
// enabled, two profiles (work, the default, and other), one bug, JIRA-1, and one
// review request alias, p72-fix on work's server, filed under that bug. The fake rbt is first on PATH and logs every
// call it gets to fake.log, so a test can tell which line Tab really built.
func rbtCompleteHome(t *testing.T, sh Shell) (*Home, *Session, string) {
	t.Helper()
	h := NewHome(t)
	enableRbt(h)
	if sh == Zsh {
		zshBare(h)
	}
	logPath := h.Path("fake.log")
	s := startComplete(t, h, sh, StartOpts{ExtraEnv: []string{fakePATH, "MW_FAKE_LOG=" + logPath}})
	for _, cmd := range []string{
		"review profile add work --server https://rb.test",
		"review profile add other --server https://other.test",
		"review profile use work --global",
		"review bug add JIRA-1",
		"review alias add 4567 p72-fix --bug JIRA-1 --server https://rb.test",
	} {
		if r := s.Run(cmd); r.RC != 0 {
			t.Fatalf("%q rc = %d\ntranscript:\n%s", cmd, r.RC, s.Transcript())
		}
	}
	return h, s, logPath
}

// TestRbtComplete (RBT-03, RBT-07, WRAP-01, SHELL-09 for the new functions): in a
// live bash, zsh and fish the user's rbt and review functions complete like every
// other command. `rbt po<Tab>` is rbt 0.6's post, `rbt up<Tab>` the wrapper's
// update, `rbt --profile <Tab><Tab>` lists the profile names and
// `review update p7<Tab>` completes the alias. A completed line is run, and the
// fake rbt's log (or the add-on's exit status) shows which words reached it.
func TestRbtComplete(t *testing.T) {
	RequireContainer(t)
	t.Run(Lane(), func(t *testing.T) {
		for _, sh := range []Shell{Bash, Zsh, Fish} {
			t.Run(string(sh), func(t *testing.T) {
				_, s, logPath := rbtCompleteHome(t, sh)

				// An rbt 0.6 verb: `rbt po` becomes `rbt post`, which the wrapper hands to
				// the fake rbt.
				if r := s.RunTab("rbt po", "st"); r.RC != 0 {
					t.Fatalf("rbt po<Tab> rc = %d\ntranscript:\n%s", r.RC, s.Transcript())
				}
				if log := fakeLog(t, logPath); !strings.Contains(log, "post\x00") {
					t.Errorf("`rbt po<Tab>` did not run `rbt post`; the fake rbt saw %q\ntranscript:\n%s", log, s.Transcript())
				}

				// A wrapper verb: `rbt up` becomes `rbt update`, which with no name opens
				// the update picker (D-04); Esc leaves it with 130, and the fake rbt is
				// never reached. "bugs" is drawn only by the picker (a column and a
				// section title).
				if r := s.RunTabKeys("rbt up", "date", Key{WaitFor: "bugs", Send: "\x1b"}); r.RC != 130 {
					t.Fatalf("rbt up<Tab> rc = %d, want 130 (the update picker, cancelled)\ntranscript:\n%s", r.RC, s.Transcript())
				}
				if log := fakeLog(t, logPath); strings.Contains(log, "\x00-r\x00") {
					t.Errorf("the cancelled update reached the fake rbt: %q", log)
				}

				// The value of --profile: both profile names are offered.
				flat := listCandidates(t, s, sh, "rbt --profile ", "other")
				for _, want := range []string{"work", "other"} {
					if !strings.Contains(flat, want) {
						t.Errorf("`rbt --profile <Tab><Tab>` lacks %q:\n%s", want, flat)
					}
				}

				// An alias: `review update p7` becomes `review update p72-fix`, which posts
				// to review request 4567 through the fake rbt.
				if r := s.RunTab("review update p7", "2-fix"); r.RC != 0 {
					t.Fatalf("review update p7<Tab> rc = %d\ntranscript:\n%s", r.RC, s.Transcript())
				}
				if log := fakeLog(t, logPath); !strings.Contains(log, "-r\x004567\x00") {
					t.Errorf("`review update p7<Tab>` did not post to request 4567; the fake rbt saw %q\ntranscript:\n%s", log, s.Transcript())
				}

				// A bug ID (04.3 D-17): `review update JI` completes to the recorded bug
				// JIRA-1, and the completed line posts to that bug's one request.
				if r := s.RunTab("review update JI", "RA-1"); r.RC != 0 {
					t.Fatalf("review update JI<Tab> rc = %d\ntranscript:\n%s", r.RC, s.Transcript())
				}
				if log := fakeLog(t, logPath); !strings.Contains(log, "-r\x004567\x00") || !strings.Contains(log, "--bugs-closed=JIRA-1\x00") {
					t.Errorf("`review update JI<Tab>` did not post to request 4567 under JIRA-1; the fake rbt saw %q\ntranscript:\n%s", log, s.Transcript())
				}

				// The value of --bug: `rbt post --bug JI` completes to JIRA-1, which then
				// reaches the fake rbt as --bugs-closed.
				if r := s.RunTab("rbt post --bug JI", "RA-1"); r.RC != 0 {
					t.Fatalf("rbt post --bug JI<Tab> rc = %d\ntranscript:\n%s", r.RC, s.Transcript())
				}
				if log := fakeLog(t, logPath); strings.Count(log, "--bugs-closed=JIRA-1\x00") < 2 {
					t.Errorf("`rbt post --bug JI<Tab>` did not send JIRA-1; the fake rbt saw %q\ntranscript:\n%s", log, s.Transcript())
				}
			})
		}
	})
}
