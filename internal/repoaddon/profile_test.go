package repoaddon

import (
	"fmt"
	"strings"
	"testing"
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

func TestReservedAliasesListed(t *testing.T) {
	want := "clone add register scan ls list edit rm remove path help"
	if got := strings.Join(ReservedAliases, " "); got != want {
		t.Errorf("ReservedAliases = %q, want %q", got, want)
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
