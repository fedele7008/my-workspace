package shelltest

import (
	"io"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/x/ansi"
)

// The forms tests run the rbt add-on's own forms in a live bash on a pty: the profile
// form (D-19, D-15) and the link offer (D-16). The repo add-on is enabled with two
// repos so the form's linked-repos field has something to offer.

// formsHome is a home with the repo and rbt add-ons enabled and repos p72, p73 and p74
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
  - alias: p74
    parent: ~/work
    dir: prod-7.4
    project: prod
    version: "7.4"
    remote: git@example.com:team/prod.git
    ref: release/7.4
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
	keyNext         = "\x0e" // Ctrl-N: next field (the cursor, inside a list)
	keyTab          = "\t"   // Tab: next field, also out of a list
	keyCtrlJ        = "\n"   // Ctrl-J: next field, also out of a list (D-02)
	fieldsToOptions = 13     // server, api token, nine more rbt options, bug link, bug patterns
)

// toOptions is the keys that leave the server field for the options list:
// Ctrl-N through the server, the api token, the nine other rbt options, the bug
// link and the bug patterns.
func toOptions() string { return strings.Repeat(keyNext, fieldsToOptions) }

// toLinkedRepos is the keys that leave the server field for the linked-repos list:
// to the options list, then Tab out of it and out of the extra options.
func toLinkedRepos() []string {
	return []string{toOptions(), keyTab, keyTab}
}

// plainText is drawn terminal output without its escape sequences, every run of
// white space made one space.
func plainText(s string) string { return strings.Join(strings.Fields(ansi.Strip(s)), " ") }

// TestRbtProfileForm (D-19, D-15; RBT-01, RBT-02): on a terminal `review profile
// add work` opens one form for the profile and the repos it applies to. The server
// is typed, p72 is ticked in the linked-repos list and Enter saves: rbt.yaml holds
// the server and the link p72 -> work. `review profile edit work` reopens it
// prefilled (p72 ticked); unticking p72 and Enter removes the link. A token typed
// in the hidden api token field is never drawn and is saved (D-29). Ctrl-J leaves
// the options list, whose hint names it; on 80 columns the list hint keeps `enter
// save · esc cancel` (D-02, D-03). Esc on a new profile writes nothing and the
// status is 130. Ctrl-Z while the form is open does nothing.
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

		// The api token (D-29): typed into the hidden field it is never drawn, and
		// rbt.yaml then holds it.
		mark = len(s.Transcript())
		r = runForm(s, fullScreenCmd(sh, "review profile edit work"), "server (URL)", keyNext, "s3cret", "\r")
		if r.RC != 0 {
			t.Fatalf("token edit rc = %d\ntranscript:\n%s", r.RC, s.Transcript()[mark:])
		}
		if tr := s.Transcript()[mark:]; strings.Contains(tr, "s3cret") {
			t.Errorf("the typed token is on screen\ntranscript:\n%s", tr)
		}
		if tr := s.Transcript()[mark:]; !strings.Contains(tr, "api token (hidden") {
			t.Errorf("the token field was not shown\ntranscript:\n%s", tr)
		}
		if got := rbtYAML(h); !strings.Contains(got, "api_token: s3cret") {
			t.Errorf("rbt.yaml lacks the token:\n%s", got)
		}

		// Ctrl-J on the options list moves to the next field (the extra options),
		// and the list's hint names it while the list is focused.
		mark = len(s.Transcript())
		r = runForm(s, fullScreenCmd(sh, "review profile edit work"), "server (URL)", toOptions(), keyCtrlJ, "--depends-on=12", "\r")
		if r.RC != 0 {
			t.Fatalf("ctrl+j edit rc = %d\ntranscript:\n%s", r.RC, s.Transcript()[mark:])
		}
		if got := rbtYAML(h); !strings.Contains(got, "--depends-on=12") || !strings.Contains(got, "api_token: s3cret") {
			t.Errorf("after Ctrl-J out of the options list rbt.yaml is:\n%s\ntranscript:\n%s", got, s.Transcript()[mark:])
		}
		if tr := plainText(s.Transcript()[mark:]); !strings.Contains(tr, "tab/ctrl+j next field") {
			t.Errorf("no list hint with tab/ctrl+j next field\ntranscript:\n%s", tr)
		}

		// On an 80-column terminal the list hint still ends with save and cancel.
		if r := s.Run("stty cols 80"); r.RC != 0 {
			t.Fatalf("stty cols 80 rc = %d", r.RC)
		}
		mark = len(s.Transcript())
		r = runForm(s, fullScreenCmd(sh, "review profile edit work"), "server (URL)", toOptions(), "\x1b")
		if r.RC != 130 {
			t.Fatalf("80 columns: Esc rc = %d, want 130\ntranscript:\n%s", r.RC, s.Transcript()[mark:])
		}
		if tr := plainText(s.Transcript()[mark:]); !strings.Contains(tr, "shift+tab/ctrl+k prev • enter save • esc cancel") || strings.Contains(tr, "tab/ctrl+j next field") {
			t.Errorf("80 columns: the list hint lost its end\ntranscript:\n%s", tr)
		}
		if r := s.Run("stty cols 200"); r.RC != 0 {
			t.Fatalf("stty cols 200 rc = %d", r.RC)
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

// linkOfferHome is formsHome with the three repo directories made and a PATH whose
// only fake is rbt, which logs each call to fake.log.
func linkOfferHome(t *testing.T) (h *Home, path string) {
	t.Helper()
	h = formsHome(t)
	for _, d := range []string{"prod-7.2", "prod-7.3", "prod-7.4"} {
		if err := os.MkdirAll(h.Path("work/"+d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	bin := h.Path("fakebin")
	if err := os.MkdirAll(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(fixturesBin+"/mw-fake-argv", bin+"/rbt"); err != nil {
		t.Fatal(err)
	}
	return h, "PATH=" + bin + ":/opt/mw/bin:/usr/local/bin:/usr/bin:/bin"
}

// fakeCalls is how many times the fake rbt was called.
func fakeCalls(t *testing.T, h *Home) int {
	t.Helper()
	b, err := os.ReadFile(h.Path("fake.log"))
	if err != nil {
		return 0
	}
	return strings.Count(string(b), "\n")
}

// TestRbtLinkOffer (D-16, T-04-33; RBT-02): after a wrapped rbt call that succeeded in
// an unlinked repo with a profile chosen by hand (--profile here), the wrapper asks
// once on the terminal `link repo p72 to rbt profile work? [y/N]`. y links the repo;
// anything else is remembered in state.json and that repo is never asked again. A
// failed rbt call gets no question and its status. The question is on the
// terminal, so each answer is typed after it shows.
func TestRbtLinkOffer(t *testing.T) {
	RequireContainer(t)
	sh := Bash
	t.Run(Lane()+"/"+string(sh), func(t *testing.T) {
		h, path := linkOfferHome(t)
		s := Start(t, h, sh, Interactive, StartOpts{ExtraEnv: []string{path, "MW_FAKE_LOG=" + h.Path("fake.log")}})
		if r := s.Run("review profile add work --server https://rb.test"); r.RC != 0 {
			t.Fatalf("profile add rc = %d\ntranscript:\n%s", r.RC, s.Transcript())
		}
		const asked = "to rbt profile work? [y/N] "

		// p72: rbt runs, then the question; y links the repo.
		if r := s.Run("cd ~/work/prod-7.2"); r.RC != 0 {
			t.Fatalf("cd rc = %d", r.RC)
		}
		mark := len(s.Transcript())
		r := s.RunKeys("rbt --profile work status", Key{asked, "y\r"})
		if r.RC != 0 {
			t.Fatalf("rbt --profile work status rc = %d\ntranscript:\n%s", r.RC, s.Transcript())
		}
		if tr := s.Transcript()[mark:]; !strings.Contains(tr, "link repo p72 "+asked) || !strings.Contains(tr, "linked p72 -> work") {
			t.Errorf("the question or the answer is missing\ntranscript:\n%s", tr)
		}
		if fakeCalls(t, h) != 1 {
			t.Errorf("rbt was called %d times, want 1", fakeCalls(t, h))
		}
		if got := rbtYAML(h); !strings.Contains(got, "repo: p72") || !strings.Contains(got, "profile: work") {
			t.Errorf("rbt.yaml has no link p72 -> work:\n%s", got)
		}
		// A second call there is linked now: nothing is asked (a question would
		// wait for a key and time the step out).
		mark = len(s.Transcript())
		if r := s.Run("rbt --profile work status"); r.RC != 0 {
			t.Fatalf("second call rc = %d\ntranscript:\n%s", r.RC, s.Transcript())
		}
		if tr := s.Transcript()[mark:]; strings.Contains(tr, "link repo") {
			t.Errorf("a linked repo was asked again\ntranscript:\n%s", tr)
		}

		// p73: n is remembered in state.json; a further call asks nothing.
		if r := s.Run("cd ~/work/prod-7.3"); r.RC != 0 {
			t.Fatalf("cd rc = %d", r.RC)
		}
		r = s.RunKeys("rbt --profile work status", Key{"link repo p73 " + asked, "n\r"})
		if r.RC != 0 {
			t.Fatalf("p73 call rc = %d\ntranscript:\n%s", r.RC, s.Transcript())
		}
		stateFile := h.Path(".local/state/my-workspace/rbt/state.json")
		if b, err := os.ReadFile(stateFile); err != nil || !strings.Contains(string(b), `"p73"`) || strings.Contains(string(b), `"p72"`) {
			t.Errorf("state.json = %q, %v, want p73 declined and not p72", b, err)
		}
		if got := rbtYAML(h); strings.Contains(got, "repo: p73") {
			t.Errorf("a no linked p73:\n%s", got)
		}
		mark = len(s.Transcript())
		if r := s.Run("rbt --profile work status"); r.RC != 0 {
			t.Fatalf("p73 second call rc = %d\ntranscript:\n%s", r.RC, s.Transcript())
		}
		if tr := s.Transcript()[mark:]; strings.Contains(tr, "link repo") {
			t.Errorf("a declined repo was asked again\ntranscript:\n%s", tr)
		}
		if tr := s.Transcript(); !strings.Contains(tr, "not asking again for p73; review link p73 work links it later") {
			t.Errorf("the decline was not explained\ntranscript:\n%s", tr)
		}

		// p74: rbt fails (status 2): no question, the status is rbt's.
		if r := s.Run("cd ~/work/prod-7.4"); r.RC != 0 {
			t.Fatalf("cd rc = %d", r.RC)
		}
		if r := s.Run(exportCmd(sh, "MW_FAKE_RC", "2")); r.RC != 0 {
			t.Fatalf("export rc = %d", r.RC)
		}
		mark = len(s.Transcript())
		before := fakeCalls(t, h)
		if r := s.Run("rbt --profile work status"); r.RC != 2 {
			t.Fatalf("a failed rbt call rc = %d, want rbt's 2\ntranscript:\n%s", r.RC, s.Transcript())
		}
		if fakeCalls(t, h) != before+1 {
			t.Errorf("the fake rbt was not called once for the failed call")
		}
		if tr := s.Transcript()[mark:]; strings.Contains(tr, "link repo") {
			t.Errorf("a failed call was asked\ntranscript:\n%s", tr)
		}
		if got := rbtYAML(h); strings.Contains(got, "repo: p74") {
			t.Errorf("p74 was linked:\n%s", got)
		}
	})
}

// TestRbtBugAddForm (D-06, D-09, D-02, D-03; RBT-19, UX-02): on a terminal `review
// bug add` with no ID opens a form for the ID, title and note, then the saved
// review requests as a list. An ID is typed, Ctrl-J goes through the title and the
// note to the list, whose hint names tab/ctrl+j, Space ticks the first request
// and Enter saves: `review bug show` then lists that request under the new bug.
// Esc writes nothing and the status is 130.
func TestRbtBugAddForm(t *testing.T) {
	RequireContainer(t)
	sh := Bash
	t.Run(Lane()+"/"+string(sh), func(t *testing.T) {
		h := formsHome(t)
		h.WriteFile(".config/my-workspace/rbt.reviews.yaml", `schema: 1
requests:
  - alias: p72-fix
    server: https://rb.test
    id: 4567
  - alias: p73-ui
    server: https://rb.test
    id: 4570
`)
		s := Start(t, h, sh, Interactive, StartOpts{})

		mark := len(s.Transcript())
		r := runForm(s, fullScreenCmd(sh, "review bug add"), "bug ID", "B-9", keyCtrlJ, "login is slow", keyCtrlJ, keyCtrlJ, " ", "\r")
		if r.RC != 0 {
			t.Fatalf("review bug add rc = %d, want 0\ntranscript:\n%s", r.RC, s.Transcript()[mark:])
		}
		tr := s.Transcript()[mark:]
		// The request list is the form's last field: its hint names the way back
		// and no next field, whose keys do nothing there (C-WR-03, D-03).
		if pt := plainText(tr); !strings.Contains(pt, "shift+tab/ctrl+k previous field") || strings.Contains(pt, "tab/ctrl+j next field") {
			t.Errorf("the last-field list hint is not previous-only\ntranscript:\n%s", tr)
		}
		if !strings.Contains(tr, "added bug B-9 (filed: p72-fix)") {
			t.Errorf("the save was not reported\ntranscript:\n%s", tr)
		}
		mark = len(s.Transcript())
		r = s.Run("review bug show B-9")
		if out := s.Transcript()[mark:]; r.RC != 0 || !strings.Contains(out, "p72-fix  #4567") || strings.Contains(out, "p73-ui") {
			t.Errorf("bug show B-9 rc = %d; want only p72-fix\ntranscript:\n%s", r.RC, out)
		}
		mark = len(s.Transcript())
		r = s.Run("review bug ls")
		if out := s.Transcript()[mark:]; r.RC != 0 || !strings.Contains(out, "login is slow") {
			t.Errorf("bug ls rc = %d; want the typed title\ntranscript:\n%s", r.RC, out)
		}

		// Esc: nothing is written and the status is 130.
		before := readFile(t, h.Path(".config/my-workspace/rbt.reviews.yaml"))
		r = runForm(s, fullScreenCmd(sh, "review bug add"), "bug ID", "B-10", "\x1b")
		if r.RC != 130 {
			t.Fatalf("Esc rc = %d, want 130\ntranscript:\n%s", r.RC, s.Transcript())
		}
		if got := readFile(t, h.Path(".config/my-workspace/rbt.reviews.yaml")); got != before {
			t.Errorf("Esc changed rbt.reviews.yaml:\n%s\nwas:\n%s", got, before)
		}
	})
}
