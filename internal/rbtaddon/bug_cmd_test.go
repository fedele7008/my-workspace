package rbtaddon

import (
	"strings"
	"testing"
)

// TestBugLinks: bug show and bug ls print the tracker link only when a template
// applies; with none they print exactly what Phase 4 printed.
func TestBugLinks(t *testing.T) {
	seed := func(t *testing.T, e *recEnv) {
		t.Helper()
		e.must(t, "bug", "add", "JIRA-1", "--title", "login is slow")
		e.must(t, "bug", "add", "JIRA-22")
		e.must(t, "alias", "add", "4567", "p72-fix", "--bug", "JIRA-1")
	}

	t.Run("no template: Phase 4 output, nothing on stderr", func(t *testing.T) {
		e := newRecEnv(t)
		seed(t, e)
		e.must(t, "bug", "ls")
		if want := "JIRA-1   1 request  login is slow\nJIRA-22  0 requests\n"; e.out.String() != want || e.errb.Len() != 0 {
			t.Errorf("bug ls = %q (stderr %q), want %q", e.out, e.errb, want)
		}
		e.must(t, "bug", "show", "JIRA-1")
		if want := "p72-fix  #4567  https://rb.example.com  JIRA-1\n"; e.out.String() != want || e.errb.Len() != 0 {
			t.Errorf("bug show = %q (stderr %q), want %q", e.out, e.errb, want)
		}
		e.must(t, "bug", "show", "JIRA-22")
		if want := "no review requests under bug JIRA-22\n"; e.out.String() != want {
			t.Errorf("bug show of an empty bug = %q, want %q", e.out, want)
		}
	})

	t.Run("with a template: show ends with the link, ls lines end with it", func(t *testing.T) {
		e := newRecEnv(t)
		seed(t, e)
		e.must(t, "profile", "edit", "work", "--bug-url", jiraTmpl)
		e.must(t, "bug", "show", "JIRA-1")
		lines := strings.Split(strings.TrimRight(e.out.String(), "\n"), "\n")
		if got, want := lines[len(lines)-1], "link: https://jira.example/browse/JIRA-1"; got != want {
			t.Errorf("last line of bug show = %q, want %q (full %q)", got, want, e.out)
		}
		e.must(t, "bug", "show", "JIRA-22")
		if want := "no review requests under bug JIRA-22\nlink: https://jira.example/browse/JIRA-22\n"; e.out.String() != want {
			t.Errorf("empty bug show = %q, want %q", e.out, want)
		}
		e.must(t, "bug", "ls")
		want := "JIRA-1   1 request  login is slow  https://jira.example/browse/JIRA-1\nJIRA-22  0 requests  https://jira.example/browse/JIRA-22\n"
		if e.out.String() != want {
			t.Errorf("bug ls = %q, want %q", e.out, want)
		}
		if e.errb.Len() != 0 {
			t.Errorf("stderr = %q, want empty", e.errb)
		}
	})

	t.Run("a bug whose stored profile has no template keeps its old line", func(t *testing.T) {
		e := newRecEnv(t)
		e.must(t, "profile", "add", "plain", "--server", "https://rb2.example.com")
		e.must(t, "profile", "edit", "work", "--bug-url", jiraTmpl)
		if err := e.store.AddBug(Bug{ID: "N-1", Profile: "plain"}); err != nil {
			t.Fatal(err)
		}
		if err := e.store.AddBug(Bug{ID: "N-2"}); err != nil {
			t.Fatal(err)
		}
		e.must(t, "bug", "ls")
		if want := "N-1  0 requests\nN-2  0 requests  https://jira.example/browse/N-2\n"; e.out.String() != want {
			t.Errorf("bug ls = %q, want %q (N-1 keeps its old line, N-2 uses the active profile)", e.out, want)
		}
		e.must(t, "bug", "show", "N-1")
		if want := "no review requests under bug N-1\n"; e.out.String() != want {
			t.Errorf("bug show N-1 = %q, want %q", e.out, want)
		}
	})
}
