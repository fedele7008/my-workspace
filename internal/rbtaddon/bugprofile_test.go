package rbtaddon

import (
	"strings"
	"testing"
)

func TestBranchBug(t *testing.T) {
	tests := []struct {
		name, pattern, branch string
		id                    string
		ok                    bool
		err                   bool
	}{
		{name: "whole match", pattern: `JIRA-[0-9]+`, branch: "JIRA-1234-fix-login", id: "JIRA-1234", ok: true},
		{name: "first capture group", pattern: `feature/(ABC-[0-9]+)`, branch: "feature/ABC-7-x", id: "ABC-7", ok: true},
		{name: "group that does not take part", pattern: `(x)?JIRA-[0-9]+`, branch: "JIRA-5"},
		{name: "empty group", pattern: `a()b`, branch: "ab"},
		{name: "a space in the match is no ID", pattern: `[a-z ]+`, branch: "fix login"},
		{name: "a comma in the match is no ID", pattern: `[a-z,]+`, branch: "a,b"},
		{name: "no match", pattern: `JIRA-[0-9]+`, branch: "main"},
		{name: "empty pattern", pattern: ``, branch: "main"},
		{name: "bad pattern", pattern: `(`, branch: "main", err: true},
		{name: "control character in the match", pattern: `a.b`, branch: "a\x01b"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			id, ok, err := branchBug(tc.pattern, tc.branch)
			if (err != nil) != tc.err || ok != tc.ok || id != tc.id {
				t.Errorf("branchBug(%q, %q) = %q, %v, %v; want %q, %v, err=%v", tc.pattern, tc.branch, id, ok, err, tc.id, tc.ok, tc.err)
			}
		})
	}
}

func TestExpandBugURL(t *testing.T) {
	const tmpl = "https://jira.example/browse/{id}"
	for _, tc := range []struct{ id, want string }{
		{"A-1", "https://jira.example/browse/A-1"},
		{"a&b=c", "https://jira.example/browse/a%26b%3Dc"},
		{"a+b", "https://jira.example/browse/a%2Bb"},
		{"A B", "https://jira.example/browse/A%20B"},
		{"a/b", "https://jira.example/browse/a%2Fb"},
		{"a#b?c", "https://jira.example/browse/a%23b%3Fc"},
	} {
		if got := expandBugURL(tmpl, tc.id); got != tc.want {
			t.Errorf("expandBugURL(%q) = %q, want %q", tc.id, got, tc.want)
		}
	}
	if got, want := expandBugURL("https://x/{id}/y?b={id}", "7"), "https://x/7/y?b=7"; got != want {
		t.Errorf("two placeholders: %q, want %q", got, want)
	}
}

func TestCheckBugURL(t *testing.T) {
	for _, ok := range []string{"", "https://x/{id}", "HTTP://x/{id}", "http://x.example:8080/b?id={id}"} {
		if err := checkBugURL(ok); err != nil {
			t.Errorf("checkBugURL(%q) = %v, want ok", ok, err)
		}
	}
	for _, bad := range []string{"ftp://x/{id}", "file:///{id}", "javascript:{id}", "https://x/", "https:///{id}", "x/{id}", "https://x/{id}\n", "https://x/\x00{id}"} {
		err := checkBugURL(bad)
		if err == nil {
			t.Errorf("checkBugURL(%q) = nil, want a refusal", bad)
			continue
		}
		if _, isRefusal := err.(*refusal); !isRefusal {
			t.Errorf("checkBugURL(%q) = %T, want *refusal", bad, err)
		}
		if !strings.Contains(err.Error(), "bug-url") {
			t.Errorf("checkBugURL(%q) = %q, want it to name bug-url", bad, err)
		}
	}
}

func TestCheckBugFromBranch(t *testing.T) {
	for _, ok := range []string{"", `[A-Z]+-[0-9]+`, `feature/(ABC-[0-9]+)`, strings.Repeat("a", maxBugPattern)} {
		if err := checkBugFromBranch(ok); err != nil {
			t.Errorf("checkBugFromBranch(%q) = %v, want ok", ok, err)
		}
	}
	for _, bad := range []string{"(", strings.Repeat("a", maxBugPattern+1), "a\x01b", "a\nb", `[`} {
		err := checkBugFromBranch(bad)
		if err == nil {
			t.Errorf("checkBugFromBranch(%q) = nil, want a refusal", bad)
			continue
		}
		if _, isRefusal := err.(*refusal); !isRefusal {
			t.Errorf("checkBugFromBranch(%q) = %T, want *refusal", bad, err)
		}
		if !strings.Contains(err.Error(), "bug-from-branch") {
			t.Errorf("checkBugFromBranch(%q) = %q, want it to name bug-from-branch", bad, err)
		}
	}
}

func TestCheckBugFields(t *testing.T) {
	good := Profile{BugFromBranch: `[A-Z]+-[0-9]+`, BugURL: "https://x/{id}"}
	if err := checkBugFields(good, Profile{}); err != nil {
		t.Errorf("good fields: %v", err)
	}
	bad := Profile{BugFromBranch: "(", BugURL: "ftp://x/{id}"}
	if err := checkBugFields(bad, Profile{}); err == nil {
		t.Error("bad fields accepted for a new profile")
	}
	// A stored bad value that is not being changed is not this save's business.
	if err := checkBugFields(bad, bad); err != nil {
		t.Errorf("an unchanged stored value was refused: %v", err)
	}
	if err := checkBugFields(Profile{BugFromBranch: "(", BugURL: "https://y/{id}"}, Profile{BugFromBranch: "(", BugURL: "https://x/{id}"}); err != nil {
		t.Errorf("changing only the good field: %v", err)
	}
	if err := checkBugFields(Profile{BugURL: "ftp://y/{id}"}, Profile{BugURL: "https://x/{id}"}); err == nil {
		t.Error("changing to a bad bug_url was accepted")
	}
}
