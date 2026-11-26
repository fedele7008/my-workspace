package table

import (
	"strings"
	"testing"

	"charm.land/lipgloss/v2"
)

// col is the display column where cell starts on line.
func col(t *testing.T, line, cell string) int {
	t.Helper()
	i := strings.Index(line, cell)
	if i < 0 {
		t.Fatalf("%q not in %q", cell, line)
	}
	return lipgloss.Width(line[:i])
}

func TestTableWrite(t *testing.T) {
	t.Run("the repo add-on's format", func(t *testing.T) {
		var b strings.Builder
		Write(&b, []string{"alias", "path"}, [][]string{{"ab", "/x"}, {"cde", "/y"}}, []string{"✗", ""})
		want := "   alias  path\n" +
			"✗  ab     /x\n" +
			"   cde    /y\n"
		if b.String() != want {
			t.Errorf("got\n%q\nwant\n%q", b.String(), want)
		}
	})
	t.Run("wide characters pad by display width", func(t *testing.T) {
		var b strings.Builder
		Write(&b, []string{"name", "ref"}, [][]string{{"日本", "main"}, {"ab", "dev"}}, nil)
		lines := strings.Split(strings.TrimRight(b.String(), "\n"), "\n")
		if len(lines) != 3 {
			t.Fatalf("got %q", lines)
		}
		want := col(t, lines[0], "ref")
		if got := col(t, lines[1], "main"); got != want {
			t.Errorf("wide row: second column at %d, header's at %d\n%s", got, want, b.String())
		}
		if got := col(t, lines[2], "dev"); got != want {
			t.Errorf("narrow row: second column at %d, header's at %d\n%s", got, want, b.String())
		}
	})
	t.Run("an escape byte is removed", func(t *testing.T) {
		var b strings.Builder
		Write(&b, []string{"name"}, [][]string{{"a\x1b]0;PWNED\x07b"}}, []string{"\x1b[31m"})
		if b.Len() == 0 || strings.ContainsAny(b.String(), "\x1b\x07") {
			t.Errorf("got %q", b.String())
		}
	})
}

func TestTableWriteBare(t *testing.T) {
	t.Run("no gutter", func(t *testing.T) {
		var b strings.Builder
		WriteBare(&b, []string{"alias", "id", "server"}, [][]string{
			{"p72-fix", "#4567", "https://rb.test"},
			{"p7", "#1", ""},
		})
		want := "alias    id     server\n" +
			"p72-fix  #4567  https://rb.test\n" +
			"p7       #1\n"
		if b.String() != want {
			t.Errorf("got\n%q\nwant\n%q", b.String(), want)
		}
	})
	t.Run("a short row pads with empty cells", func(t *testing.T) {
		var b strings.Builder
		WriteBare(&b, []string{"bug", "requests", "title"}, [][]string{{"JIRA-1"}, {"JIRA-22", "3", "t"}})
		want := "bug      requests  title\n" +
			"JIRA-1\n" +
			"JIRA-22  3         t\n"
		if b.String() != want {
			t.Errorf("got\n%q\nwant\n%q", b.String(), want)
		}
	})
	t.Run("wide characters pad by display width", func(t *testing.T) {
		var b strings.Builder
		WriteBare(&b, []string{"name", "ref"}, [][]string{{"日本", "main"}, {"ab", "dev"}})
		lines := strings.Split(strings.TrimRight(b.String(), "\n"), "\n")
		if len(lines) != 3 || !strings.HasPrefix(lines[0], "name") {
			t.Fatalf("got %q", lines)
		}
		want := col(t, lines[0], "ref")
		if got := col(t, lines[1], "main"); got != want {
			t.Errorf("wide row: second column at %d, header's at %d\n%s", got, want, b.String())
		}
	})
	t.Run("an escape byte is removed", func(t *testing.T) {
		var b strings.Builder
		WriteBare(&b, []string{"n\x1b[2Jame"}, [][]string{{"a\x1b]0;PWNED\x07b"}})
		if b.Len() == 0 || strings.ContainsAny(b.String(), "\x1b\x07") {
			t.Errorf("got %q", b.String())
		}
	})
}
