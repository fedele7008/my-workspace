package rbtaddon

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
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
		// A-WR-02: "_" is a word character for \b, so underscore-separated names
		// matched nothing; the boundary is any character that is not a letter or digit.
		{"builtin_branch_underscore_after", func(*testing.T) bugMatcher { return builtinBugMatcher() }, "JIRA-123_fix_login", true, []string{"JIRA-123"}},
		{"builtin_branch_underscore_before", func(*testing.T) bugMatcher { return builtinBugMatcher() }, "john_JIRA-123", true, []string{"JIRA-123"}},
		{"builtin_branch_underscore_lower", func(*testing.T) bugMatcher { return builtinBugMatcher() }, "john_jira-123_fix", true, []string{"JIRA-123"}},
		{"builtin_commit_underscore", func(*testing.T) bugMatcher { return builtinBugMatcher() }, "see JIRA-12_followup", false, []string{"JIRA-12"}},
		{"builtin_adjacent_share_delimiter", func(*testing.T) bugMatcher { return builtinBugMatcher() }, "JIRA-1_JIRA-2", false, []string{"JIRA-1", "JIRA-2"}},
		// A-WR-03: the case-insensitive branch match would pre-tick common branch
		// words and version prefixes as bug IDs.
		{"builtin_branch_words_ignored", func(*testing.T) bugMatcher { return builtinBugMatcher() },
			"release-2026 hotfix-12-crash fix-1234 bugfix-9 feature-7 feat-3 chore-1 wip-2", true, nil},
		{"builtin_branch_versions_ignored", func(*testing.T) bugMatcher { return builtinBugMatcher() }, "py3-8-upgrade v2-3 V10-1 PY27-2", true, nil},
		{"builtin_branch_word_then_id", func(*testing.T) bugMatcher { return builtinBugMatcher() }, "feature/jira-12-fix release-2026-OPS-5", true, []string{"JIRA-12", "OPS-5"}},
		{"builtin_commit_words_ignored", func(*testing.T) bugMatcher { return builtinBugMatcher() }, "RELEASE-2026 FIX-1 V2-3 ABC-1", false, []string{"ABC-1"}},
		{"builtin_version_like_needs_digits", func(*testing.T) bugMatcher { return builtinBugMatcher() }, "VX-1 PYX-2", false, []string{"VX-1", "PYX-2"}},
		{"builtin_letter_or_digit_is_no_boundary", func(*testing.T) bugMatcher { return builtinBugMatcher() }, "aJIRA-1 9JIRA-2 JIRA-3b JIRA-4_", false, []string{"JIRA-4"}},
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

// subjects lists the subjects of a scan's commits, in scan order.
func subjects(cs []commitText) []string {
	var out []string
	for _, c := range cs {
		out = append(out, c.Subject)
	}
	return out
}

func TestGitScan(t *testing.T) {
	// feature builds main <- bug-77-fix with two commits and checks it out.
	feature := func(t *testing.T) *gitRepo {
		r := newGitRepo(t)
		r.branch("bug-77-fix")
		r.commit("first change", "body one\n\nmore")
		r.commit("second change", "body two")
		r.chdir()
		return r
	}
	t.Run("no_upstream_falls_back_to_main", func(t *testing.T) {
		feature(t)
		s := scanGitForBugs("")
		if s.Branch != "bug-77-fix" || s.Base != "main" {
			t.Fatalf("scan = %+v, want branch bug-77-fix and base main", s)
		}
		if got := subjects(s.Commits); !slices.Equal(got, []string{"second change", "first change"}) {
			t.Fatalf("subjects = %q, want newest first", got)
		}
		if s.Commits[0].Body != "body two" || s.Commits[1].Body != "body one\n\nmore" || s.Commits[0].Short == "" {
			t.Errorf("commits = %+v, want the bodies and short hashes", s.Commits)
		}
	})
	t.Run("upstream_is_the_base", func(t *testing.T) {
		r := newGitRepo(t)
		r.branch("bug-77-fix")
		r.commit("pushed change", "")
		r.remoteTracking("bug-77-fix")
		r.commit("local change", "")
		r.chdir()
		s := scanGitForBugs("")
		if s.Base != "origin/bug-77-fix" || !slices.Equal(subjects(s.Commits), []string{"local change"}) {
			t.Fatalf("scan = %+v, want base origin/bug-77-fix and only the local change", s)
		}
	})
	// A-WR-01: after `git push -u`, the upstream is the branch's own remote copy, so
	// merge-base..HEAD is empty. The scan then falls back to the merge-base with the
	// remote default branch (origin/HEAD), and without one to a bounded log of HEAD.
	pushed := func(t *testing.T, commits int) *gitRepo {
		r := newGitRepo(t)
		r.branch("bug-77-fix")
		r.commit("first JIRA-1", "")
		for i := 2; i <= commits; i++ {
			r.commit(fmt.Sprintf("c%d", i), "")
		}
		r.remoteTracking("bug-77-fix")
		r.chdir()
		return r
	}
	t.Run("pushed_branch_falls_back_to_origin_HEAD", func(t *testing.T) {
		r := pushed(t, 2)
		r.git("update-ref", "refs/remotes/origin/main", "main")
		r.git("symbolic-ref", "refs/remotes/origin/HEAD", "refs/remotes/origin/main")
		s := scanGitForBugs("")
		if s.Base != "origin/HEAD" || !slices.Equal(subjects(s.Commits), []string{"c2", "first JIRA-1"}) {
			t.Fatalf("scan = %+v, want base origin/HEAD and the branch's two commits", s)
		}
	})
	t.Run("pushed_branch_without_origin_HEAD_reads_a_bounded_log", func(t *testing.T) {
		pushed(t, 2)
		s := scanGitForBugs("")
		if s.Base == "" || !slices.Equal(subjects(s.Commits), []string{"c2", "first JIRA-1", "initial"}) {
			t.Fatalf("scan = %+v, want a base and the last commits of HEAD", s)
		}
	})
	t.Run("pushed_branch_bounded_log_stops_at_50", func(t *testing.T) {
		pushed(t, 60)
		s := scanGitForBugs("")
		if len(s.Commits) != 50 || s.Commits[0].Subject != "c60" {
			t.Fatalf("got %d commits (%q...), want 50 from c60 down", len(s.Commits), subjects(s.Commits))
		}
	})
	t.Run("tracking_branch_first", func(t *testing.T) {
		r := newGitRepo(t)
		r.git("branch", "release")
		r.branch("bug-77-fix")
		r.commit("on release", "")
		r.remoteTracking("bug-77-fix")
		r.chdir()
		s := scanGitForBugs("release")
		if s.Base != "release" || !slices.Equal(subjects(s.Commits), []string{"on release"}) {
			t.Fatalf("scan = %+v, want base release and one commit", s)
		}
	})
	t.Run("tracking_branch_option_refused", func(t *testing.T) {
		feature(t)
		var calls [][]string
		old := runGit
		t.Cleanup(func() { runGit = old })
		runGit = func(ctx context.Context, args ...string) ([]byte, error) {
			calls = append(calls, args)
			return old(ctx, args...)
		}
		s := scanGitForBugs("-x")
		for _, c := range calls {
			for _, a := range c {
				if strings.HasPrefix(a, "-x") {
					t.Errorf("git was given %q in %q", a, c)
				}
			}
		}
		if s.Base != "main" || len(s.Commits) != 2 {
			t.Fatalf("scan = %+v, want the next candidate (main) and two commits", s)
		}
	})
	t.Run("detached_head", func(t *testing.T) {
		r := feature(t)
		r.checkout(r.git("rev-parse", "HEAD"))
		s := scanGitForBugs("")
		if s.Branch != "" || s.Base != "main" || len(s.Commits) != 2 {
			t.Fatalf("scan = %+v, want no branch, base main and two commits", s)
		}
	})
	t.Run("no_base_reads_branch_only", func(t *testing.T) {
		r := newGitRepo(t)
		r.git("checkout", "-q", "--orphan", "lonely-JIRA-4")
		r.commit("alone JIRA-5", "")
		r.chdir()
		s := scanGitForBugs("")
		if s.Branch != "lonely-JIRA-4" || s.Base != "" || len(s.Commits) != 0 {
			t.Fatalf("scan = %+v, want the branch only, no base and no commits", s)
		}
	})
	t.Run("branch_only_runs_no_log", func(t *testing.T) {
		feature(t)
		var calls [][]string
		old := runGit
		t.Cleanup(func() { runGit = old })
		runGit = func(ctx context.Context, args ...string) ([]byte, error) {
			calls = append(calls, args)
			return old(ctx, args...)
		}
		s := scanGitBranch()
		if s.Branch != "bug-77-fix" || s.Base != "" || len(s.Commits) != 0 {
			t.Fatalf("scan = %+v, want the branch only", s)
		}
		for _, c := range calls {
			if c[0] != "symbolic-ref" {
				t.Errorf("git was run as %q, want only symbolic-ref", c)
			}
		}
	})
	t.Run("not_a_repository", func(t *testing.T) {
		isolateGit(t)
		t.Chdir(t.TempDir())
		if s := scanGitForBugs(""); s.Branch != "" || s.Base != "" || len(s.Commits) != 0 {
			t.Fatalf("scan = %+v, want nothing", s)
		}
		if got := lastCommitSubject(); got != "" {
			t.Errorf("lastCommitSubject = %q, want empty outside a repository", got)
		}
	})
	t.Run("at_most_50_commits", func(t *testing.T) {
		r := newGitRepo(t)
		r.branch("many")
		for i := 1; i <= 60; i++ {
			r.commit(fmt.Sprintf("c%d", i), "")
		}
		r.chdir()
		s := scanGitForBugs("")
		if len(s.Commits) != 50 || s.Commits[0].Subject != "c60" || s.Commits[49].Subject != "c11" {
			t.Fatalf("got %d commits (%q...), want 50 from c60 down to c11", len(s.Commits), subjects(s.Commits))
		}
	})
	t.Run("message_capped_at_4KiB", func(t *testing.T) {
		r := newGitRepo(t)
		r.branch("big")
		body := strings.Repeat("b", 10<<10)
		r.commit("big", body)
		r.chdir()
		s := scanGitForBugs("")
		if len(s.Commits) != 1 {
			t.Fatalf("commits = %d, want 1", len(s.Commits))
		}
		c := s.Commits[0]
		if n := len(c.Subject) + len(c.Body); n > 4<<10 || n < 4<<10-8 || !strings.HasPrefix(body, c.Body) {
			t.Errorf("subject+body = %d bytes, want the message cut to 4 KiB", n)
		}
	})
	t.Run("escape_raw_in_scan_sanitised_in_label", func(t *testing.T) {
		r := newGitRepo(t)
		r.branch("esc")
		r.commit("fix \x1b[31mred JIRA-5", "")
		r.chdir()
		s := scanGitForBugs("")
		if len(s.Commits) != 1 || !strings.Contains(s.Commits[0].Subject, "\x1b") {
			t.Fatalf("commits = %+v, want the raw subject with its ESC", s.Commits)
		}
		got := detectBugs(nil, s)
		if len(got) != 1 || got[0].ID != "JIRA-5" || strings.ContainsRune(got[0].Source, 0x1b) || !strings.Contains(got[0].Source, "red JIRA-5") {
			t.Fatalf("detected = %+v, want JIRA-5 with a sanitised label", got)
		}
	})
	t.Run("last_commit_subject", func(t *testing.T) {
		feature(t)
		if got := lastCommitSubject(); got != "second change" {
			t.Errorf("lastCommitSubject = %q, want %q", got, "second change")
		}
	})
	t.Run("stdout_capped_at_1MiB", func(t *testing.T) {
		r := newGitRepo(t)
		msg := filepath.Join(t.TempDir(), "msg")
		if err := os.WriteFile(msg, []byte("huge\n\n"+strings.Repeat("y", 3<<19)), 0o644); err != nil {
			t.Fatal(err)
		}
		r.git("commit", "-q", "--allow-empty", "-F", msg)
		r.chdir()
		out, err := runGit(context.Background(), "log", "-1", "--format=%B")
		if err != nil || len(out) != 1<<20 {
			t.Fatalf("runGit = %d bytes, err %v; want exactly 1 MiB kept", len(out), err)
		}
	})
}

func TestDetectBugs(t *testing.T) {
	t.Run("builtin_branch_then_commits", func(t *testing.T) {
		scan := gitScan{Branch: "JIRA-12-fix", Base: "main", Commits: []commitText{
			{Short: "aaa1111", Subject: "fix null deref", Body: "JIRA-15"},
			{Short: "bbb2222", Subject: "JIRA-12 again"},
		}}
		want := []detected{
			{ID: "JIRA-12", Source: "branch JIRA-12-fix", FromBranch: true},
			{ID: "JIRA-15", Source: "commit aaa1111: fix null deref"},
		}
		if got := detectBugs(nil, scan); !slices.Equal(got, want) {
			t.Fatalf("detectBugs = %+v, want %+v", got, want)
		}
	})
	t.Run("profile_pattern_replaces_builtin", func(t *testing.T) {
		scan := gitScan{Branch: "bug-123456-fix", Base: "main", Commits: []commitText{
			{Short: "ccc3333", Subject: "JIRA-9 cleanup", Body: "see Bug 77"},
		}}
		want := []detected{
			{ID: "123456", Source: "branch bug-123456-fix", FromBranch: true, ByProfile: true},
			{ID: "77", Source: "commit ccc3333: JIRA-9 cleanup", ByProfile: true},
		}
		if got := detectBugs([]BugPattern{{Match: `[Bb]ug[ _-]?([0-9]+)`}}, scan); !slices.Equal(got, want) {
			t.Fatalf("detectBugs = %+v, want %+v", got, want)
		}
	})
	t.Run("subject_cut_to_60", func(t *testing.T) {
		subject := strings.Repeat("s", 80) + " JIRA-1 tail"
		got := detectBugs(nil, gitScan{Commits: []commitText{{Short: "ddd4444", Subject: subject}}})
		if len(got) != 1 || got[0].Source != "commit ddd4444: "+strings.Repeat("s", 60) {
			t.Fatalf("detectBugs = %+v, want the subject cut to 60 characters", got)
		}
	})
	t.Run("order_of_appearance_across_patterns", func(t *testing.T) {
		ps := []BugPattern{{Match: `B-([0-9]+)`}, {Match: `(A-[0-9]+)`}}
		got := detectBugs(ps, gitScan{Branch: "A-1-B-2"})
		if len(got) != 2 || got[0].ID != "A-1" || got[1].ID != "2" {
			t.Fatalf("detectBugs = %+v, want A-1 then 2", got)
		}
	})
	t.Run("bad_profile_entry_skipped_builtin_not_used", func(t *testing.T) {
		got := detectBugs([]BugPattern{{Match: "("}, {Match: `X-([0-9]+)`}}, gitScan{Branch: "X-5-JIRA-1"})
		if len(got) != 1 || got[0].ID != "5" || !got[0].ByProfile {
			t.Fatalf("detectBugs = %+v, want only 5 from the good profile entry", got)
		}
		if got := detectBugs([]BugPattern{{Match: "("}}, gitScan{Branch: "JIRA-1"}); len(got) != 0 {
			t.Fatalf("detectBugs with only a bad entry = %+v, want nothing (the built-in is not used)", got)
		}
	})
	t.Run("branch_label_sanitised", func(t *testing.T) {
		got := detectBugs(nil, gitScan{Branch: "JIRA-3-\x1b[2Jx"})
		if len(got) != 1 || got[0].ID != "JIRA-3" || strings.ContainsRune(got[0].Source, 0x1b) {
			t.Fatalf("detectBugs = %+v, want JIRA-3 with a sanitised label", got)
		}
	})
	t.Run("nothing", func(t *testing.T) {
		if got := detectBugs(nil, gitScan{}); len(got) != 0 {
			t.Fatalf("detectBugs on an empty scan = %+v, want nothing", got)
		}
	})
}
