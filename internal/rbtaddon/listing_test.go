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

	t.Run("profile_ls", func(t *testing.T) {
		e := newCmdEnv(t, "review", nil)
		if rc := runProfile(e.a, []string{"ls"}); rc != 0 || e.out.String() != "no rbt profiles\n" {
			t.Errorf("profile ls with none: rc = %d, stdout = %q, want exactly no rbt profiles", rc, e.out)
		}
		e = newCmdEnv(t, "review", nil, Profile{Name: "work", Server: "https://rb.test"}, Profile{Name: "other"})
		if rc := runProfile(e.a, []string{"ls"}); rc != 0 {
			t.Fatalf("profile ls: rc = %d, stderr %q", rc, e.errb)
		}
		want := "profile  server           default\n" +
			"work     https://rb.test  yes\n" +
			"other    -\n"
		if e.out.String() != want {
			t.Errorf("profile ls = %q, want %q", e.out, want)
		}
	})

	t.Run("link_ls", func(t *testing.T) {
		newLinkEnv := func(t *testing.T, links ...Link) *cmdEnv {
			t.Helper()
			e := newCmdEnv(t, "review", nil, named("work"), named("other"), named("ls"))
			for _, l := range links {
				if _, err := e.store.AddLink(l.Repo, l.Profile); err != nil {
					t.Fatal(err)
				}
			}
			e.a.Ctx.Core = queryCore(t, listTwoRepos, 0, resolveHome, 0)
			return e
		}
		link := func(e *cmdEnv, args ...string) int {
			e.out.Reset()
			e.errb.Reset()
			return runLink(e.a, args)
		}

		e := newLinkEnv(t)
		if rc := link(e, "ls"); rc != 0 || e.out.String() != "no rbt profile links\n" {
			t.Errorf("link ls with none: rc = %d, stdout = %q, want exactly no rbt profile links", rc, e.out)
		}

		e = newLinkEnv(t, Link{"p72", "work"}, Link{"p7*", "other"}, Link{"gone", "work"})
		if rc := link(e, "ls"); rc != 0 {
			t.Fatalf("link ls: rc = %d, stderr %q", rc, e.errb)
		}
		want := "repo  profile  note\n" +
			"p72   work\n" +
			"p7*   other    glob\n" +
			"gone  work     dangling: no repo gone\n"
		if e.out.String() != want {
			t.Errorf("link ls = %q, want %q", e.out, want)
		}
		if e.errb.Len() != 0 {
			t.Errorf("stderr = %q, want empty", e.errb)
		}
		// link with no arguments picks (Plan 13); without a terminal it lists
		// nothing and names link ls
		if rc := link(e); rc != 75 || e.out.Len() != 0 || !strings.Contains(e.errb.String(), "list the links with review link ls") {
			t.Errorf("link alone: rc = %d, stdout = %q, stderr = %q, want 75 and the hint", rc, e.out, e.errb)
		}

		e = newLinkEnv(t, Link{"p72", "work"}, Link{"notes", "other"})
		link(e, "ls")
		if want := "repo   profile\np72    work\nnotes  other\n"; e.out.String() != want {
			t.Errorf("link ls without a note = %q, want %q", e.out, want)
		}

		// the notes about the repo list are unchanged
		e = newLinkEnv(t, Link{"gone", "work"})
		e.a.Ctx.Core = ""
		link(e, "ls")
		if want := "repo  profile\ngone  work\n"; e.out.String() != want {
			t.Errorf("link ls without the repo add-on = %q, want %q", e.out, want)
		}
		if want := "note: links not checked against the registered repos: " + noteRepoOff + "\n"; e.errb.String() != want {
			t.Errorf("stderr = %q, want %q", e.errb, want)
		}
		e.a.Ctx.Core = queryCore(t, `{"profiles":[],"truncated":true}`, 0, resolveHome, 0)
		link(e, "ls")
		if want := "note: the repo list was cut short, so dangling links are not marked\n"; e.errb.String() != want {
			t.Errorf("stderr = %q, want %q", e.errb, want)
		}

		// ls takes nothing more; a profile named ls is linked with link <repo> ls
		e = newLinkEnv(t)
		if rc := link(e, "ls", "extra"); rc != 2 || e.out.Len() != 0 {
			t.Errorf("link ls extra: rc = %d, stdout = %q, want 2 and nothing", rc, e.out)
		}
		if !strings.Contains(e.errb.String(), "usage: ") {
			t.Errorf("link ls extra: stderr = %q, want the usage", e.errb)
		}
		if rc := link(e, "p72", "ls"); rc != 0 || !strings.Contains(e.errb.String(), "linked p72 -> ls") {
			t.Errorf("link p72 ls: rc = %d, stderr = %q, want the link to profile ls", rc, e.errb)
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
