package rbtaddon

import (
	"bytes"
	"strings"
	"testing"

	"charm.land/lipgloss/v2"
)

// TestListingHeaders: the request and bug listings name their columns and line
// up by display width; their empty-case messages are unchanged (D-01).
func TestListingHeaders(t *testing.T) {
	t.Run("alias_ls", func(t *testing.T) {
		e := newRecEnv(t)
		e.must(t, "alias", "ls")
		if want := "no review request aliases\n"; e.out.String() != want {
			t.Errorf("alias ls with none = %q, want %q", e.out, want)
		}
		e.must(t, "alias", "add", "4567", "p72-fix", "--bug", "JIRA-1", "--bug", "JIRA-2")
		e.must(t, "alias", "add", "4568", "p73-ui")
		e.must(t, "alias", "ls")
		want := "alias    id     server                  bugs\n" +
			"p72-fix  #4567  https://rb.example.com  JIRA-1, JIRA-2\n" +
			"p73-ui   #4568  https://rb.example.com  unfiled\n"
		if e.out.String() != want {
			t.Errorf("alias ls = %q, want %q", e.out, want)
		}
	})

	t.Run("alias_ls_display_width", func(t *testing.T) {
		var b bytes.Buffer
		writeRequests(&b, []Request{
			{Alias: "日本", ID: 7, Server: "https://rb.test", Bugs: []string{"B-1"}},
			{Alias: "a", ID: 12345, Server: "https://rb.test"},
		})
		lines := strings.Split(strings.TrimRight(b.String(), "\n"), "\n")
		if len(lines) != 3 || !strings.HasPrefix(lines[0], "alias") {
			t.Fatalf("got %q", lines)
		}
		at := func(line, cell string) int {
			i := strings.Index(line, cell)
			if i < 0 {
				t.Fatalf("%q not in %q", cell, line)
			}
			return lipgloss.Width(line[:i])
		}
		for _, c := range []struct{ head, wide, narrow string }{{"id", "#7", "#12345"}, {"server", "https://", "https://"}, {"bugs", "B-1", "unfiled"}} {
			want := at(lines[0], c.head)
			if got := at(lines[1], c.wide); got != want {
				t.Errorf("wide row: %s at display column %d, header at %d\n%s", c.head, got, want, b.String())
			}
			if got := at(lines[2], c.narrow); got != want {
				t.Errorf("narrow row: %s at display column %d, header at %d\n%s", c.head, got, want, b.String())
			}
		}
	})

	t.Run("bug_show", func(t *testing.T) {
		e := newRecEnv(t)
		e.must(t, "bug", "add", "JIRA-1", "--title", "fix the login crash")
		e.must(t, "bug", "add", "JIRA-5")
		e.must(t, "alias", "add", "4567", "p72-fix", "--bug", "JIRA-1")
		e.must(t, "alias", "add", "4568", "p73-ui", "--bug", "JIRA-1")
		e.must(t, "bug", "show", "JIRA-1")
		want := "alias    id     server                  bugs\n" +
			"p72-fix  #4567  https://rb.example.com  JIRA-1\n" +
			"p73-ui   #4568  https://rb.example.com  JIRA-1\n"
		if e.out.String() != want {
			t.Errorf("bug show = %q, want %q", e.out, want)
		}
		e.must(t, "bug", "show", "JIRA-5")
		if want := "no review requests under bug JIRA-5\n"; e.out.String() != want {
			t.Errorf("bug show of an empty bug = %q, want %q", e.out, want)
		}
		e.must(t, "profile", "edit", "work", "--bug-url", jiraTmpl)
		e.must(t, "bug", "show", "JIRA-1")
		if want := want + "link: https://jira.example/browse/JIRA-1\n"; e.out.String() != want {
			t.Errorf("bug show with a template = %q, want %q", e.out, want)
		}
	})

	t.Run("bug_ls", func(t *testing.T) {
		e := newRecEnv(t)
		e.must(t, "bug", "ls")
		if want := "no bugs\n"; e.out.String() != want {
			t.Errorf("bug ls with none = %q, want %q", e.out, want)
		}
		e.must(t, "bug", "add", "JIRA-1", "--title", "fix the login crash")
		e.must(t, "bug", "add", "バグ-22")
		e.must(t, "alias", "add", "4567", "p72-fix", "--bug", "JIRA-1")
		e.must(t, "alias", "add", "4568", "p73-ui", "--bug", "JIRA-1")
		e.must(t, "bug", "ls")
		want := "bug      requests  title\n" +
			"JIRA-1   2         fix the login crash\n" +
			"バグ-22  0\n"
		if e.out.String() != want {
			t.Errorf("bug ls = %q, want %q", e.out, want)
		}
		e.must(t, "profile", "edit", "work", "--bug-url", jiraTmpl)
		e.must(t, "bug", "ls")
		want = "bug      requests  title                link\n" +
			"JIRA-1   2         fix the login crash  https://jira.example/browse/JIRA-1\n" +
			"バグ-22  0                              https://jira.example/browse/%E3%83%90%E3%82%B0-22\n"
		if e.out.String() != want {
			t.Errorf("bug ls with a template = %q, want %q", e.out, want)
		}
		if e.errb.Len() != 0 {
			t.Errorf("stderr = %q, want empty", e.errb)
		}
	})
}
