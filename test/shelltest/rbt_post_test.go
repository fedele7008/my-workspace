package shelltest

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

// The post tests run the rbt wrapper in a live shell on a pty with the fake rbt
// (test/fixtures/bin/mw-fake-argv) on PATH, inside a registered repo p72 that is a
// real git checkout on branch fix-login. The fake gets its own directory with only
// `rbt` in it: the shared fixtures directory also holds a fake git, and the offer
// asks the lane's real git for the branch.

// postHome is a home with the repo and rbt add-ons enabled, repo p72 registered
// over ~/work/prod-7.2 (a git checkout on fix-login) and a PATH whose only fake is
// rbt.
func postHome(t *testing.T) (h *Home, path string) {
	t.Helper()
	h = NewHome(t)
	h.WriteConfig("schema: 1\naddons:\n  repo:\n    enabled: true\n  rbt:\n    enabled: true\n")
	h.WriteFile(".config/my-workspace/repo.yaml", `schema: 1
profiles:
  - alias: p72
    parent: ~/work
    dir: prod-7.2
    project: prod
    version: "7.2"
    remote: git@example.com:team/prod.git
    ref: fix-login
    ref_type: branch
`)
	repo := h.Path("work/prod-7.2")
	if err := os.MkdirAll(repo, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := gitIn(repo, h.Env(), "init", "-q"); err != nil {
		t.Fatal(err)
	}
	// No `init -b` on git 2.25 (the fish31 lane); an unborn HEAD names the branch.
	if err := gitIn(repo, h.Env(), "symbolic-ref", "HEAD", "refs/heads/fix-login"); err != nil {
		t.Fatal(err)
	}
	bin := h.Path("fakebin")
	if err := os.MkdirAll(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(fixturesBin+"/mw-fake-argv", filepath.Join(bin, "rbt")); err != nil {
		t.Fatal(err)
	}
	return h, "PATH=" + bin + ":/opt/mw/bin:/usr/local/bin:/usr/bin:/bin"
}

// postShell is the shell the post tests run in: bash everywhere except the fish31
// lane, which proves the same flow in fish 3.1.
func postShell() Shell {
	if Lane() == "fish31" {
		return Fish
	}
	return Bash
}

// exportCmd sets environment variables for the session's later commands.
func exportCmd(sh Shell, kv ...string) string {
	var parts []string
	for i := 0; i+1 < len(kv); i += 2 {
		if sh == Fish {
			parts = append(parts, "set -gx "+kv[i]+" "+kv[i+1])
		} else {
			parts = append(parts, "export "+kv[i]+"="+kv[i+1])
		}
	}
	return strings.Join(parts, "; ")
}

// startPost starts the session inside the repo with the default rbt profile work
// (server https://rb.test), the fake rbt answering posts as review request rr.
func startPost(t *testing.T, h *Home, path string, sh Shell, extra ...string) *Session {
	t.Helper()
	env := append([]string{path, "MW_FAKE_LOG=" + h.Path("fake.log")}, extra...)
	s := Start(t, h, sh, Interactive, StartOpts{ExtraEnv: env})
	for _, cmd := range []string{
		"cd ~/work/prod-7.2",
		"review profile add work --server https://rb.test",
		"review profile use work --global",
	} {
		if r := s.Run(cmd); r.RC != 0 {
			t.Fatalf("%q rc = %d\ntranscript:\n%s", cmd, r.RC, s.Transcript())
		}
	}
	return s
}

// reviewRecords is rbt.reviews.yaml, "" when it does not exist.
func reviewRecords(h *Home) string {
	b, err := os.ReadFile(h.Path(".config/my-workspace/rbt.reviews.yaml"))
	if err != nil {
		return ""
	}
	return string(b)
}

// savePost posts review request rr through the wrapper and confirms the offered
// form with Enter.
func savePost(t *testing.T, s *Session, sh Shell, rr string) {
	t.Helper()
	if r := s.Run(exportCmd(sh, "MW_FAKE_RBT_RR", rr)); r.RC != 0 {
		t.Fatalf("export rc = %d\ntranscript:\n%s", r.RC, s.Transcript())
	}
	r := s.RunKeys(fullScreenCmd(sh, "rbt post"), Key{WaitFor: "p72-fix-login", Send: "\r"})
	if r.RC != 0 {
		t.Fatalf("rbt post rc = %d, want 0\ntranscript:\n%s", r.RC, s.Transcript())
	}
}

// TestWrapPostCapture (RBT-09, SHELL-06; D-21, D-22): `rbt post` through the
// wrapper shows rbt's own output as it prints it, then offers to save the new
// review request in a small form whose alias is the repo and the branch
// (p72-fix-login). Enter saves the record (server of the profile, id 4567, repo
// p72) and prints what it saved; Esc saves nothing; either way the status is rbt's
// 0. rbt's stdin is still the terminal, so its own prompts work (RESEARCH F14).
func TestWrapPostCapture(t *testing.T) {
	RequireContainer(t)
	sh := postShell()
	t.Run(Lane()+"/"+string(sh), func(t *testing.T) {
		t.Run("Enter saves the offered alias", func(t *testing.T) {
			h, path := postHome(t)
			s := startPost(t, h, path, sh, "MW_FAKE_RBT_RR=4567")
			mark := len(s.Transcript())
			r := s.RunKeys(fullScreenCmd(sh, "rbt post"), Key{WaitFor: "p72-fix-login", Send: "\r"})
			if r.RC != 0 {
				t.Fatalf("rbt post rc = %d, want 0\ntranscript:\n%s", r.RC, s.Transcript())
			}
			tr := s.Transcript()[mark:]
			for _, want := range []string{"Review request #4567 posted.", "saved review request 4567 as p72-fix-login"} {
				if !strings.Contains(tr, want) {
					t.Errorf("transcript lacks %q\ntranscript:\n%s", want, tr)
				}
			}
			if i, j := strings.Index(tr, "Review request #4567 posted."), strings.Index(tr, "saved review request"); i < 0 || j < i {
				t.Errorf("rbt's own output must come before the offer's answer (posted at %d, saved at %d)", i, j)
			}
			rec := reviewRecords(h)
			for _, want := range []string{"alias: p72-fix-login", "server: https://rb.test", "id: 4567", "repo: p72", "server_source: profile"} {
				if !strings.Contains(rec, want) {
					t.Errorf("rbt.reviews.yaml lacks %q:\n%s", want, rec)
				}
			}
		})

		t.Run("Esc saves nothing and the status is still rbt's", func(t *testing.T) {
			h, path := postHome(t)
			s := startPost(t, h, path, sh, "MW_FAKE_RBT_RR=4568")
			mark := len(s.Transcript())
			r := s.RunKeys(fullScreenCmd(sh, "rbt post"), Key{WaitFor: "p72-fix-login", Send: "\x1b"})
			if r.RC != 0 {
				t.Fatalf("rbt post rc = %d after Esc, want 0\ntranscript:\n%s", r.RC, s.Transcript())
			}
			if tr := s.Transcript()[mark:]; strings.Contains(tr, "saved review request") {
				t.Errorf("Esc saved something:\n%s", tr)
			}
			if rec := reviewRecords(h); rec != "" {
				t.Errorf("rbt.reviews.yaml exists after Esc:\n%s", rec)
			}
		})

		t.Run("rbt's prompt reads the terminal", func(t *testing.T) {
			h, path := postHome(t)
			ttyLog := h.Path("tty.log")
			s := startPost(t, h, path, sh, "MW_FAKE_RBT_PROMPT=1", "MW_FAKE_TTY_LOG="+ttyLog)
			r := s.RunKeys("rbt post", Key{WaitFor: "Username: ", Send: "bob\n"})
			if r.RC != 0 {
				t.Fatalf("rbt post rc = %d\ntranscript:\n%s", r.RC, s.Transcript())
			}
			b, err := os.ReadFile(ttyLog)
			if err != nil {
				t.Fatalf("rbt never reached its prompt (no tty log: %v)\ntranscript:\n%s", err, s.Transcript())
			}
			if got := strings.TrimSpace(string(b)); got != "stdin-is-tty" {
				t.Errorf("rbt's stdin is %q while its stdout is piped, want stdin-is-tty\ntranscript:\n%s", got, s.Transcript())
			}
		})
	})
}

// TestWrapPostBugs (RBT-10, RBT-12; D-01, D-05, D-06): on a real terminal a post
// that carries a bug ID opens the save form on its `detected bugs` list with the ID
// ticked (D-19, D-24 as amended 2026-11-30), and Enter saves the request under it
// (the bug is created by the save); Ctrl-J leaves that list for the new-bug field,
// and a typed ID is saved with the ticked one, while a recorded bug that was not
// sent stays unticked and unfiled; a post of an already saved
// request that lists a bug its record lacks asks Append / Replace / Skip: Enter
// (the default, Append) files the request under the new bug, Esc is Skip and leaves
// the record alone. With recorded bugs the form asks for the new bug first and
// Ctrl-J reaches the existing-bugs list, most recently used first (D-19, D-02).
// rbt's own status is 0 in every case.
func TestWrapPostBugs(t *testing.T) {
	RequireContainer(t)
	sh := postShell()
	t.Run(Lane()+"/"+string(sh), func(t *testing.T) {
		t.Run("the form is pre-filled with the post's bug", func(t *testing.T) {
			h, path := postHome(t)
			s := startPost(t, h, path, sh, "MW_FAKE_RBT_RR=4567")
			mark := len(s.Transcript())
			r := s.RunKeys(fullScreenCmd(sh, "rbt post --bug A-1"), Key{WaitFor: "p72-fix-login", Send: "\r"})
			if r.RC != 0 {
				t.Fatalf("rbt post rc = %d, want 0\ntranscript:\n%s", r.RC, s.Transcript())
			}
			tr := s.Transcript()[mark:]
			for _, want := range []string{"detected bugs (space picks)", "new bug (optional)", "created bug A-1", "saved review request 4567 as p72-fix-login"} {
				if !strings.Contains(tr, want) {
					t.Errorf("transcript lacks %q\ntranscript:\n%s", want, tr)
				}
			}
			if want := "✓ A-1 (sent with the post)"; !strings.Contains(plainText(tr), want) {
				t.Errorf("transcript lacks %q\ntranscript:\n%s", want, tr)
			}
			rec := reviewRecords(h)
			for _, want := range []string{"alias: p72-fix-login", "id: 4567", "A-1"} {
				if !strings.Contains(rec, want) {
					t.Errorf("rbt.reviews.yaml lacks %q:\n%s", want, rec)
				}
			}
		})

		// D-19 as amended 2026-11-30: the sent A-1 is ticked in the detected list;
		// Ctrl-J moves to the new-bug field, N-7 is typed and Enter saves the request
		// under A-1 and N-7. The recorded A-2 was not sent, so it stays unticked in the
		// existing-bugs list and is not filed.
		t.Run("Ctrl-J leaves the detected list and a typed ID is saved with the ticked one", func(t *testing.T) {
			h, path := postHome(t)
			s := startPost(t, h, path, sh, "MW_FAKE_RBT_RR=4593")
			if r := s.Run("review bug add A-2"); r.RC != 0 {
				t.Fatalf("review bug add rc = %d\ntranscript:\n%s", r.RC, s.Transcript())
			}
			mark := len(s.Transcript())
			r := s.RunKeys(fullScreenCmd(sh, "rbt post --bug A-1"),
				Key{WaitFor: "p72-fix-login", Send: keyCtrlJ},
				// The renderer redraws only what changed, so wait for the input's own
				// hint (`ctrl+j/k move`), which the list hint never shows.
				Key{WaitFor: "ctrl+j/k", Send: "N-7\r"})
			if r.RC != 0 {
				t.Fatalf("rbt post rc = %d, want 0\ntranscript:\n%s", r.RC, s.Transcript()[mark:])
			}
			if tr := s.Transcript()[mark:]; !strings.Contains(tr, "saved review request 4593 as p72-fix-login") {
				t.Errorf("transcript lacks the save line\ntranscript:\n%s", tr)
			}
			for _, c := range []struct {
				bug   string
				filed bool
			}{{"A-1", true}, {"N-7", true}, {"A-2", false}} {
				at := len(s.Transcript())
				r := s.Run("review bug show " + c.bug)
				out := s.Transcript()[at:]
				if r.RC != 0 || strings.Contains(out, "p72-fix-login  #4593") != c.filed {
					t.Errorf("review bug show %s rc = %d, want p72-fix-login listed: %v\ntranscript:\n%s", c.bug, r.RC, c.filed, out)
				}
			}
		})

		t.Run("a saved request asks Append / Replace / Skip and Enter appends", func(t *testing.T) {
			h, path := postHome(t)
			s := startPost(t, h, path, sh, "MW_FAKE_RBT_RR=4567")
			savePost(t, s, sh, "4567")
			mark := len(s.Transcript())
			r := s.RunKeys(fullScreenCmd(sh, "rbt post -r 4567 --bug A-2"), Key{WaitFor: "append", Send: "\r"})
			if r.RC != 0 {
				t.Fatalf("rbt post rc = %d, want 0\ntranscript:\n%s", r.RC, s.Transcript())
			}
			tr := s.Transcript()[mark:]
			for _, want := range []string{"replace", "skip", "Review Board still lists", "p72-fix-login: filed under A-2"} {
				if !strings.Contains(tr, want) {
					t.Errorf("transcript lacks %q\ntranscript:\n%s", want, tr)
				}
			}
			if rec := reviewRecords(h); !strings.Contains(rec, "A-2") {
				t.Errorf("rbt.reviews.yaml does not list A-2:\n%s", rec)
			}
		})

		t.Run("Esc is Skip: the record stays as it was", func(t *testing.T) {
			h, path := postHome(t)
			s := startPost(t, h, path, sh, "MW_FAKE_RBT_RR=4567")
			savePost(t, s, sh, "4567")
			saved := reviewRecords(h)
			mark := len(s.Transcript())
			r := s.RunKeys(fullScreenCmd(sh, "rbt post -r 4567 --bug A-3"), Key{WaitFor: "append", Send: "\x1b"})
			if r.RC != 0 {
				t.Fatalf("rbt post rc = %d after Esc, want 0\ntranscript:\n%s", r.RC, s.Transcript())
			}
			if tr := s.Transcript()[mark:]; strings.Contains(tr, "filed under") {
				t.Errorf("Esc filed something:\n%s", tr)
			}
			if got := reviewRecords(h); got != saved || strings.Contains(got, "A-3") {
				t.Errorf("rbt.reviews.yaml changed by Esc:\n%s\nwas:\n%s", got, saved)
			}
		})

		// D-14 + D-01: the profile's branch rule finds JIRA-1234 in the branch name, so
		// the form opens with it filled in and Enter alone files the request under it.
		t.Run("a branch match pre-fills the form", func(t *testing.T) {
			h, path := postHome(t)
			repo := h.Path("work/prod-7.2")
			if err := gitIn(repo, h.Env(), "symbolic-ref", "HEAD", "refs/heads/JIRA-1234-fix-login"); err != nil {
				t.Fatal(err)
			}
			s := startPost(t, h, path, sh, "MW_FAKE_RBT_RR=4590")
			if r := s.Run("review profile edit work --bug-from-branch '[A-Z]+-[0-9]+'"); r.RC != 0 {
				t.Fatalf("profile edit rc = %d\ntranscript:\n%s", r.RC, s.Transcript())
			}
			mark := len(s.Transcript())
			r := s.RunKeys(fullScreenCmd(sh, "rbt post"), Key{WaitFor: "JIRA-1234", Send: "\r"})
			if r.RC != 0 {
				t.Fatalf("rbt post rc = %d, want 0\ntranscript:\n%s", r.RC, s.Transcript())
			}
			tr := s.Transcript()[mark:]
			for _, want := range []string{"created bug JIRA-1234", "saved review request 4590 as p72-JIRA-1234-fix-login"} {
				if !strings.Contains(tr, want) {
					t.Errorf("transcript lacks %q\ntranscript:\n%s", want, tr)
				}
			}
			rec := reviewRecords(h)
			for _, want := range []string{"alias: p72-JIRA-1234-fix-login", "id: 4590", "JIRA-1234"} {
				if !strings.Contains(rec, want) {
					t.Errorf("rbt.reviews.yaml lacks %q:\n%s", want, rec)
				}
			}
		})

		// D-06 on the update path: `review update <alias> --bug <new ID>` asks Append /
		// Replace / Skip, Enter appends and rbt gets the bug as --bugs-closed.
		t.Run("review update asks about a new bug", func(t *testing.T) {
			h, path := postHome(t)
			s := startPost(t, h, path, sh, "MW_FAKE_RBT_RR=4591")
			savePost(t, s, sh, "4591")
			mark := len(s.Transcript())
			r := s.RunKeys(fullScreenCmd(sh, "review update p72-fix-login --bug A-6"), Key{WaitFor: "append", Send: "\r"})
			if r.RC != 0 {
				t.Fatalf("review update rc = %d, want 0\ntranscript:\n%s", r.RC, s.Transcript())
			}
			tr := s.Transcript()[mark:]
			for _, want := range []string{"created bug A-6", "p72-fix-login: filed under A-6"} {
				if !strings.Contains(tr, want) {
					t.Errorf("transcript lacks %q\ntranscript:\n%s", want, tr)
				}
			}
			log, err := os.ReadFile(h.Path("fake.log"))
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(string(log), "\x00--bugs-closed=A-6\x00-r\x004591\x00") {
				t.Errorf("fake rbt log lacks --bugs-closed=A-6 -r 4591:\n%q", log)
			}
			if rec := reviewRecords(h); !strings.Contains(rec, "A-6") {
				t.Errorf("rbt.reviews.yaml does not list A-6:\n%s", rec)
			}
		})
	})
}

// detectCheckout turns the post home's checkout into one detection reads: a base
// commit on main, then branch JIRA-77-fix with one commit whose body names
// JIRA-78. The base is found as `main` (no tracking branch, no upstream).
func detectCheckout(t *testing.T, h *Home) {
	t.Helper()
	repo := h.Path("work/prod-7.2")
	env := h.Env()
	steps := [][]string{
		{"symbolic-ref", "HEAD", "refs/heads/main"},
		{"commit", "-q", "--allow-empty", "-m", "base"},
		{"checkout", "-q", "-b", "JIRA-77-fix"},
		{"commit", "-q", "--allow-empty", "-m", "fix the crash", "-m", "Also closes JIRA-78."},
	}
	for _, args := range steps {
		if err := gitIn(repo, env, args...); err != nil {
			t.Fatal(err)
		}
	}
}

// TestWrapPostDetect (RBT-21, RBT-23; D-19, D-24 as amended 2026-11-30): a new
// post finds its bug IDs in the branch name and the commits since the base, on a
// real terminal and in the lane's own git. With the built-in default the checklist
// opens before rbt runs: the branch's JIRA-77 ticked, the commit's JIRA-78 not.
// Enter posts with --bugs-closed=JIRA-77 and the save form then lists both in its
// `detected bugs` list with their origins, the sent JIRA-77 ticked and JIRA-78 not;
// ticking JIRA-78 and Enter saves the request under both. Esc on the checklist
// posts without them, so the form lists both unticked. A profile pattern's branch
// hit is sent with no checklist at all. rbt's status is 0 in every case.
func TestWrapPostDetect(t *testing.T) {
	RequireContainer(t)
	sh := postShell()
	t.Run(Lane()+"/"+string(sh), func(t *testing.T) {
		t.Run("Enter posts the ticked branch ID and the save form has every detected ID", func(t *testing.T) {
			h, path := postHome(t)
			detectCheckout(t, h)
			s := startPost(t, h, path, sh, "MW_FAKE_RBT_RR=4601")
			mark := len(s.Transcript())
			r := s.RunKeys(fullScreenCmd(sh, "rbt post"),
				Key{WaitFor: "Detected bug IDs", Send: "\r"},
				Key{WaitFor: "p72-JIRA-77-fix", Send: keyNext + " \r"})
			if r.RC != 0 {
				t.Fatalf("rbt post rc = %d, want 0\ntranscript:\n%s", r.RC, s.Transcript()[mark:])
			}
			tr := plainText(s.Transcript()[mark:])
			for _, want := range []string{
				"✓ JIRA-77 (branch JIRA-77-fix)",
				"• JIRA-78 (commit ",
				": fix the crash)",
				"saved review request 4601 as p72-JIRA-77-fix",
			} {
				if !strings.Contains(tr, want) {
					t.Errorf("transcript lacks %q\ntranscript:\n%s", want, tr)
				}
			}
			// The checklist draws similar rows before rbt runs; the save form's rows
			// come after rbt's output.
			_, form, _ := strings.Cut(tr, "Review request #4601 posted.")
			for _, want := range []string{"detected bugs", "✓ JIRA-77 (branch JIRA-77-fix)", "• JIRA-78 (commit "} {
				if !strings.Contains(form, want) {
					t.Errorf("the save form lacks %q\ntranscript:\n%s", want, form)
				}
			}
			if i, j := strings.Index(tr, "Detected bug IDs"), strings.Index(tr, "Review request #4601 posted."); i < 0 || j < i {
				t.Errorf("the checklist is not shown before rbt runs (at %d and %d)\ntranscript:\n%s", i, j, tr)
			}
			log := fakeLog(t, h.Path("fake.log"))
			if !strings.Contains(log, "\x00--bugs-closed=JIRA-77\x00") || strings.Contains(log, "JIRA-78") {
				t.Errorf("fake rbt log does not carry --bugs-closed=JIRA-77 alone:\n%q", log)
			}
			rec := reviewRecords(h)
			for _, want := range []string{"alias: p72-JIRA-77-fix", "id: 4601", "JIRA-77", "JIRA-78"} {
				if !strings.Contains(rec, want) {
					t.Errorf("rbt.reviews.yaml lacks %q:\n%s", want, rec)
				}
			}
		})

		t.Run("Esc on the checklist posts without the IDs; the form still offers them", func(t *testing.T) {
			h, path := postHome(t)
			detectCheckout(t, h)
			s := startPost(t, h, path, sh, "MW_FAKE_RBT_RR=4602")
			mark := len(s.Transcript())
			r := s.RunKeys(fullScreenCmd(sh, "rbt post"),
				Key{WaitFor: "Detected bug IDs", Send: "\x1b"},
				Key{WaitFor: "p72-JIRA-77-fix", Send: "\x1b"})
			if r.RC != 0 {
				t.Fatalf("rbt post rc = %d after Esc, want 0\ntranscript:\n%s", r.RC, s.Transcript()[mark:])
			}
			tr := plainText(s.Transcript()[mark:])
			_, form, posted := strings.Cut(tr, "Review request #4602 posted.")
			if !posted {
				t.Errorf("transcript lacks the post line\ntranscript:\n%s", tr)
			}
			// Nothing was sent, so both detected IDs are listed unticked.
			for _, want := range []string{"• JIRA-77 (branch JIRA-77-fix)", "• JIRA-78 (commit "} {
				if !strings.Contains(form, want) {
					t.Errorf("the save form lacks %q\ntranscript:\n%s", want, form)
				}
			}
			if log := fakeLog(t, h.Path("fake.log")); strings.Contains(log, "--bugs-closed") {
				t.Errorf("Esc still sent the bug IDs:\n%q", log)
			}
			if rec := reviewRecords(h); rec != "" {
				t.Errorf("rbt.reviews.yaml exists after Esc on the save form:\n%s", rec)
			}
		})

		// A-WR-05: Ctrl-C is the universal abort key, so it never creates the request.
		t.Run("Ctrl-C on the checklist aborts: rc 130, rbt never runs", func(t *testing.T) {
			h, path := postHome(t)
			detectCheckout(t, h)
			s := startPost(t, h, path, sh, "MW_FAKE_RBT_RR=4604")
			mark := len(s.Transcript())
			r := s.RunKeys(fullScreenCmd(sh, "rbt post"),
				Key{WaitFor: "Detected bug IDs", Send: "\x03"})
			if r.RC != 130 {
				t.Fatalf("rbt post rc = %d after Ctrl-C, want 130\ntranscript:\n%s", r.RC, s.Transcript()[mark:])
			}
			if tr := plainText(s.Transcript()[mark:]); strings.Contains(tr, "Review request #4604 posted.") {
				t.Errorf("rbt posted after Ctrl-C\ntranscript:\n%s", tr)
			}
			// The fake writes its log only when it runs; no log is the expected case.
			if log, err := os.ReadFile(h.Path("fake.log")); err == nil && strings.Contains(string(log), "\x00post\x00") {
				t.Errorf("fake rbt post was run after Ctrl-C:\n%q", log)
			}
			if rec := reviewRecords(h); rec != "" {
				t.Errorf("rbt.reviews.yaml exists after Ctrl-C:\n%s", rec)
			}
		})

		t.Run("a profile pattern's branch hit is sent with no checklist", func(t *testing.T) {
			h, path := postHome(t)
			repo := h.Path("work/prod-7.2")
			if err := gitIn(repo, h.Env(), "symbolic-ref", "HEAD", "refs/heads/bug-123456-fix"); err != nil {
				t.Fatal(err)
			}
			s := startPost(t, h, path, sh, "MW_FAKE_RBT_RR=4603")
			if r := s.Run("review profile edit work --bug-pattern '[Bb]ug[ _-]?([0-9]+)'"); r.RC != 0 {
				t.Fatalf("profile edit rc = %d\ntranscript:\n%s", r.RC, s.Transcript())
			}
			mark := len(s.Transcript())
			r := s.RunKeys(fullScreenCmd(sh, "rbt post"), Key{WaitFor: "p72-bug-123456-fix", Send: "\r"})
			if r.RC != 0 {
				t.Fatalf("rbt post rc = %d, want 0\ntranscript:\n%s", r.RC, s.Transcript()[mark:])
			}
			tr := plainText(s.Transcript()[mark:])
			if strings.Contains(tr, "Detected bug IDs") {
				t.Errorf("the checklist opened for a profile pattern's branch hit\ntranscript:\n%s", tr)
			}
			for _, want := range []string{"created bug 123456", "saved review request 4603 as p72-bug-123456-fix"} {
				if !strings.Contains(tr, want) {
					t.Errorf("transcript lacks %q\ntranscript:\n%s", want, tr)
				}
			}
			if log := fakeLog(t, h.Path("fake.log")); !strings.Contains(log, "\x00--bugs-closed=123456\x00") {
				t.Errorf("fake rbt log lacks --bugs-closed=123456:\n%q", log)
			}
			if rec := reviewRecords(h); !strings.Contains(rec, "alias: p72-bug-123456-fix") || !strings.Contains(rec, "123456") {
				t.Errorf("rbt.reviews.yaml does not file p72-bug-123456-fix under 123456:\n%s", rec)
			}
		})
	})
}

// TestWrapPostRepeat (RBT-09 idempotency and failure edges, RBT-07): once review
// request 4567 is saved as p72-fix-login, `review update p72-fix-login` posts it
// again without opening the form or saying anything about saving, and leaves
// rbt.reviews.yaml byte for byte as it was; a post that fails (status 1) or is
// interrupted (130) opens no form, saves no record and returns rbt's status. The
// session's terminal is a line-mode one (TERM=dumb), so a form that wrongly
// opened would wait for answers and time the step out.
func TestWrapPostRepeat(t *testing.T) {
	RequireContainer(t)
	sh := Bash
	t.Run(Lane()+"/"+string(sh), func(t *testing.T) {
		h, path := postHome(t)
		s := startPost(t, h, path, sh, "MW_FAKE_RBT_RR=4567")
		savePost(t, s, sh, "4567")
		saved := reviewRecords(h)
		if !strings.Contains(saved, "alias: p72-fix-login") {
			t.Fatalf("the first post did not save p72-fix-login:\n%s\ntranscript:\n%s", saved, s.Transcript())
		}
		quiet := func(what, tr string) {
			t.Helper()
			for _, bad := range []string{"alias", "save with", "saved review request", "could not read"} {
				if strings.Contains(tr, bad) {
					t.Errorf("%s: the transcript has %q\ntranscript:\n%s", what, bad, tr)
				}
			}
		}

		// An update of the saved request: no form, no hint, nothing written.
		mark := len(s.Transcript())
		if r := s.Run("review update p72-fix-login"); r.RC != 0 {
			t.Fatalf("review update rc = %d, want 0\ntranscript:\n%s", r.RC, s.Transcript())
		}
		tr := s.Transcript()[mark:]
		if !strings.Contains(tr, "Review request #4567 posted.") {
			t.Errorf("rbt's own output is missing from the update\ntranscript:\n%s", tr)
		}
		quiet("update of a saved request", tr)
		if got := reviewRecords(h); got != saved {
			t.Errorf("rbt.reviews.yaml changed by an update:\n%s\nwas:\n%s", got, saved)
		}

		// A post that fails: rbt's status, no form, no record.
		if r := s.Run(exportCmd(sh, "MW_FAKE_RC", "1", "MW_FAKE_RBT_RR", "4569")); r.RC != 0 {
			t.Fatalf("export rc = %d", r.RC)
		}
		mark = len(s.Transcript())
		if r := s.Run("rbt post"); r.RC != 1 {
			t.Fatalf("a failed post rc = %d, want rbt's 1\ntranscript:\n%s", r.RC, s.Transcript())
		}
		quiet("failed post", s.Transcript()[mark:])

		// An interrupted post (130 is rbt's status after Ctrl-C).
		if r := s.Run(exportCmd(sh, "MW_FAKE_RC", "130")); r.RC != 0 {
			t.Fatalf("export rc = %d", r.RC)
		}
		mark = len(s.Transcript())
		if r := s.Run("rbt post"); r.RC != 130 {
			t.Fatalf("an interrupted post rc = %d, want 130\ntranscript:\n%s", r.RC, s.Transcript())
		}
		quiet("interrupted post", s.Transcript()[mark:])
		if got := reviewRecords(h); got != saved {
			t.Errorf("rbt.reviews.yaml changed by a failed post:\n%s\nwas:\n%s", got, saved)
		}
	})
}

// TestWrapPostPromptOrder (F-01, D-29, SHELL-06): on a terminal, RBTools 0.6 prints
// its login message on stdout and its `Username:` prompt on stderr, and the wrapper
// must not let the prompt overtake the message. With the fake rbt's auth mode in a
// live bash, zsh and fish, the message line and the `Enter authorization
// information` line come before `Username: ` in three runs out of three; rbt's
// stdout is a terminal under the wrapper (the add-on gives it a pseudo-terminal,
// not a pipe); and the posted lines are still read through that terminal (CR LF)
// so the save offer works.
func TestWrapPostPromptOrder(t *testing.T) {
	ForEachShellModeIn(t, []Mode{Interactive}, func(t *testing.T, sh Shell, _ Mode) {
		h, path := postHome(t)
		stdoutLog := h.Path("stdout.log")
		s := startPost(t, h, path, sh, "MW_FAKE_RBT_PROMPT=auth", "MW_FAKE_STDOUT_LOG="+stdoutLog)

		const banner = "==> HTTP Authentication Required"
		const realm = `Enter authorization information for "Web API" at rb.test`
		const prompt = "Username: "
		late := 0
		var lateTr string
		for i := 0; i < 3; i++ {
			mark := len(s.Transcript())
			r := s.RunKeys("rbt post", Key{WaitFor: prompt, Send: "dev\n"})
			if r.RC != 0 {
				t.Fatalf("run %d: rbt post rc = %d, want 0\ntranscript:\n%s", i+1, r.RC, s.Transcript())
			}
			tr := s.Transcript()[mark:]
			b, rl, u := strings.Index(tr, banner), strings.Index(tr, realm), strings.Index(tr, prompt)
			if b < 0 || rl < 0 || u < 0 || b > rl || rl > u {
				late++
				lateTr = tr
			}
		}
		if late > 0 {
			t.Errorf("the login message came after (or without) the Username prompt in %d of 3 runs; last bad run:\n%s", late, lateTr)
		}

		log, _ := os.ReadFile(stdoutLog)
		lines := strings.Split(strings.TrimSpace(string(log)), "\n")
		ok := len(lines) == 3
		for _, l := range lines {
			if !strings.HasPrefix(l, "stdout-is-tty ") {
				ok = false
			}
		}
		if !ok {
			t.Errorf("rbt's stdout under the wrapper: %q, want stdout-is-tty lines", string(log))
		}

		// The posted line is read through the terminal and the save offer works.
		if r := s.Run(exportCmd(sh, "MW_FAKE_RBT_RR", "4567")); r.RC != 0 {
			t.Fatalf("export rc = %d\ntranscript:\n%s", r.RC, s.Transcript())
		}
		mark := len(s.Transcript())
		r := s.RunKeys(fullScreenCmd(sh, "rbt post"),
			Key{WaitFor: prompt, Send: "dev\n"},
			Key{WaitFor: "p72-fix-login", Send: "\r"})
		if r.RC != 0 {
			t.Fatalf("rbt post with a posted request: rc = %d, want 0\ntranscript:\n%s", r.RC, s.Transcript())
		}
		tr := s.Transcript()[mark:]
		for _, want := range []string{"Review request #4567 posted.", "saved review request 4567 as p72-fix-login"} {
			if !strings.Contains(tr, want) {
				t.Errorf("transcript lacks %q\ntranscript:\n%s", want, tr)
			}
		}
		if strings.Contains(tr, "could not read the new review request id") {
			t.Errorf("the posted line was not read through the terminal:\n%s", tr)
		}
		rec := reviewRecords(h)
		for _, want := range []string{"id: 4567", "alias: p72-fix-login"} {
			if !strings.Contains(rec, want) {
				t.Errorf("rbt.reviews.yaml lacks %q:\n%s", want, rec)
			}
		}
	})
}

// setSessionSize sets the window size of the session's terminal, which makes the
// kernel send SIGWINCH to the terminal's foreground job. The ioctl runs inside
// RawConn.Control: File.Fd() would switch the harness's master to blocking mode.
func setSessionSize(t *testing.T, s *Session, rows, cols uint16) {
	t.Helper()
	rc, err := s.f.SyscallConn()
	if err != nil {
		t.Fatal(err)
	}
	var ioErr error
	if err := rc.Control(func(fd uintptr) {
		ioErr = unix.IoctlSetWinsize(int(fd), unix.TIOCSWINSZ, &unix.Winsize{Row: rows, Col: cols})
	}); err != nil {
		t.Fatal(err)
	}
	if ioErr != nil {
		t.Fatalf("TIOCSWINSZ: %v", ioErr)
	}
}

// TestWrapPostPTY (D-29, SHELL-06): what has to hold while rbt writes to a
// pseudo-terminal the add-on reads. Ctrl-C at rbt's prompt returns 130 with the
// terminal's settings and the records unchanged; rbt's own status comes back;
// `rbt post | cat` keeps the pipe and still reads and offers the post; a stderr that
// goes to a file stays rbt's own while the rest still goes through the pty; and rbt
// sees the terminal's size, also after a resize while it runs.
func TestWrapPostPTY(t *testing.T) {
	ForEachShellModeIn(t, []Mode{Interactive}, func(t *testing.T, sh Shell, _ Mode) {
		session := func(t *testing.T, extra ...string) (*Home, *Session, string) {
			t.Helper()
			h, path := postHome(t)
			stdoutLog := h.Path("stdout.log")
			s := startPost(t, h, path, sh, append([]string{"MW_FAKE_STDOUT_LOG=" + stdoutLog}, extra...)...)
			return h, s, stdoutLog
		}
		readLog := func(p string) string {
			b, _ := os.ReadFile(p)
			return string(b)
		}

		t.Run("Ctrl-C at the prompt returns 130 and changes nothing", func(t *testing.T) {
			h, s, _ := session(t)
			if r := s.Run("stty -g > ~/stty.before"); r.RC != 0 {
				t.Fatalf("stty rc = %d\ntranscript:\n%s", r.RC, s.Transcript())
			}
			if r := s.Run(exportCmd(sh, "MW_FAKE_RBT_RR", "4569", "MW_FAKE_RBT_PROMPT", "auth")); r.RC != 0 {
				t.Fatalf("export rc = %d", r.RC)
			}
			mark := len(s.Transcript())
			r := s.RunKeys("rbt post", Key{WaitFor: "Username: ", Send: "\x03"})
			if r.RC != 130 {
				t.Fatalf("rbt post after Ctrl-C: rc = %d, want 130\ntranscript:\n%s", r.RC, s.Transcript())
			}
			if r := s.Run("stty -g > ~/stty.after"); r.RC != 0 {
				t.Fatalf("stty rc = %d\ntranscript:\n%s", r.RC, s.Transcript())
			}
			before, _ := os.ReadFile(h.Path("stty.before"))
			after, _ := os.ReadFile(h.Path("stty.after"))
			if len(before) == 0 || string(before) != string(after) {
				t.Errorf("the terminal's settings changed: before %q, after %q", before, after)
			}
			if rec := reviewRecords(h); rec != "" {
				t.Errorf("rbt.reviews.yaml exists after Ctrl-C:\n%s", rec)
			}
			tr := s.Transcript()[mark:]
			for _, bad := range []string{"save review request", "could not read"} {
				if strings.Contains(tr, bad) {
					t.Errorf("the transcript has %q after Ctrl-C:\n%s", bad, tr)
				}
			}
		})

		t.Run("rbt's own status comes back", func(t *testing.T) {
			_, s, _ := session(t, "MW_FAKE_RBT_PROMPT=auth", "MW_FAKE_RC=7")
			mark := len(s.Transcript())
			r := s.RunKeys("rbt post", Key{WaitFor: "Username: ", Send: "dev\n"})
			if r.RC != 7 {
				t.Fatalf("rbt post rc = %d, want rbt's 7\ntranscript:\n%s", r.RC, s.Transcript())
			}
			if tr := s.Transcript()[mark:]; strings.Contains(tr, "save review request") {
				t.Errorf("a failed post opened the form:\n%s", tr)
			}
		})

		t.Run("a pipe keeps the pipe and still offers the post", func(t *testing.T) {
			h, s, stdoutLog := session(t, "MW_FAKE_RBT_RR=4568")
			mark := len(s.Transcript())
			r := s.RunKeys(fullScreenCmd(sh, "rbt post | cat"), Key{WaitFor: "p72-fix-login", Send: "\x1b"})
			if r.RC != 0 {
				t.Fatalf("rbt post | cat rc = %d, want 0\ntranscript:\n%s", r.RC, s.Transcript())
			}
			if got := readLog(stdoutLog); got != "stdout-not-tty\n" {
				t.Errorf("rbt's stdout log = %q, want stdout-not-tty (a pipe is not a terminal)", got)
			}
			tr := s.Transcript()[mark:]
			for _, want := range []string{"Review request #4568 posted.", "save review request #4568 (https://rb.test)"} {
				if !strings.Contains(tr, want) {
					t.Errorf("transcript lacks %q\ntranscript:\n%s", want, tr)
				}
			}
			if strings.Contains(tr, "saved review request") {
				t.Errorf("Esc saved something:\n%s", tr)
			}
			if rec := reviewRecords(h); rec != "" {
				t.Errorf("rbt.reviews.yaml exists after Esc:\n%s", rec)
			}
		})

		t.Run("a stderr that goes to a file stays rbt's own", func(t *testing.T) {
			h, s, stdoutLog := session(t, "MW_FAKE_RBT_PROMPT=auth")
			redirect := `2>"$HOME/err.txt"`
			if sh == Fish {
				redirect = "2>$HOME/err.txt"
			}
			mark := len(s.Transcript())
			r := s.RunKeys("rbt post "+redirect, Key{WaitFor: "Enter authorization information", Send: "dev\n"})
			if r.RC != 0 {
				t.Fatalf("rbt post rc = %d, want 0\ntranscript:\n%s", r.RC, s.Transcript())
			}
			errText, _ := os.ReadFile(h.Path("err.txt"))
			if !strings.Contains(string(errText), "Username: ") {
				t.Errorf("err.txt = %q, want rbt's prompt in it", errText)
			}
			if tr := s.Transcript()[mark:]; strings.Contains(tr, "Username: ") {
				t.Errorf("rbt's stderr reached the terminal although it was redirected:\n%s", tr)
			}
			if got := readLog(stdoutLog); !strings.HasPrefix(got, "stdout-is-tty ") {
				t.Errorf("rbt's stdout log = %q, want stdout-is-tty (stdout is still the terminal)", got)
			}
		})

		t.Run("rbt sees the window size and a resize reaches it", func(t *testing.T) {
			_, s, stdoutLog := session(t, "MW_FAKE_RBT_SLEEP=3")
			var wg sync.WaitGroup
			wg.Add(1)
			go func() {
				defer wg.Done()
				deadline := time.Now().Add(10 * time.Second)
				for !strings.Contains(readLog(stdoutLog), "\n") {
					if time.Now().After(deadline) {
						t.Errorf("rbt never wrote its first stdout log line")
						return
					}
					time.Sleep(20 * time.Millisecond)
				}
				setSessionSize(t, s, 30, 100)
			}()
			r := s.Run("rbt post")
			wg.Wait()
			if r.RC != 0 {
				t.Fatalf("rbt post rc = %d\ntranscript:\n%s", r.RC, s.Transcript())
			}
			if got, want := readLog(stdoutLog), "stdout-is-tty 40 200\nstdout-is-tty 30 100\n"; got != want {
				t.Errorf("rbt's stdout log = %q, want %q", got, want)
			}
		})
	})
}
