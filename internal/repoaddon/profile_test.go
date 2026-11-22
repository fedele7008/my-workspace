package repoaddon

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"charm.land/lipgloss/v2"
)

// TestAliasRules (D-02): reserved subcommand names, path-like or flag-like words
// and anything outside the charset are rejected with the alias in the message;
// ordinary aliases pass.
func TestAliasRules(t *testing.T) {
	bad := append([]string{}, ReservedAliases...)
	bad = append(bad, "a/b", "-x", ".x", "a b", "", strings.Repeat("a", 65), "+x", "café", "a\nb", "a'b")
	for _, a := range bad {
		err := ValidateAlias(a)
		if err == nil {
			t.Errorf("ValidateAlias(%q) accepted", a)
			continue
		}
		if !strings.Contains(err.Error(), fmt.Sprintf("%q", a)) {
			t.Errorf("ValidateAlias(%q) error %q does not name the alias", a, err)
		}
	}
	for _, a := range []string{"p72", "prod_7.2", "P72+x", "_x", "a", strings.Repeat("a", 64), "7.10", "a-b"} {
		if err := ValidateAlias(a); err != nil {
			t.Errorf("ValidateAlias(%q) = %v, want ok", a, err)
		}
	}
}

// TestReservedAliasesListed: every name a subcommand answers to is reserved, so a
// newly registered subcommand cannot be added without reserving its word. The
// only reserved words that are not subcommands are help (handled by run) and
// path (reserved although no `repo path` subcommand exists); anything else is a
// stale entry.
func TestReservedAliasesListed(t *testing.T) {
	names := map[string]bool{}
	for _, sc := range subcommands {
		for _, n := range sc.names {
			names[n] = true
			if !slices.Contains(ReservedAliases, n) {
				t.Errorf("subcommand name %q is not in ReservedAliases", n)
			}
		}
	}
	notSubcommands := map[string]bool{"help": true, "path": true}
	for _, r := range ReservedAliases {
		if !names[r] && !notSubcommands[r] {
			t.Errorf("ReservedAliases has %q, which is neither a subcommand nor a known extra word", r)
		}
	}
	for _, sc := range []string{"help", "path"} {
		if !slices.Contains(ReservedAliases, sc) {
			t.Errorf("%q must stay reserved", sc)
		}
	}
}

func TestValidateDir(t *testing.T) {
	for _, d := range []string{"", ".", "..", "a/b", "/abs", "a\x00b"} {
		if err := ValidateDir(d); err == nil {
			t.Errorf("ValidateDir(%q) accepted", d)
		}
	}
	for _, d := range []string{"prod-7.2", "prodé", "Prod", ".hidden", "a b"} {
		if err := ValidateDir(d); err != nil {
			t.Errorf("ValidateDir(%q) = %v", d, err)
		}
	}
}

func TestValidateRefType(t *testing.T) {
	for _, r := range RefTypes {
		if err := ValidateRefType(r); err != nil {
			t.Errorf("ValidateRefType(%q) = %v", r, err)
		}
	}
	for _, r := range []string{"", "Branch", "head"} {
		if err := ValidateRefType(r); err == nil {
			t.Errorf("ValidateRefType(%q) accepted", r)
		}
	}
}

func TestHomeCollapseExpand(t *testing.T) {
	cases := []struct{ path, home, collapsed string }{
		{"/home/u/work", "/home/u", "~/work"},
		{"/home/u", "/home/u", "~"},
		{"/home/u2/work", "/home/u", "/home/u2/work"}, // not a path-prefix match
		{"/srv/work", "/home/u", "/srv/work"},
		{"/home/u/work", "", "/home/u/work"},
	}
	for _, c := range cases {
		if got := CollapseHome(c.path, c.home); got != c.collapsed {
			t.Errorf("CollapseHome(%q, %q) = %q, want %q", c.path, c.home, got, c.collapsed)
		}
	}
	if got := ExpandHome("~/work", "/home/u"); got != "/home/u/work" {
		t.Errorf("ExpandHome = %q", got)
	}
	if got := ExpandHome("~", "/home/u"); got != "/home/u" {
		t.Errorf("ExpandHome(~) = %q", got)
	}
	if got := ExpandHome("~other/x", "/home/u"); got != "~other/x" {
		t.Errorf("ExpandHome(~other/x) = %q, want unchanged", got)
	}
}

// IN-03: WriteTable aligns by display width like the core's plain listing, so a
// double-width character does not push the columns after it out of line.
func TestWriteTableDisplayWidth(t *testing.T) {
	var b strings.Builder
	WriteTable(&b, []string{"name", "ref"}, [][]string{{"日本", "main"}, {"ab", "dev"}}, nil)
	lines := strings.Split(strings.TrimRight(b.String(), "\n"), "\n")
	if len(lines) != 3 {
		t.Fatalf("got %q", lines)
	}
	col := func(line, cell string) int {
		return lipgloss.Width(line[:strings.Index(line, cell)])
	}
	want := col(lines[0], "ref")
	if got := col(lines[1], "main"); got != want {
		t.Errorf("wide row: second column at display column %d, header's at %d\n%s", got, want, b.String())
	}
	if got := col(lines[2], "dev"); got != want {
		t.Errorf("narrow row: second column at display column %d, header's at %d\n%s", got, want, b.String())
	}
}
