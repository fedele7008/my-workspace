package rbtaddon

import (
	"fmt"
	"slices"
	"strings"
	"testing"
)

func TestCompileBugPatterns(t *testing.T) {
	plain := func(n int) []BugPattern {
		ps := make([]BugPattern, n)
		for i := range ps {
			ps[i] = BugPattern{Match: fmt.Sprintf(`B%d-([0-9]+)`, i)}
		}
		return ps
	}
	t.Run("sixteen_entries", func(t *testing.T) {
		ms, err := compileBugPatterns(plain(maxBugPatterns))
		if err != nil || len(ms) != maxBugPatterns {
			t.Fatalf("16 entries: %d matchers, err %v; want 16 and nil", len(ms), err)
		}
		for i, m := range ms {
			if m.re == nil || m.builtin {
				t.Errorf("matcher %d = %+v, want a compiled profile matcher", i, m)
			}
		}
	})
	t.Run("seventeen_entries", func(t *testing.T) {
		if _, err := compileBugPatterns(plain(maxBugPatterns + 1)); err == nil || !strings.Contains(err.Error(), "16") {
			t.Fatalf("17 entries: err = %v, want a refusal naming the cap", err)
		}
	})
	refused := []struct {
		name  string
		ps    []BugPattern
		entry int
		want  string
	}{
		{"long_match", []BugPattern{{Match: `ok-([0-9]+)`}, {Match: strings.Repeat("a", maxBugPattern+1)}}, 2, "256"},
		{"bad_regex", []BugPattern{{Match: `(`}}, 1, "missing closing )"},
		{"template_group_missing", []BugPattern{{Match: `x`}, {Match: `y`}, {Match: `A-([0-9]+)`, ID: `{2}`}}, 3, "{2}"},
		{"empty_match", []BugPattern{{Match: ""}}, 1, "empty"},
	}
	for _, c := range refused {
		t.Run(c.name, func(t *testing.T) {
			_, err := compileBugPatterns(c.ps)
			if err == nil {
				t.Fatalf("err = nil, want a refusal")
			}
			if !isRefusal(err) || !strings.Contains(err.Error(), fmt.Sprintf("bug pattern %d", c.entry)) || !strings.Contains(err.Error(), c.want) {
				t.Errorf("err = %v, want a refusal naming bug pattern %d and %q", err, c.entry, c.want)
			}
		})
	}
	t.Run("whole_match_and_first_group", func(t *testing.T) {
		ms, err := compileBugPatterns([]BugPattern{{Match: `A-[0-9]+`, ID: `{0}`}, {Match: `A-([0-9]+)`, ID: `X{1}`}})
		if err != nil || len(ms) != 2 {
			t.Fatalf("{0} and {1}: %d matchers, err %v; want 2 and nil", len(ms), err)
		}
	})
	t.Run("empty_list", func(t *testing.T) {
		if ms, err := compileBugPatterns(nil); err != nil || len(ms) != 0 {
			t.Fatalf("nil list: %v, %v; want no matchers and nil", ms, err)
		}
	})
}

func TestExtractBugIDs(t *testing.T) {
	one := func(t *testing.T, p BugPattern) bugMatcher {
		t.Helper()
		ms, err := compileBugPatterns([]BugPattern{p})
		if err != nil || len(ms) != 1 {
			t.Fatalf("compile %+v: %v", p, err)
		}
		return ms[0]
	}
	cases := []struct {
		name     string
		m        func(t *testing.T) bugMatcher
		text     string
		onBranch bool
		want     []string
	}{
		{"plain_first_group", func(t *testing.T) bugMatcher { return one(t, BugPattern{Match: `[Bb]ug[ _-]?([0-9]+)`}) }, "Bug 123456", false, []string{"123456"}},
		{"plain_all_matches", func(t *testing.T) bugMatcher { return one(t, BugPattern{Match: `[Bb]ug[ _-]?([0-9]+)`}) }, "bug_42 and bug-43", false, []string{"42", "43"}},
		{"plain_no_group_whole_match", func(t *testing.T) bugMatcher { return one(t, BugPattern{Match: `T-[0-9]+`}) }, "see T-5", false, []string{"T-5"}},
		{"template", func(t *testing.T) bugMatcher { return one(t, BugPattern{Match: `(JIRA)-?([0-9]+)`, ID: `{1}-{2}`}) }, "JIRA15 JIRA-16", false, []string{"JIRA-15", "JIRA-16"}},
		{"template_other_braces_literal", func(t *testing.T) bugMatcher { return one(t, BugPattern{Match: `A-([0-9]+)`, ID: `x{1}y{z}`}) }, "A-7", false, []string{"x7y{z}"}},
		{"template_whole_match", func(t *testing.T) bugMatcher { return one(t, BugPattern{Match: `A-[0-9]+`, ID: `{0}`}) }, "A-8", false, []string{"A-8"}},
		{"drop_leading_dash", func(t *testing.T) bugMatcher { return one(t, BugPattern{Match: `(-[0-9]+)`}) }, "-1", false, nil},
		{"drop_space", func(t *testing.T) bugMatcher { return one(t, BugPattern{Match: `(a b)`}) }, "a b", false, nil},
		{"drop_comma", func(t *testing.T) bugMatcher { return one(t, BugPattern{Match: `(a,b)`}) }, "a,b", false, nil},
		{"drop_kind_prefix", func(t *testing.T) bugMatcher { return one(t, BugPattern{Match: `(bug:[0-9]+)`}) }, "bug:7", false, nil},
		{"drop_too_long", func(t *testing.T) bugMatcher { return one(t, BugPattern{Match: `(x+)`}) }, strings.Repeat("x", maxBugID+1), false, nil},
		{"keep_64_runes", func(t *testing.T) bugMatcher { return one(t, BugPattern{Match: `(x+)`}) }, strings.Repeat("x", maxBugID), false, []string{strings.Repeat("x", maxBugID)}},
		{"builtin_commit_ignore_list", func(*testing.T) bugMatcher { return builtinBugMatcher() }, "fix JIRA-12, UTF-8 and SHA-256, see ISO-8601 and RFC-2616", false, []string{"JIRA-12"}},
		{"builtin_commit_more_ignored", func(*testing.T) bugMatcher { return builtinBugMatcher() }, "MD-5 CRC-32 PEP-8 CVE-2024-1234 X86-64 ABC-1", false, []string{"ABC-1"}},
		{"builtin_branch_case_insensitive", func(*testing.T) bugMatcher { return builtinBugMatcher() }, "jira-123-fix", true, []string{"JIRA-123"}},
		{"builtin_branch_ignore_list", func(*testing.T) bugMatcher { return builtinBugMatcher() }, "utf-8-cleanup", true, nil},
		{"builtin_commit_upper_only", func(*testing.T) bugMatcher { return builtinBugMatcher() }, "jira-123", false, nil},
		{"builtin_word_boundary", func(*testing.T) bugMatcher { return builtinBugMatcher() }, "XJIRA-12Y", false, nil},
		{"builtin_two_ids", func(*testing.T) bugMatcher { return builtinBugMatcher() }, "PROJ-1 and OPS-22.", false, []string{"PROJ-1", "OPS-22"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := c.m(t).extract(c.text, c.onBranch); !slices.Equal(got, c.want) {
				t.Errorf("extract(%q, onBranch=%v) = %q, want %q", c.text, c.onBranch, got, c.want)
			}
		})
	}
}

func TestNewBugIDPrefix(t *testing.T) {
	for _, id := range []string{"alias:x", "bug:X", "bug:"} {
		err := newBugID(id)
		if err == nil || !isRefusal(err) || !strings.Contains(err.Error(), `must not start with "alias:" or "bug:"`) {
			t.Errorf("newBugID(%q) = %v, want the kind-prefix refusal", id, err)
		}
		if err := validBugID(id); err != nil {
			t.Errorf("validBugID(%q) = %v, want nil (old records must keep loading)", id, err)
		}
	}
	for _, id := range []string{"JIRA:1", "Bug:X", "bugX", "Alias:x", "x-bug:1"} {
		if err := newBugID(id); err != nil {
			t.Errorf("newBugID(%q) = %v, want nil", id, err)
		}
	}
}
