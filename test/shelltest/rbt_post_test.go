package shelltest

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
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
