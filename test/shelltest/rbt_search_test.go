package shelltest

import (
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
)

// searchHome is a home with the rbt add-on enabled, a default rbt profile on
// https://rb.test and the records of the search tests: p72-fix (review request
// #4567 under the bug JIRA-1), p73-ui (#4570, unfiled) and the bug JIRA-1. The fake
// rbt is on PATH and logs to fake.log; it answers a post as review request 4567.
func searchHome(t *testing.T) (*Home, *Session) {
	t.Helper()
	h := NewHome(t)
	enableRbt(h)
	s := Start(t, h, Bash, Interactive, StartOpts{ExtraEnv: []string{
		fakePATH, "MW_FAKE_LOG=" + h.Path("fake.log"), "MW_FAKE_RBT_RR=4567",
	}})
	for _, cmd := range []string{
		"review profile add work --server https://rb.test",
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

// searchPicker is a string only the picker draws, so the pty's echo of the typed
// command can never satisfy a wait for it. The search picker is sectioned (D-12):
// "bugs" is the review request section's last column and the bug section's title,
// so it is on screen whichever section a query leaves visible.
const searchPicker = "bugs"

// searchMenu is a string only the --action menu draws (its header).
const searchMenu = "what it does"

// cursorMove matches the escape sequences that move the cursor or erase the
// screen; a redraw that ends with one leaves the next output on a fresh line.
var cursorMove = regexp.MustCompile(`\x1b\[[0-9;?]*[ABCDEFGHJK]`)

// screenLines is the plain text of a transcript cut into lines, at newlines,
// carriage returns and cursor moves alike (the picker's last frame ends by moving
// up and erasing, and the output starts there), each with its trailing blanks
// dropped, so a printed line can be matched whole.
func screenLines(tr string) []string {
	plain := ansi.Strip(cursorMove.ReplaceAllString(tr, "\n"))
	parts := strings.FieldsFunc(plain, func(r rune) bool { return r == '\n' || r == '\r' })
	for i, l := range parts {
		parts[i] = strings.TrimRight(l, " ")
	}
	return parts
}

// TestRbtSearch (RBT-08; D-27, D-17 as amended 2026-11-30): `review search fix`
// opens the core picker over the saved review requests and bugs, pre-filtered with
// fix. With stdout redirected or captured, Enter prints a picked request as alias,
// server, id and URL, tab separated, and a picked bug as bug:<ID> and its title;
// either line composes into `review update "$(review search ...)"`. With stdout on
// the terminal the pick is a labelled block instead, a bug's link folded in. Esc
// prints nothing and exits 130.
func TestRbtSearch(t *testing.T) {
	RequireContainer(t)
	t.Run(Lane()+"/bash", func(t *testing.T) {
		t.Run("Enter prints the picked request as one line", func(t *testing.T) {
			h, s := searchHome(t)
			r := s.RunKeys(`review search fix > "$MW_OUT/pick"`, Key{WaitFor: searchPicker, Send: "\r"})
			if r.RC != 0 {
				t.Fatalf("review search fix rc = %d, want 0\ntranscript:\n%s", r.RC, s.Transcript())
			}
			want := "p72-fix\thttps://rb.test\t4567\thttps://rb.test/r/4567/\n"
			if got := readOut(t, h, "pick"); got != want {
				t.Errorf("stdout = %q, want %q\ntranscript:\n%s", got, want, s.Transcript())
			}
			if !strings.Contains(s.Transcript(), "p72-fix") {
				t.Errorf("the picker never showed p72-fix\ntranscript:\n%s", s.Transcript())
			}
		})

		t.Run("the line composes with update", func(t *testing.T) {
			h, s := searchHome(t)
			r := s.RunKeys(`review update "$(review search fix)"`, Key{WaitFor: searchPicker, Send: "\r"})
			if r.RC != 0 {
				t.Fatalf("review update \"$(review search fix)\" rc = %d, want 0\ntranscript:\n%s", r.RC, s.Transcript())
			}
			if log := fakeLog(t, h.Path("fake.log")); !strings.Contains(log, "\x00-r\x004567\x00") {
				t.Errorf("the fake rbt was not asked to post -r 4567: %q\ntranscript:\n%s", log, s.Transcript())
			}
		})

		t.Run("a bug prints bug:<ID> and its title", func(t *testing.T) {
			h, s := searchHome(t)
			r := s.RunKeys(`review search login > "$MW_OUT/bug"`, Key{WaitFor: searchPicker, Send: "\r"})
			if r.RC != 0 {
				t.Fatalf("review search login rc = %d, want 0\ntranscript:\n%s", r.RC, s.Transcript())
			}
			if got, want := readOut(t, h, "bug"), "bug:JIRA-1\tlogin is slow\n"; got != want {
				t.Errorf("stdout = %q, want %q\ntranscript:\n%s", got, want, s.Transcript())
			}
		})

		t.Run("a picked bug composes with update through its prefix", func(t *testing.T) {
			h, s := searchHome(t)
			r := s.RunKeys(`review update "$(review search login)"`, Key{WaitFor: searchPicker, Send: "\r"})
			if r.RC != 0 {
				t.Fatalf("review update \"$(review search login)\" rc = %d, want 0\ntranscript:\n%s", r.RC, s.Transcript())
			}
			if log := fakeLog(t, h.Path("fake.log")); !strings.Contains(log, "\x00-r\x004567\x00") {
				t.Errorf("the fake rbt was not asked to post -r 4567: %q\ntranscript:\n%s", log, s.Transcript())
			}
		})

		// D-17 as amended 2026-11-30: with no redirect the add-on's stdout is the
		// terminal, so the pick is shown as a labelled block, not the machine line.
		t.Run("on a terminal a picked request prints a labelled block", func(t *testing.T) {
			_, s := searchHome(t)
			mark := len(s.Transcript())
			r := s.RunKeys(`review search fix`, Key{WaitFor: searchPicker, Send: "\r"})
			if r.RC != 0 {
				t.Fatalf("review search fix rc = %d, want 0\ntranscript:\n%s", r.RC, s.Transcript()[mark:])
			}
			tr := s.Transcript()[mark:]
			lines := screenLines(tr)
			for _, want := range []string{"alias    p72-fix", "request  #4567 on rb.test", "bugs     JIRA-1", "url      https://rb.test/r/4567/"} {
				if !slices.Contains(lines, want) {
					t.Errorf("no line is %q\ntranscript:\n%s", want, tr)
				}
			}
			if strings.Contains(tr, "p72-fix\thttps://rb.test") {
				t.Errorf("the machine line was printed on a terminal\ntranscript:\n%s", tr)
			}
		})

		t.Run("on a terminal a picked bug prints its block with the link", func(t *testing.T) {
			_, s := searchHome(t)
			if r := s.Run(`review profile edit work --bug-url 'https://jira.example/browse/{id}'`); r.RC != 0 {
				t.Fatalf("profile edit --bug-url rc = %d\ntranscript:\n%s", r.RC, s.Transcript())
			}
			mark := len(s.Transcript())
			r := s.RunKeys(`review search login`, Key{WaitFor: searchPicker, Send: "\r"})
			if r.RC != 0 {
				t.Fatalf("review search login rc = %d, want 0\ntranscript:\n%s", r.RC, s.Transcript()[mark:])
			}
			tr := s.Transcript()[mark:]
			lines := screenLines(tr)
			for _, want := range []string{"bug      JIRA-1", "title    login is slow", "requests 1 (p72-fix)", "link     https://jira.example/browse/JIRA-1"} {
				if !slices.Contains(lines, want) {
					t.Errorf("no line is %q\ntranscript:\n%s", want, tr)
				}
			}
			if strings.Contains(tr, "bug JIRA-1: https://") {
				t.Errorf("the link was also printed as the stderr line\ntranscript:\n%s", tr)
			}
		})

		t.Run("--action url prints only the review URL", func(t *testing.T) {
			h, s := searchHome(t)
			r := s.RunKeys(`review search --action fix > "$MW_OUT/url"`,
				Key{WaitFor: searchPicker, Send: "\r"},
				Key{WaitFor: searchMenu, Send: "\x1b[B\r"})
			if r.RC != 0 {
				t.Fatalf("review search --action rc = %d, want 0\ntranscript:\n%s", r.RC, s.Transcript())
			}
			if got, want := readOut(t, h, "url"), "https://rb.test/r/4567/\n"; got != want {
				t.Errorf("stdout = %q, want %q\ntranscript:\n%s", got, want, s.Transcript())
			}
		})

		t.Run("--action remove asks for a y on the terminal", func(t *testing.T) {
			h, s := searchHome(t)
			r := s.RunKeys(`review search --action fix > "$MW_OUT/rm"`,
				Key{WaitFor: searchPicker, Send: "\r"},
				Key{WaitFor: searchMenu, Send: "\x1b[B\x1b[B\x1b[B\r"},
				Key{WaitFor: "[y/N]", Send: "y\n"})
			if r.RC != 0 {
				t.Fatalf("review search --action remove rc = %d, want 0\ntranscript:\n%s", r.RC, s.Transcript())
			}
			if got := readOut(t, h, "rm"); got != "" {
				t.Errorf("stdout = %q, want empty", got)
			}
			rec := reviewRecords(h)
			if strings.Contains(rec, "p72-fix") || !strings.Contains(rec, "p73-ui") || !strings.Contains(rec, "JIRA-1") {
				t.Errorf("after the remove, rbt.reviews.yaml should lack p72-fix and keep p73-ui and JIRA-1:\n%s", rec)
			}
		})

		t.Run("--action remove with n changes nothing", func(t *testing.T) {
			h, s := searchHome(t)
			before := reviewRecords(h)
			r := s.RunKeys(`review search --action fix`,
				Key{WaitFor: searchPicker, Send: "\r"},
				Key{WaitFor: searchMenu, Send: "\x1b[B\x1b[B\x1b[B\r"},
				Key{WaitFor: "[y/N]", Send: "n\n"})
			if r.RC != 0 {
				t.Fatalf("review search --action remove + n rc = %d, want 0\ntranscript:\n%s", r.RC, s.Transcript())
			}
			if got := reviewRecords(h); got != before {
				t.Errorf("rbt.reviews.yaml changed after n:\n%s\nwas:\n%s", got, before)
			}
			if !strings.Contains(s.Transcript(), "nothing changed") {
				t.Errorf("the transcript never says nothing changed\ntranscript:\n%s", s.Transcript())
			}
		})

		t.Run("open bug prints the link without a display", func(t *testing.T) {
			h, s := searchHome(t)
			if r := s.Run(`review profile edit work --bug-url 'https://jira.example/browse/{id}'`); r.RC != 0 {
				t.Fatalf("profile edit --bug-url rc = %d\ntranscript:\n%s", r.RC, s.Transcript())
			}
			r := s.RunKeys(`review search --action login > "$MW_OUT/open"`,
				Key{WaitFor: searchPicker, Send: "\r"},
				Key{WaitFor: searchMenu, Send: "\r"})
			if r.RC != 0 {
				t.Fatalf("review search --action on a bug rc = %d, want 0\ntranscript:\n%s", r.RC, s.Transcript())
			}
			if got, want := readOut(t, h, "open"), "https://jira.example/browse/JIRA-1\n"; got != want {
				t.Errorf("stdout = %q, want %q\ntranscript:\n%s", got, want, s.Transcript())
			}
		})

		t.Run("Tab moves to the bugs section", func(t *testing.T) {
			h, s := searchHome(t)
			r := s.RunKeys(`review search > "$MW_OUT/pick"`, Key{WaitFor: searchPicker, Send: "\t\r"})
			if r.RC != 0 {
				t.Fatalf("review search + Tab Enter rc = %d, want 0\ntranscript:\n%s", r.RC, s.Transcript())
			}
			// Tab jumped to the first bug, JIRA-1, which prints its bug line (D-17).
			if got, want := readOut(t, h, "pick"), "bug:JIRA-1\tlogin is slow\n"; got != want {
				t.Errorf("stdout = %q, want %q (the bug JIRA-1)\ntranscript:\n%s", got, want, s.Transcript())
			}
			if !strings.Contains(s.Transcript(), "tab/←→ section") {
				t.Errorf("the footer never named the section keys\ntranscript:\n%s", s.Transcript())
			}
		})

		t.Run("Esc prints nothing and exits 130", func(t *testing.T) {
			h, s := searchHome(t)
			before := reviewRecords(h)
			r := s.RunKeys(`review search > "$MW_OUT/esc"`, Key{WaitFor: searchPicker, Send: "\x1b"})
			if r.RC != 130 {
				t.Fatalf("review search + Esc rc = %d, want 130\ntranscript:\n%s", r.RC, s.Transcript())
			}
			if got := readOut(t, h, "esc"); got != "" {
				t.Errorf("stdout = %q after Esc, want empty", got)
			}
			if got := reviewRecords(h); got != before {
				t.Errorf("rbt.reviews.yaml changed by a cancelled search:\n%s\nwas:\n%s", got, before)
			}
		})
	})
}
